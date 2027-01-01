package values

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// What the recovery code opens changes no value of a file that is here (values.md §12.3). A text with another value is written
// beside the file, as .env.from-<computer>, and stays until the person deletes it. Its name says on every computer what it is:
// only the recovery code gets a copy of it.

const fromMark = ".from-"

// besideName is the name beside file for a text of the computer from; n counts those of one computer.
func besideName(file, from string, n int) string {
	dir, base := path.Split(file)
	if !strings.HasPrefix(base, ".env") {
		base = ".env" + base // .dev.vars: with something behind it that is no environment file, and would sync readable
	}
	from = strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, from), "-")
	name := dir + base + fromMark + cmp.Or(from[:min(len(from), 40)], "another-computer")
	if n > 1 {
		name += fmt.Sprintf("-%d", n)
	}
	return name
}

// Beside is the name of the file that name lies beside; false: it is an environment file like any other.
func Beside(name string) (of string, ok bool) {
	dir, base := path.Split(name)
	i := strings.LastIndex(base, fromMark)
	if i < len(".env") || !contract.IsValuesFile(name) {
		return "", false
	}
	if of = base[:i]; of == ".env.dev.vars" {
		of = ".dev.vars"
	}
	return dir + of, true
}

// brings reports whether text has a name or a value that file has not.
func brings(file, text []byte) bool {
	out, differ, err := envfile.Add(file, text, "", nil)
	return err != nil && !bytes.Equal(file, text) || len(differ) > 0 || !bytes.Equal(out, file)
}

// writeBeside writes a text beside the file ref, unless it lies there already.
func (c *Computer) writeBeside(space contract.LocalSpace, ref contract.ValuesFileRef, from string, text []byte) (at contract.ValuesFileRef, err error) {
	d, err := lfsync.OpenConfinedDir(space.Path, false, nil)
	if err != nil {
		return at, err
	}
	defer d.Close()
	for n := 1; n < 100; n++ {
		at = contract.ValuesFileRef{ValuesProject: ref.ValuesProject, Name: besideName(ref.Name, from, n)}
		rel := path.Join(at.Root, at.Name)
		switch _, err := d.Lstat(rel); {
		case errors.Is(err, fs.ErrNotExist):
			c.keepOut(envfile.SecretValues(onDisk(space, at), text)...)
			c.tell()
			if ok, err := d.WriteFileOver(rel, text, false, nil); err != nil || !ok {
				return at, cmp.Or(err, errBusy)
			}
			return at, d.SyncDir(parent(rel))
		case err != nil:
			return at, err
		}
		if is, st := c.text(onDisk(space, at), false); st != nil && bytes.Equal(is, text) {
			return at, nil
		}
	}
	return at, errors.New("too many files with values of another computer lie there already")
}

// besideLines are what `lunafold status` says of the files that lie beside another one and still have something that it has not.
func (c *Computer) besideLines(spaces []contract.LocalSpace) (lines []string) {
	for _, s := range c.readSeen().Files {
		of, ok := Beside(s.Name)
		space, here := placeIn(spaces, s.ValuesFileRef)
		if !ok || !here {
			continue
		}
		text, st := c.text(onDisk(space, s.ValuesFileRef), false)
		ref := contract.ValuesFileRef{ValuesProject: s.ValuesProject, Name: of}
		if file, _ := c.text(onDisk(space, ref), false); st != nil && brings(file, text) {
			lines = append(lines, shown(s.ValuesFileRef)+" has values that "+shown(ref)+" does not have. Take over what you need, then delete it.")
		}
	}
	return lines
}

// keptLine is what it says of the files that are not as they are on another computer; "" without one.
func (c *Computer) keptLine(spaces []contract.LocalSpace) string {
	all := c.Kept(spaces)
	if len(all) == 0 {
		return ""
	}
	f, line := all[0], ""
	switch at := shown(f.ValuesFileRef); f.Why {
	case "":
		from := "another computer"
		if f.From != "" {
			from = statustext.Safe(f.From)
		}
		line = at + " here has another value than on " + from + " for " + statustext.Safe(strings.Join(f.Differ, ", ")) + ". Both stay."
	case WhyPast:
		line = at + " stayed in its old folder when its project moved."
	default:
		line = at + " stays as it is here: values from another computer did not go in."
	}
	if n := len(all) - 1; n > 0 {
		line += fmt.Sprintf(" There are %d more like it.", n)
	}
	return line + " More: lunafold values bring"
}

// laterLine is what it says of the files that another computer changed after this one did. Nobody replaces a file that somebody has
// (values.md §10.2), so he hears that they are two.
func (c *Computer) laterLine(spaces []contract.LocalSpace) string {
	var first seenFile
	n := 0
	for _, s := range c.readSeen().Files {
		space, ok := placeIn(spaces, s.ValuesFileRef)
		if _, on := onList(c.Book, s.Later); !ok || !on {
			continue
		}
		if _, err := os.Lstat(onDisk(space, s.ValuesFileRef)); err != nil {
			continue
		}
		if n++; n == 1 {
			first = s
		}
	}
	if n == 0 {
		return ""
	}
	return shown(first.ValuesFileRef) + more(n) + " changed later on " + statustext.Safe(nameOf(c.Book, first.Later)) + " than here. Each computer keeps its own values."
}

// heldLines are what it says of the files whose copy for the recovery code has another text than the file here: of a removed computer,
// or of this one before a backup was put back.
func (c *Computer) heldLines(spaces []contract.LocalSpace) (lines []string) {
	for _, s := range c.readSeen().Files {
		space, ok := placeIn(spaces, s.ValuesFileRef)
		if s.Held == "" || !ok {
			continue
		}
		if _, err := os.Lstat(onDisk(space, s.ValuesFileRef)); err != nil {
			continue
		}
		if s.Held == c.DeviceID {
			lines = append(lines, "This computer sent another "+shown(s.ValuesFileRef)+" before than the one here. To bring it: lunafold yes --code")
			continue
		}
		who := "A computer that you removed"
		if name := nameOf(c.Book, s.Held); name != "" {
			who = statustext.Safe(name) + ", which you removed,"
		}
		lines = append(lines, who+" had another "+shown(s.ValuesFileRef)+" than this computer. To bring it: lunafold yes --code")
	}
	return lines
}
