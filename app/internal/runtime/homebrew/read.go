package homebrew

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What Homebrew has is read from its folders alone (environment.md §11.1): no list starts brew.

// receipt is what Homebrew writes beside each thing that it installs.
type receipt struct {
	OnRequest *bool `json:"installed_on_request"`
	Time      int64 `json:"time"`
	Source    struct {
		Tap string `json:"tap"`
	} `json:"source"`
}

func readReceipt(path string) (r receipt, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return r, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, contract.JsonBodyMaxBytes))
	return r, err == nil && json.Unmarshal(b, &r) == nil
}

// Read is what the owner asked Homebrew at prefix for, nil when there is none, and after the end of ctx. sizes: with what each
// takes, for which it looks at every file.
func Read(ctx context.Context, prefix string, sizes bool) *contract.HomebrewList {
	if prefix == "" {
		return nil
	}
	size := func(paths ...string) *int64 {
		if !sizes {
			return nil
		}
		return size(ctx, paths...)
	}
	h := &contract.HomebrewList{Formulae: []contract.HomebrewPackage{}, Casks: []contract.HomebrewPackage{}, Taps: []string{}}
	cellar := filepath.Join(prefix, "Cellar")
	for _, name := range folders(cellar) {
		if p, ok := formula(filepath.Join(cellar, name), name, size); ok {
			h.Formulae = append(h.Formulae, p)
		}
	}
	caskroom := filepath.Join(prefix, "Caskroom")
	for _, name := range folders(caskroom) {
		if p, ok := cask(filepath.Join(caskroom, name), name, size); ok {
			h.Casks = append(h.Casks, p)
		}
	}
	taps := tapsOf(prefix)
	for _, user := range folders(taps) {
		for _, repo := range folders(filepath.Join(taps, user)) {
			if name, ok := strings.CutPrefix(repo, "homebrew-"); ok && !strings.EqualFold(user, "homebrew") {
				h.Taps = append(h.Taps, strings.ToLower(user+"/"+name))
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	m := contract.ToolingManifest{Homebrew: h}
	m.Clean()
	return h
}

// formula is the newest version in dir, when the owner asked for it.
func formula(dir, name string, size func(...string) *int64) (p contract.HomebrewPackage, ok bool) {
	var newest receipt
	for _, version := range folders(dir) {
		if r, read := readReceipt(filepath.Join(dir, version, "INSTALL_RECEIPT.json")); read && (p.Version == "" || r.Time > newest.Time) {
			newest, p.Version = r, version
		}
	}
	if p.Version == "" || newest.OnRequest == nil || !*newest.OnRequest || newest.Source.Tap == "" || isAgent(name, false) {
		return p, false // one without a tap comes from a file of the owner: nobody else has it
	}
	p.Name, p.Tap = name, foreign(newest.Source.Tap)
	if p.Valid() {
		p.Bytes = size(filepath.Join(dir, p.Version))
	}
	return p, p.Valid()
}

func cask(dir, name string, size func(...string) *int64) (p contract.HomebrewPackage, ok bool) {
	r, read := readReceipt(filepath.Join(dir, ".metadata", "INSTALL_RECEIPT.json"))
	if !read || r.OnRequest != nil && !*r.OnRequest || r.Source.Tap == "" {
		return p, false
	}
	// The receipt keeps its old version when Homebrew upgrades: the folder has the one that is here.
	var newest time.Time
	p.Name, p.Tap = name, foreign(r.Source.Tap)
	for _, version := range folders(dir) {
		if st, err := os.Stat(filepath.Join(dir, version)); err == nil && (p.Version == "" || st.ModTime().After(newest)) {
			p.Version, newest = version, st.ModTime()
		}
	}
	if !p.Valid() {
		return p, false
	}
	at := filepath.Join(dir, p.Version)
	list, _ := os.ReadDir(at)
	paths, app := []string{at}, false
	for _, e := range list {
		app = app || strings.HasSuffix(e.Name(), ".app")
		if to, err := filepath.EvalSymlinks(filepath.Join(at, e.Name())); err == nil && e.Type()&os.ModeSymlink != 0 {
			paths = append(paths, to) // the app itself is in the folder of the apps
		}
	}
	if isAgent(name, app) {
		return p, false
	}
	p.Bytes = size(paths...)
	return p, true
}

// foreign is a tap that is not Homebrew's own, "" for its own.
func foreign(tap string) string {
	if tap = strings.ToLower(tap); strings.HasPrefix(tap, "homebrew/") {
		return ""
	}
	return tap
}

func tapsOf(prefix string) string {
	if old := filepath.Join(prefix, "Homebrew", "Library", "Taps"); isFolder(old) { // on an Intel Mac
		return old
	}
	return filepath.Join(prefix, "Library", "Taps")
}

// isAgent reports whether name is an agent that its maker installs. An app counts only under the name of the agent's
// package: "claude" is Claude's app, and Claude Code is "claude-code".
func isAgent(name string, app bool) bool {
	name, _, _ = strings.Cut(name, "@")
	for _, p := range contract.AgentProfiles() {
		if npm := p.Install.Machine.Npm; npm != nil && name == npm.Package[strings.LastIndex(npm.Package, "/")+1:] {
			return true
		}
		for _, command := range p.Find.Commands {
			if name == command && !app {
				return true
			}
		}
	}
	return false
}

// Changed is another text when something was installed, upgraded or removed since: by Homebrew at prefix ("" for none) or by
// a manager of runtimes in home.
func Changed(prefix, home string) string {
	h := sha256.New()
	stamp := func(path string) {
		if st, err := os.Stat(path); err == nil {
			fmt.Fprintf(h, "%q %d %d\n", path, st.ModTime().UnixNano(), st.Size())
		}
	}
	below := func(dir string) (all []string) {
		stamp(dir)
		for _, name := range folders(dir) {
			all = append(all, filepath.Join(dir, name))
		}
		return all
	}
	if prefix != "" {
		for _, name := range below(filepath.Join(prefix, "Cellar")) {
			for _, version := range below(name) {
				stamp(version) // where the receipt is written again
			}
		}
		for _, name := range below(filepath.Join(prefix, "Caskroom")) {
			stamp(name)
			stamp(filepath.Join(name, ".metadata"))
		}
		for _, user := range below(tapsOf(prefix)) {
			below(user)
		}
	}
	for _, dir := range nodeFolders(home) {
		below(dir.path)
	}
	below(uvPythons(home))
	stamp(bunIn(home))
	for _, toolchain := range below(toolchains(home)) {
		stamp(rustcIn(toolchain))
	}
	return hex.EncodeToString(h.Sum(nil))
}
