package gitwork

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Limits bound what Compare returns. 0 is the number of the contract (config.md §9).
type Limits struct {
	MaxBytes     int // the whole as JSON, encoded with SetEscapeHTML(false); a larger file is not compared line by line
	FileMaxBytes int // the patch of one file
	FilesMax     int
	// Hide takes the keys out of a text and keeps its number of lines: agentstate.HideKeys, which this package cannot
	// import, since agentstate does not build for Windows.
	Hide func(text string) string
	// Secret names further files whose text is not shown, beside the never-synced list: the copies of such files, which only
	// the file sync knows (state.md §10.3). May be nil.
	Secret func(path string) bool
}

// Changes is what one commit changes against another.
type Changes struct {
	Files   []File `json:"files"` // in git's order
	More    int    `json:"more"`  // files that are not in Files
	Added   int64  `json:"added"` // lines of all files, also of those in More
	Removed int64  `json:"removed"`
	Cut     bool   `json:"cut"` // something is left out: More, or the Cut of a file
}

// File is one changed file.
type File struct {
	Path    string `json:"path"`
	From    string `json:"from,omitempty"` // the old path of a renamed one
	Kind    string `json:"kind"`
	Mode    string `json:"mode,omitempty"` // git's mode when it is another one now; of a new file, when it is a program or a link
	Added   int64  `json:"added"`
	Removed int64  `json:"removed"`
	Patch   string `json:"patch,omitempty"` // git's hunks, without the file's header
	Cut     string `json:"cut,omitempty"`   // why the patch is not whole
}

// The kinds of a File; the first one that fits.
const (
	KindModule  = "module" // a repository inside, before or after
	KindAdded   = "added"
	KindDeleted = "deleted"
	KindRenamed = "renamed"
	KindLink    = "link" // a link, before or after
	KindMode    = "mode" // only the mode
	KindBinary  = "binary"
	KindChanged = "changed"
)

// Why a patch is not whole.
const (
	CutPart      = "part"      // the first whole hunks; none when even the first one is too large
	CutRoom      = "room"      // no room in the whole
	CutLarge     = "large"     // above MaxBytes, so without counts too
	CutBinary    = "binary"    // not text, or .gitattributes says so
	CutGenerated = "generated" // a lock file, or linguist-generated
	CutSecret    = "secret"    // the never-synced list names it (state.md §10.3)
)

// lockFiles are written by a tool and long: their patches come last.
var lockFiles = []string{"package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "Cargo.lock", "Gemfile.lock", "composer.lock",
	"poetry.lock", "uv.lock", "go.sum"}

// A fileChange is one record of git's list.
type fileChange struct {
	File
	oldMode, newMode, oldID, newID string
	noText                         bool // git does not count its lines
	generated                      bool

	hunks []string // as git wrote them; nil: git was not asked, or did not say
	size  int      // of them together
	part  bool     // more came than FileMaxBytes
}

const linkMode, moduleMode = "120000", "160000"

// Compare returns what to changes against from, two commits or trees of the repository of dir. No program of the
// repository runs, no setting of the owner changes the text, and what l.Hide finds is not in it (D-827).
func Compare(ctx context.Context, g Git, dir, from, to string, l Limits) (Changes, error) {
	if l.Hide == nil {
		return Changes{}, errors.New("no function that hides keys")
	}
	l.MaxBytes = cmp.Or(l.MaxBytes, contract.CopyChangesMaxBytes)
	l.FileMaxBytes = cmp.Or(l.FileMaxBytes, contract.CopyChangesFileMaxBytes)
	l.FilesMax = cmp.Or(l.FilesMax, contract.CopyChangesFilesMax)
	c := &comparing{git: g, dir: dir, l: l}
	if err := c.resolve(ctx, from, to); err != nil {
		return Changes{}, err
	}
	all, renames, err := c.list(ctx)
	if err != nil {
		return Changes{}, err
	}
	out := Changes{Files: []File{}}
	for _, f := range all {
		out.Added += f.Added
		out.Removed += f.Removed
	}
	// The list itself has to fit: names can be long.
	room, listed := l.MaxBytes-len(encoded(out))-64, 0
	for listed < len(all) && listed < l.FilesMax {
		// With the longest of what can still come into Cut.
		size := len(encoded(all[listed].File)) + len(`,"cut":"generated",`)
		if size > room {
			break
		}
		room -= size
		listed++
	}
	files := all[:listed]
	out.More = len(all) - listed
	if err := c.markGenerated(ctx, files); err != nil {
		return Changes{}, err
	}
	if err := c.patches(ctx, files, renames); err != nil {
		return Changes{}, err
	}
	if err := c.fit(files, room); err != nil {
		return Changes{}, err
	}
	for _, f := range files {
		f.Path, f.From = strings.ToValidUTF8(f.Path, "\uFFFD"), strings.ToValidUTF8(f.From, "\uFFFD")
		out.Files = append(out.Files, f.File)
		out.Cut = out.Cut || f.Cut != ""
	}
	out.Cut = out.Cut || out.More > 0
	return out, nil
}

