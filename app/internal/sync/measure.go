package sync

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errOver ends a measure that passed its limit.
var errOver = errors.New("over the limit")

// measure is one count of what of a folder would sync.
type measure struct {
	ctx   context.Context
	fs    *localFS
	rules *rules
	max   int64
	size  contract.FolderSize
}

// Measure counts what of the folder root would sync as a new workspace (state.md §10), from names and sizes alone, and stops
// at the first byte over maxBytes. It writes nothing. A folder in it that this user may not open counts as empty.
func Measure(ctx context.Context, root string, maxBytes int64) (contract.FolderSize, error) {
	l, err := openRoot(root, false)
	if err != nil {
		return contract.FolderSize{}, err
	}
	defer l.Close()
	fold := measuredFold(l)
	m := &measure{ctx: ctx, fs: l, rules: newRules(nil, true), max: maxBytes}
	m.rules.fold = func() contract.RuleFold { return fold }
	if err = m.dir(l.fd, "", "", &frame{fold: fold}); errors.Is(err, errOver) {
		m.size.Over, err = true, nil
	}
	return m.size, err
}

// dir counts what is in the folder open as fd: dir is its space path and dirName its name on the disk, both from the root,
// and parent the rules of the folder above it. It takes and leaves out what engine.walk does.
func (m *measure) dir(fd int, dir, dirName string, parent *frame) error {
	if err := m.ctx.Err(); err != nil {
		return err
	}
	names, err := readDirNames(fd)
	if err != nil && dir == "" {
		return err
	}
	var gitignore, lunafoldignore, exclude []byte
	for _, name := range names {
		switch name {
		case gitignoreName:
			gitignore = m.rule(dirName, gitignoreName)
		case lunafoldignoreName:
			lunafoldignore = m.rule(dirName, lunafoldignoreName)
		case ".git":
			exclude = m.rule(dirName, gitExcludeRel)
		}
	}
	f := parent.child(gitignore, lunafoldignore, exclude, dir)
	for _, name := range names {
		p := joinPath(dir, nfc(name))
		st, err := statAt(fd, name)
		if err != nil || st.Kind == kindNone || st.Kind == kindOther || pathRule(p) != "" ||
			m.rules.decide(f, p, st.Kind == kindDir).excluded {
			continue
		}
		switch {
		case st.Kind == kindDir:
			m.size.Folders++
			sub, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				continue
			}
			err = m.dir(sub, p, joinPath(dirName, name), f)
			unix.Close(sub)
			if err != nil {
				return err
			}
		case st.Size <= contract.MaxFileBytes: // that of a link is the length of its target
			m.size.Files++
			if m.size.Bytes += st.Size; m.size.Bytes > m.max {
				return errOver
			}
		}
	}
	return nil
}

// rule reads a rule file of the folder dirName; nil when it cannot be read.
func (m *measure) rule(dirName, name string) []byte {
	b, err := m.fs.readFile(joinPath(dirName, name), maxRuleBytes)
	if err != nil {
		return nil
	}
	return b
}

// measuredFold is how the disk of the root compares names, the disks mounted below it as well (engine.ruleFold). A new
// workspace compares them like the disk.
func measuredFold(l *localFS) contract.RuleFold {
	fold := contract.FoldNone
	add := func(folds bool, kind string) {
		if folds && kind != "apfs" {
			fold = contract.FoldWide
		} else if folds {
			fold = max(fold, contract.FoldAPFS)
		}
	}
	folds, said := volumeFolds(l.root)
	if !said {
		folds = entryFolds(l.fd)
	}
	add(folds, volumeType(l.root))
	for _, v := range mountsBelow(l.root) {
		if v.probe != nil {
			v.fold = v.probe()
		}
		add(v.fold, v.kind)
	}
	return fold
}

// entryFolds reports whether the folder open as fd folds case, without the file that detectFold makes: it looks up an entry
// that is there with the case of its ASCII letters swapped.
func entryFolds(fd int) bool {
	names, _ := readDirNames(fd)
	for _, name := range names {
		swapped := strings.Map(swapASCII, name)
		if swapped == name || !utf8.ValidString(name) {
			continue
		}
		a, errA := statAt(fd, name)
		b, errB := statAt(fd, swapped)
		return errA == nil && errB == nil && a.Kind != kindNone && a.Ino == b.Ino && a.Dev == b.Dev
	}
	return false
}
