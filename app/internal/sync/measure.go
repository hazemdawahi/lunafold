package sync

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errOver ends a measure that passed its limit.
var errOver = errors.New("over the limit")

// measure is one walk through what of a folder would sync.
type measure struct {
	ctx     context.Context
	fs      *localFS
	rules   *rules
	folders int64
	// file is told of each file and link, also of a file that is too large to sync; an error ends the walk.
	file func(p string, st localStat) error
	// git is told of each folder with a .git, before anything in it.
	git func(dir string)
}

// Measure counts what of the folder root would sync as a new workspace (state.md §10), from names and sizes alone, and stops
// at the first byte over maxBytes. It writes nothing. A folder in it that this user may not open counts as empty.
func Measure(ctx context.Context, root string, maxBytes int64) (contract.FolderSize, error) {
	var size contract.FolderSize
	var m *measure
	err := walkMeasured(ctx, root, nil, func(w *measure) {
		m = w
		m.file = func(_ string, st localStat) error {
			if st.Size > contract.MaxFileBytes { // that of a link is the length of its target
				return nil
			}
			size.Files++
			if size.Bytes += st.Size; size.Bytes > maxBytes {
				return errOver
			}
			return nil
		}
	})
	if m != nil {
		size.Folders = m.folders
	}
	if errors.Is(err, errOver) {
		size.Over, err = true, nil
	}
	return size, err
}

// walkMeasured walks what syncs of the folder root, under the rules of a new workspace. with says who is told.
func walkMeasured(ctx context.Context, root string, overrides []string, with func(m *measure)) error {
	l, err := openRoot(root, false)
	if err != nil {
		return err
	}
	defer l.Close()
	fold := measuredFold(l)
	m := &measure{ctx: ctx, fs: l, rules: newRules(overrides, true), git: func(string) {}}
	m.rules.fold = func() contract.RuleFold { return fold }
	with(m)
	return m.dir(l.fd, "", "", &frame{fold: fold})
}

// dir counts what is in the folder open as fd: dir is its space path and dirName its name on the disk, both from the root,
// and parent the rules of the folder above it. It takes and leaves out what engine.walk does.
func (m *measure) dir(fd dirHandle, dir, dirName string, parent *frame) error {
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
			m.git(dir)
		}
	}
	f := parent.child(gitignore, lunafoldignore, exclude, dir)
	for _, name := range names {
		p := joinPath(dir, nfc(name))
		st, err := statAt(fd, name)
		if err != nil || st.Kind == kindNone || !st.Kind.syncs() || pathRule(p) != "" ||
			m.rules.decide(f, p, st.Kind == kindDir).excluded || m.staysHere(p, joinPath(dirName, name)) {
			continue
		}
		switch {
		case st.Kind == kindDir:
			m.folders++
			sub, err := openDirAt(fd, name)
			if err != nil {
				continue
			}
			err = m.dir(sub, p, joinPath(dirName, name), f)
			closeDir(sub)
			if err != nil {
				return err
			}
		default:
			if err := m.file(p, st); err != nil {
				return err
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
func entryFolds(fd dirHandle) bool {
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
