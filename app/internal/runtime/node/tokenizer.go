package node

import (
	"slices"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Tokenizer is a contract.Tokenizer whose profile can change while running: the machine learns
// the laptop's paths from welcome.laptopPaths (stream.md §5, IM-11), and a device its environment files (values.md §6.7).
// Each call works with one table from its first byte to its last.
type Tokenizer struct {
	build func(contract.PathProfile, ...string) (contract.Tokenizer, error)

	change  sync.Mutex // one rebuild at a time
	secrets []string   // only ever longer: a conversation still holds a value that was taken back
	folders []string   // of the sessions (AddFolder), for the next table too
	known   map[string]bool

	mu  sync.RWMutex
	cur contract.Tokenizer
}

var _ contract.Tokenizer = (*Tokenizer)(nil)

func newTokenizer(build func(contract.PathProfile, ...string) (contract.Tokenizer, error), p contract.PathProfile, secrets []string) (*Tokenizer, error) {
	t := &Tokenizer{build: build, secrets: slices.Clone(secrets)}
	if err := t.SetProfile(p); err != nil {
		return nil, err
	}
	return t, nil
}

// SetProfile rebuilds the prefix table for p.
func (t *Tokenizer) SetProfile(p contract.PathProfile) error {
	t.change.Lock()
	defer t.change.Unlock()
	return t.rebuild(p)
}

// SetSecrets adds the values of this device's environment files to the secrets it replaces. All that it had before stay.
func (t *Tokenizer) SetSecrets(values []string) error {
	t.change.Lock()
	defer t.change.Unlock()
	known := make(map[string]bool, len(t.secrets))
	for _, s := range t.secrets {
		known[s] = true
	}
	before := len(t.secrets)
	for _, v := range values {
		if !known[v] {
			known[v] = true
			t.secrets = append(t.secrets, v)
		}
	}
	if len(t.secrets) == before {
		return nil
	}
	return t.rebuild(t.Profile())
}

// AddFolder makes the folder of a session known to the built tokenizer (agentstate's, on a PC), and to each one after it. A
// folder is looked up on the disk once.
func (t *Tokenizer) AddFolder(cwd string) {
	t.change.Lock()
	defer t.change.Unlock()
	if t.known[cwd] {
		return
	}
	if t.known == nil {
		t.known = map[string]bool{}
	}
	t.known[cwd] = true
	t.folders = append(t.folders, cwd)
	addFolder(t.get(), cwd)
}

func addFolder(t contract.Tokenizer, cwd string) {
	if a, ok := t.(interface{ AddFolder(string) }); ok {
		a.AddFolder(cwd)
	}
}

// rebuild makes the table that the next call works with. t.change is held.
func (t *Tokenizer) rebuild(p contract.PathProfile) error {
	next, err := t.build(p, t.secrets...)
	if err != nil {
		return err
	}
	for _, f := range t.folders {
		addFolder(next, f)
	}
	t.mu.Lock()
	t.cur = next
	t.mu.Unlock()
	return nil
}

func (t *Tokenizer) get() contract.Tokenizer {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cur
}

func (t *Tokenizer) Profile() contract.PathProfile { return t.get().Profile() }

func (t *Tokenizer) TokenizeFile(logicalPath string, data []byte) ([]byte, error) {
	return t.get().TokenizeFile(logicalPath, data)
}

func (t *Tokenizer) DetokenizeFile(logicalPath string, data []byte) ([]byte, error) {
	return t.get().DetokenizeFile(logicalPath, data)
}

func (t *Tokenizer) TokenizeString(s string) string   { return t.get().TokenizeString(s) }
func (t *Tokenizer) DetokenizeString(s string) string { return t.get().DetokenizeString(s) }

// RedactOwnSecrets forwards to the built tokenizer when it replaces this device's secrets (A2's
// agentstate.SecretRedactor, stream.md §8.7), so the wrapper does not hide it; else s unchanged.
func (t *Tokenizer) RedactOwnSecrets(s string) string {
	if r, ok := t.get().(interface{ RedactOwnSecrets(string) string }); ok {
		return r.RedactOwnSecrets(s)
	}
	return s
}

// OpenSecret is how many bytes at the end of s could be the beginning of one of this device's secrets (agentstate's
// Tokenizer), 0 where the built tokenizer cannot tell.
func (t *Tokenizer) OpenSecret(s string) int {
	if o, ok := t.get().(interface{ OpenSecret(string) int }); ok {
		return o.OpenSecret(s)
	}
	return 0
}
