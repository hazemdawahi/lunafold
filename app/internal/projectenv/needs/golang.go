package needs

import (
	"go/version"
	"path"
	"strings"

	"golang.org/x/mod/modfile"
)

func (l *look) golang(f *folder) {
	work, mod := l.first(f, "go.work"), l.first(f, "go.mod")
	if up := l.upper(Go, f.path); work == "" && up != nil && up.unit < 0 {
		return // the go.work above could not be read, and Go follows it
	}
	for p := f.path; p != "" && work == ""; {
		p = parent(p)
		if a := l.marks[mark{Go, p}]; a != nil && a.uses[f.path] {
			return
		}
	}
	u := Unit{Manager: GoMod, AskedIn: work, Reads: []string{work}}
	uses := map[string]bool{}
	switch {
	case work != "":
		var file *modfile.WorkFile
		b := l.read(work)
		if b != nil {
			var err error
			if file, err = modfile.ParseWork(work, b, nil); err != nil {
				l.notRead(work)
			}
		}
		if file == nil {
			l.add(f, Go, nil)
			return
		}
		u.Asked = least(file.Go, file.Toolchain)
		for _, use := range file.Use {
			p := path.Join(f.path, use.Path)
			if path.IsAbs(use.Path) || p == ".." || strings.HasPrefix(p, "../") {
				l.say(work, "It uses a module outside of the project, which is not on this machine.")
				continue
			}
			if p == "." {
				p = ""
			}
			uses[p] = true
			for _, name := range []string{"go.mod", "go.sum"} {
				if name = path.Join(p, name); l.there(name) {
					u.Reads = append(u.Reads, name)
				}
			}
		}
		u.Lock = l.first(f, "go.work.sum")
	case mod != "":
		b := l.read(mod)
		if b == nil {
			return
		}
		file, err := modfile.Parse(mod, b, nil)
		if err != nil { // a line of a newer Go: this way reads it, but without the toolchain
			file, err = modfile.ParseLax(mod, b, nil)
		}
		if err != nil || file.Module == nil {
			l.notRead(mod)
			return
		}
		u.Asked, u.AskedIn, u.Reads = least(file.Go, file.Toolchain), mod, []string{mod}
		u.Lock = l.first(f, "go.sum")
	default:
		return
	}
	if u.Lock != "" {
		u.Reads = append(u.Reads, u.Lock)
	}
	if u.Asked == "" {
		u.AskedIn = ""
	}
	l.add(f, Go, &u).uses = uses
}

// least is the higher of the two versions that a file names, without its "go".
func least(g *modfile.Go, t *modfile.Toolchain) string {
	v := ""
	if g != nil {
		v = "go" + g.Version
	}
	if t != nil {
		name, _, _ := strings.Cut(t.Name, "-")
		if version.IsValid(name) && version.Compare(name, v) > 0 {
			v = name
		}
	}
	return strings.TrimPrefix(v, "go")
}
