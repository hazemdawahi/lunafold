// Package toolentry puts Lunafold's tools into the settings of an agent on a computer, and takes them out again
// (contracts/config.md §7, jobs.md §14): one MCP server of the name lunafold, whose command is `lunafold mcp`. It knows no
// agent's package, so that they can ask it what is Lunafold's own (IsLunafold).
package toolentry

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// Asked are the agents that get the entry, by their kind, such as "claude" and "codex". A kind comes into the list when a
// person saw that agent ask before `run`, with the machine and the command in the question (D-1016). No file of another
// agent is opened.
var Asked = []string{}

// server is the entry's name in the settings of every agent.
const server = "lunafold"

// IsLunafold reports whether the command of an MCP server is Lunafold's own program: the last part of its path is lunafold
// or lunafold.exe, in any letters. Such a server never leaves a computer (state.md §14.2).
func IsLunafold(command string) bool {
	name := command[strings.LastIndexAny(command, `/\`)+1:]
	return strings.EqualFold(name, "lunafold") || strings.EqualFold(name, "lunafold.exe")
}

// Agent is an agent that can have the entry.
type Agent struct {
	Kind string
	Name string // as a person reads it
	File string // its settings, an absolute path: TOML when it ends in .toml, else JSON
	// There: its settings folder or its program is on this computer.
	There bool
	// Held: a program that runs would write its older copy of File over a new one. nil: none does.
	Held func() bool
}

func (a Agent) held() bool { return a.Held != nil && a.Held() }

// form is how a settings file is read and changed. Each func gives the whole new text, in which only the entry differs.
type form struct {
	// command is the command of the entry; there: there is an entry of that name.
	command func(text []byte) (command string, there bool, err error)
	// put writes the entry, or a new command into the one that is there. made is what it had to make for it.
	put func(text []byte, command string) (next []byte, made string, err error)
	// take takes it out, and what put made, if nothing else is in it by now.
	take func(text []byte, made string) ([]byte, error)
}

func formOf(file string) form {
	if filepath.Ext(file) == ".toml" {
		return form{tomlCommand, tomlPut, tomlTake}
	}
	return form{jsonCommand, jsonPut, jsonTake}
}

// What a put made besides the entry (entry.Made).
const (
	madeServers = "servers" // the object of all MCP servers
	madeText    = "text"    // all that is in the file, which was empty
	madeFile    = "file"
)

// entry is what the book says of one settings file.
type entry struct {
	Agent string `json:"agent"`
	File  string `json:"file"`
	Made  string `json:"made,omitempty"`
	// Deleted: the person took the entry out. It does not come back.
	Deleted bool `json:"deleted,omitempty"`
}

// book is state/agent-tools.json (config.md §2).
type book struct {
	Entries []*entry `json:"entries"`
}

func readBook(path string) (b book, was []byte, err error) {
	was, err = ownfile.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil, nil
	}
	if err == nil {
		err = json.Unmarshal(was, &b)
	}
	b.Entries = slices.DeleteFunc(b.Entries, func(e *entry) bool { return e == nil })
	return b, was, err
}

func (b *book) of(a Agent) *entry {
	for _, e := range b.Entries {
		if e.Agent == a.Kind && e.File == a.File {
			return e
		}
	}
	return nil
}

func (b *book) drop(gone *entry) {
	b.Entries = slices.DeleteFunc(b.Entries, func(e *entry) bool { return e == gone })
}

func (b *book) save(path string, was []byte) error {
	if len(b.Entries) == 0 {
		if was == nil {
			return nil
		}
		return os.Remove(path)
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if raw = append(raw, '\n'); err != nil || bytes.Equal(raw, was) {
		return err
	}
	return write(path, raw, 0o600, nil)
}

// Install writes the entry into each agent of Asked that is there. bookFile is state/agent-tools.json, command the full path
// of the lunafold program. in are the names of the agents that have the entry now, and notes has one line for each that did
// not get it. An agent without a settings folder, and one whose entry the person deleted, are left alone without a word.
func Install(bookFile, command string, agents []Agent) (in, notes []string) {
	agents = slices.DeleteFunc(slices.Clone(agents), func(a Agent) bool {
		st, err := os.Stat(filepath.Dir(a.File))
		return !a.There || !slices.Contains(Asked, a.Kind) || err != nil || !st.IsDir()
	})
	if len(agents) == 0 {
		return nil, nil
	}
	b, was, err := readBook(bookFile)
	if err != nil { // it could say that an entry was deleted
		return nil, []string{"No agent got Lunafold's tools: " + bookFile + " cannot be read."}
	}
	for _, a := range agents {
		has, err := install(&b, a, command)
		if err != nil {
			notes = append(notes, a.Name+" did not get Lunafold's tools: "+err.Error()+".")
		} else if has {
			in = append(in, a.Name)
		}
	}
	if err := b.save(bookFile, was); err != nil {
		notes = append(notes, bookFile+" cannot be written.")
	}
	return in, notes
}

func install(b *book, a Agent, command string) (has bool, err error) {
	f, known := formOf(a.File), b.of(a)
	if known != nil && known.Deleted {
		return false, nil
	}
	var there bool
	var made string
	foreign := errors.New(a.File + " has an entry lunafold that is not Lunafold's")
	err = change(a.File, func(text []byte, missing bool) ([]byte, error) {
		cur, is, err := f.command(text)
		has, there, made = is, is, ""
		switch {
		case err != nil:
			return nil, broken(a.File)
		case is && !IsLunafold(cur):
			return nil, foreign
		case is && cur == command, !is && !missing && known != nil:
			return text, nil
		case a.held():
			return nil, errors.New("an older " + a.Name + " is open and would take them out again. Close it, then run `lunafold hooks install`")
		}
		next, m, err := f.put(text, command)
		if err != nil {
			return nil, broken(a.File)
		}
		if has, made = true, m; missing {
			made = madeFile
		}
		return next, nil
	})
	switch {
	case known != nil && (err == foreign || err == nil && !has):
		known.Deleted = true // the person took it out, or has one of his own in its place
	case err == nil && known == nil:
		b.Entries = append(b.Entries, &entry{Agent: a.Kind, File: a.File, Made: made})
	case err == nil && !there:
		known.Made = made
	}
	return has, err
}

// Uninstall takes the entry out of every settings file that the book names, and of those of Asked, when its command is
// Lunafold's own. out are the names of the agents that had it, and notes has one line for each file in which it still is.
func Uninstall(bookFile string, agents []Agent) (out, notes []string) {
	b, was, _ := readBook(bookFile) // the files of Asked are looked at without it too
	recorded := slices.Clone(b.Entries)
	for _, a := range agents {
		if slices.Contains(Asked, a.Kind) && b.of(a) == nil {
			b.Entries = append(b.Entries, &entry{Agent: a.Kind, File: a.File})
		}
	}
	for _, e := range slices.Clone(b.Entries) {
		if e.Deleted {
			continue
		}
		known := slices.Contains(recorded, e)
		took, missing, err := uninstall(e)
		switch {
		case err != nil && known:
			notes = append(notes, "Lunafold's tools are still in "+e.File+": "+err.Error()+". Take out the entry lunafold by hand.")
		case err == nil && known && !took && !missing:
			e.Deleted = true
		default:
			b.drop(e)
		}
		if !took || err != nil {
			continue
		}
		name := e.File
		if i := slices.IndexFunc(agents, func(a Agent) bool { return a.Kind == e.Agent }); i >= 0 {
			name = agents[i].Name
			if agents[i].held() {
				notes = append(notes, "An older "+name+" is open and can bring Lunafold's tools back. If it does, take out the entry lunafold in "+e.File+".")
			}
		}
		out = append(out, name)
	}
	if err := b.save(bookFile, was); err != nil {
		notes = append(notes, bookFile+" cannot be written.")
	}
	return out, notes
}

func uninstall(e *entry) (took, missing bool, err error) {
	f := formOf(e.File)
	err = change(e.File, func(text []byte, none bool) ([]byte, error) {
		took, missing = false, none
		cur, there, err := f.command(text)
		if err != nil {
			return nil, broken(e.File)
		}
		if !there || !IsLunafold(cur) {
			return text, nil
		}
		next, err := f.take(text, e.Made)
		if err != nil {
			return nil, broken(e.File)
		}
		if took = true; e.Made == madeFile && len(bytes.TrimSpace(next)) == 0 {
			return nil, nil
		}
		return append([]byte{}, next...), nil // not nil: the file was there, and empty
	})
	return took, missing, err
}

func broken(file string) error {
	return errors.New(file + " has an error in it, or a form that Lunafold cannot change")
}