// fit gives the files their patches as far as there is room: the small ones first, the generated ones last.
func (c *comparing) fit(files []fileChange, room int) error {
	var order []*fileChange
	for i := range files {
		if files[i].hunks != nil {
			order = append(order, &files[i])
		}
	}
	slices.SortStableFunc(order, func(a, b *fileChange) int {
		if a.generated != b.generated {
			if b.generated {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.size, b.size)
	})
	full := map[bool]bool{} // the next ones are larger, so they are not tried
	for _, f := range order {
		if !full[f.generated] {
			text, part, err := c.text(f)
			if err != nil {
				return err
			}
			size := 0
			if text != "" {
				size = len(encoded(text)) + len(`,"patch":`)
			}
			if size <= room {
				room -= size
				f.Patch, f.Cut = text, ""
				if part {
					f.Cut = CutPart
				}
				continue
			}
			full[f.generated] = true
		}
		if f.generated {
			f.Cut = CutGenerated
		}
	}
	return nil
}

// text is the patch of a file as a person gets it, and whether hunks are missing at its end.
func (c *comparing) text(f *fileChange) (string, bool, error) {
	var b strings.Builder
	for _, hunk := range f.hunks {
		lines, err := hidden(hunk, c.l.Hide)
		if err != nil {
			return "", false, err
		}
		if b.Len()+len(lines) > c.l.FileMaxBytes {
			return b.String(), true, nil
		}
		b.WriteString(lines)
	}
	return b.String(), f.part, nil
}

func encoded(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v) // strings and numbers
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

type comparing struct {
	git      Git
	dir      string
	from, to string // trees
	l        Limits
}

func (c *comparing) run(ctx context.Context, stdin []byte, stdout io.Writer, args ...string) ([]byte, error) {
	return c.git(ctx, Run{Dir: c.dir, Env: top(c.dir), Stdin: stdin, Stdout: stdout,
		Args: append(slices.Clone(settings), args...)})
}

func (c *comparing) resolve(ctx context.Context, from, to string) error {
	if strings.HasPrefix(from, "-") || strings.HasPrefix(to, "-") {
		return fmt.Errorf("not a commit: %q, %q", from, to)
	}
	out, err := c.run(ctx, nil, nil, "rev-parse", from+"^{tree}", to+"^{tree}")
	if err != nil {
		return err
	}
	trees := strings.Fields(string(out))
	if len(trees) != 2 {
		return fmt.Errorf("not two commits: %q, %q", from, to)
	}
	c.from, c.to = trees[0], trees[1]
	return nil
}

// diffTree is the command of every step. A file above MaxBytes counts as binary. Without suppressBlankEmpty an empty line
// of the owner's text could come without its first column.
func (c *comparing) diffTree(renames string, args ...string) []string {
	return slices.Concat([]string{"-c", "core.quotePath=false", "-c", "core.bigFileThreshold=" + strconv.Itoa(c.l.MaxBytes),
		"-c", "diff.suppressBlankEmpty=false", "diff-tree", "-r", "-z", "--raw", "--no-abbrev", renames, "-l1000", "--no-ext-diff",
		"--no-textconv", "--no-color", "--no-relative", "--submodule=short", "--ignore-submodules=none", "--diff-algorithm=default",
		"--indent-heuristic", "--inter-hunk-context=0"}, args)
}

// list returns every changed file with its counts, and how renames were looked for. To find a renamed file that was also
// changed, git loads a deleted and an added file of about the same size whole. So it looks for those only when they are
// not both above MaxBytes. The first list needs no file for its renames.
func (c *comparing) list(ctx context.Context) ([]fileChange, string, error) {
	const same, similar = "-M100%", "-M"
	all, err := c.listWith(ctx, same)
	if err != nil {
		return nil, "", err
	}
	large, err := c.largeOnes(ctx, all)
	if err != nil {
		return nil, "", err
	}
	added := func(f fileChange) bool { return f.Kind == KindAdded }
	deleted := func(f fileChange) bool { return f.Kind == KindDeleted }
	isLarge := func(f fileChange) bool { return large[f.oldID] || large[f.newID] }
	renames := same
	if slices.ContainsFunc(all, added) && slices.ContainsFunc(all, deleted) &&
		!(slices.ContainsFunc(all, func(f fileChange) bool { return added(f) && isLarge(f) }) &&
			slices.ContainsFunc(all, func(f fileChange) bool { return deleted(f) && isLarge(f) })) {
		renames = similar
		if all, err = c.listWith(ctx, similar); err != nil {
			return nil, "", err
		}
	}
	for i := range all {
		f := &all[i]
		switch {
		case f.oldID == f.newID: // nothing in it changed
		case c.secret(f.Path) || f.From != "" && c.secret(f.From):
			f.Cut = CutSecret
		case f.noText && isLarge(*f):
			f.Cut = CutLarge
		case f.noText:
			if f.Cut = CutBinary; f.Kind == KindChanged {
				f.Kind = KindBinary
			}
		}
	}
	return all, renames, nil
}

func (c *comparing) secret(path string) bool {
	return contract.IsNeverSyncedFold(path, contract.FoldWide) || c.l.Secret != nil && c.l.Secret(path)
}

func (c *comparing) listWith(ctx context.Context, renames string) ([]fileChange, error) {
	var all []fileChange
	// No -U here: it would ask for the patches too, and for them git loads an added or deleted file whole.
	err := c.stream(ctx, c.diffTree(renames, "--numstat", c.from, c.to, "--"), func(r *bufio.Reader) error {
		var err error
		if all, err = readList(r); err != nil {
			return err
		}
		for i := range all { // one record for each, in the same order: <added> <removed> <path>, or <from> and <to> behind it
			f := &all[i]
			rec, err := field(r)
			if err != nil {
				return err
			}
			counts := strings.SplitN(rec, "\t", 3)
			if len(counts) != 3 {
				return fmt.Errorf("git counted %q", rec)
			}
			if counts[2] == "" {
				for range 2 {
					if _, err := field(r); err != nil {
						return err
					}
				}
			}
			if f.noText = counts[0] == "-"; f.noText {
				continue
			}
			f.Added, _ = strconv.ParseInt(counts[0], 10, 64)
			f.Removed, _ = strconv.ParseInt(counts[1], 10, 64)
		}
		return nil
	})
	return all, err
}

// readList reads the records of --raw -z: ":<mode> <mode> <id> <id> <status>", the path, and of a renamed file the new one.
func readList(r *bufio.Reader) ([]fileChange, error) {
	var all []fileChange
	for {
		if b, err := r.Peek(1); err == io.EOF || err == nil && b[0] != ':' {
			return all, nil
		} else if err != nil {
			return nil, err
		}
		rec, err := field(r)
		if err != nil {
			return nil, err
		}
		part := strings.Fields(rec[1:])
		if len(part) != 5 {
			return nil, fmt.Errorf("git listed %q", rec)
		}
		f := fileChange{oldMode: part[0], newMode: part[1], oldID: part[2], newID: part[3]}
		if f.Path, err = field(r); err != nil {
			return nil, err
		}
		if f.newMode != f.oldMode && !isZero(f.newMode) && !(isZero(f.oldMode) && f.newMode == "100644") {
			f.Mode = f.newMode
		}
		status := part[4][0]
		if status == 'R' || status == 'C' { // C: a second file from the same old one
			f.From = f.Path
			if f.Path, err = field(r); err != nil {
				return nil, err
			}
		}
		switch {
		case f.oldMode == moduleMode || f.newMode == moduleMode:
			f.Kind = KindModule
		case status == 'A':
			f.Kind = KindAdded
		case status == 'D':
			f.Kind = KindDeleted
		case f.From != "":
			f.Kind = KindRenamed
		case f.oldMode == linkMode || f.newMode == linkMode:
			f.Kind = KindLink
		case f.oldID == f.newID:
			f.Kind = KindMode
		default:
			f.Kind = KindChanged
		}
		all = append(all, f)
	}
}

func field(r *bufio.Reader) (string, error) {
	s, err := r.ReadString(0)
	if err != nil {
		return "", early(err)
	}
	return s[:len(s)-1], nil
}

func early(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// largeOnes returns the ids of the files above MaxBytes.
func (c *comparing) largeOnes(ctx context.Context, all []fileChange) (map[string]bool, error) {
	var ask bytes.Buffer
	for _, f := range all {
		if !f.noText {
			continue
		}
		for _, id := range []string{f.oldID, f.newID} {
			if strings.Trim(id, "0") != "" {
				ask.WriteString(id + "\n")
			}
		}
	}
	if ask.Len() == 0 {
		return nil, nil
	}
	out, err := c.run(ctx, ask.Bytes(), nil, "cat-file", "--batch-check=%(objectname) %(objectsize)")
	if err != nil {
		return nil, err
	}
	large := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		id, size, _ := strings.Cut(strings.TrimSpace(line), " ")
		if n, err := strconv.ParseInt(size, 10, 64); err == nil && n > int64(c.l.MaxBytes) {
			large[id] = true
		}
	}
	return large, nil
}

// markGenerated finds the lock files, and what the .gitattributes files in the folder call generated.
func (c *comparing) markGenerated(ctx context.Context, files []fileChange) error {
	if len(files) == 0 {
		return nil
	}
	var ask bytes.Buffer
	for _, f := range files {
		ask.WriteString(f.Path + "\x00")
	}
	out, err := c.run(ctx, ask.Bytes(), nil, "check-attr", "-z", "--stdin", "linguist-generated")
	if err != nil {
		return err
	}
	said := fields(out) // <path> <attribute> <value>
	if len(said) != 3*len(files) {
		return fmt.Errorf("git said %d words about %d files", len(said), len(files))
	}
	for i := range files {
		value := said[3*i+2]
		files[i].generated = value == "set" || value == "true" || slices.Contains(lockFiles, path.Base(files[i].Path))
	}
	return nil
}

// patches gives the files their patches. It names each file that it asks for, in as many commands as that takes: to say of a
// new or deleted file no more than that it differs, git loads it whole, also a large one.
func (c *comparing) patches(ctx context.Context, files []fileChange, renames string) error {
	wanted := map[string]*fileChange{}
	var names []string
	size := 0
	for i := range files {
		f := &files[i]
		if f.Cut != "" || f.noText || f.oldID == f.newID {
			continue
		}
		wanted[f.Path], f.Cut = f, CutRoom // until its patch is here
		more := []string{":(top,literal)" + f.Path}
		if f.From != "" {
			more = append(more, ":(top,literal)"+f.From)
		}
		length := len(strings.Join(more, " ")) + 1
		if size += length; size > contract.CopyChangesNamesMaxBytes && names != nil {
			if err := c.patchesOf(ctx, names, wanted, renames); err != nil {
				return err
			}
			names, size = nil, length
		}
		names = append(names, more...)
	}
	if names == nil {
		return nil
	}
	return c.patchesOf(ctx, names, wanted, renames)
}

// patchesOf reads git's text for some files as it comes.
func (c *comparing) patchesOf(ctx context.Context, names []string, wanted map[string]*fileChange, renames string) error {
	args := append([]string{"-p", "-U3", c.from, c.to, "--"}, names...)
	return c.stream(ctx, c.diffTree(renames, args...), func(r *bufio.Reader) error {
		all, err := readList(r)
		if err != nil || len(all) == 0 {
			return err
		}
		if _, err := field(r); err != nil { // the empty record between the list and the patches
			return err
		}
		for _, f := range all {
			sections := 1
			if f.oldMode[:2] != f.newMode[:2] && !isZero(f.oldMode) && !isZero(f.newMode) {
				sections = 2 // a file that became a link: one is deleted, one is added
			}
			w := wanted[f.Path]
			if w != nil && (w.oldID != f.oldID || w.newID != f.newID) { // the old path of a renamed one, in a list without the new one
				w = nil
			}
			if w != nil {
				w.hunks = []string{} // it has come, also when it is an empty file
			}
			for range sections {
				if err := c.section(r, w); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func isZero(mode string) bool { return strings.Trim(mode, "0") == "" }

// stream runs git and lets read have its output. git ends when read does.
func (c *comparing) stream(ctx context.Context, args []string, read func(*bufio.Reader) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr, pw := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		_, err := c.run(ctx, nil, pw, args...)
		pw.CloseWithError(err) // nil is the end of the output
		ended <- err
	}()
	err := read(bufio.NewReaderSize(pr, 65536))
	cancel()
	pr.Close()
	<-ended
	return err
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@`)

// section reads one "diff --git" and gives f, when it is not nil, its hunks as long as whole ones fit. The header of a hunk
// says how many lines it has, so no line of a file can pass for the next header.
func (c *comparing) section(r *bufio.Reader, f *fileChange) error {
	line, err := r.ReadString('\n')
	if err != nil {
		return early(err)
	}
	if !strings.HasPrefix(line, "diff --git ") {
		return fmt.Errorf("git wrote %.80q for a patch", line)
	}
	for {
		next, err := r.Peek(5)
		if err != nil && err != io.EOF {
			return err
		}
		if len(next) == 0 || string(next) == "diff " {
			return nil
		}
		if line, err = r.ReadString('\n'); err != nil {
			return early(err)
		}
		at := hunkRe.FindStringSubmatch(line)
		if at == nil {
			continue
		}
		room := 0
		if f != nil && !f.part {
			room = c.l.FileMaxBytes - f.size
		}
		hunk, err := readHunk(r, at, room)
		if err != nil {
			return err
		}
		if f == nil {
			continue
		}
		if f.part = f.part || hunk == ""; !f.part {
			f.hunks, f.size = append(f.hunks, hunk), f.size+len(hunk)
		}
	}
}

// readHunk reads the lines behind the header of a hunk and returns the whole hunk, or "" when it is longer than room.
func readHunk(r *bufio.Reader, header []string, room int) (string, error) {
	count := func(s string) int {
		if s == "" {
			return 1
		}
		n, _ := strconv.Atoi(s)
		return n
	}
	left, right := count(header[1]), count(header[2])
	var b strings.Builder
	// Not what git writes behind the second @@: that is a line of the file too, and no setting may choose it.
	b.WriteString(header[0] + "\n")
	fits := true
	for {
		if left <= 0 && right <= 0 { // only "\ No newline at end of file" still belongs to it
			if next, err := r.Peek(1); err == io.EOF || err == nil && next[0] != '\\' {
				break
			}
		}
		line, err := r.ReadString('\n')
		if err != nil {
			return "", early(err)
		}
		switch line[0] {
		case ' ':
			left, right = left-1, right-1
		case '-':
			left--
		case '+':
			right--
		case '\\':
		default:
			return "", fmt.Errorf("git wrote %.80q in a hunk", line)
		}
		if fits = fits && b.Len()+len(line) <= room; fits {
			b.WriteString(line)
		}
	}
	if !fits {
		return "", nil
	}
	return b.String(), nil
}

// hidden returns a hunk without the keys in it, and without what is not UTF-8. The old and the new text go through hide
// each on its own: only there do the lines of a private key follow each other. The first column is no part of the text.
func hidden(hunk string, hide func(string) string) (string, error) {
	lines := strings.Split(strings.TrimSuffix(strings.ToValidUTF8(hunk, "\uFFFD"), "\n"), "\n")
	result := slices.Clone(lines)
	for _, other := range []byte{'+', '-'} {
		var at []int
		var text []string
		for i, line := range lines[1:] {
			if line[0] != other && line[0] != '\\' {
				at, text = append(at, i+1), append(text, line[1:])
			}
		}
		if at == nil {
			continue
		}
		out := strings.Split(hide(strings.Join(text, "\n")), "\n")
		if len(out) != len(at) {
			return "", errors.New("the lines changed their number while keys were hidden")
		}
		for k, i := range at {
			// An unchanged line is in both texts: what one of them hides stays hidden.
			if out[k] != text[k] && (result[i] == lines[i] || len(out[k])+1 < len(result[i])) {
				result[i] = lines[i][:1] + out[k]
			}
		}
	}
	return strings.Join(result, "\n") + "\n", nil
}
