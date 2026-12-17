package node

import (
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Tokenizer is a contract.Tokenizer whose profile can change while running: the machine learns
// the laptop's paths from welcome.laptopPaths (stream.md §5, IM-11).
type Tokenizer struct {
	build   func(contract.PathProfile, ...string) (contract.Tokenizer, error)
	secrets []string

	mu  sync.RWMutex
	cur contract.Tokenizer
}

var _ contract.Tokenizer = (*Tokenizer)(nil)

func newTokenizer(build func(contract.PathProfile, ...string) (contract.Tokenizer, error), p contract.PathProfile, secrets []string) (*Tokenizer, error) {
	t := &Tokenizer{build: build, secrets: secrets}
	if err := t.SetProfile(p); err != nil {
		return nil, err
	}
	return t, nil
}

// SetProfile rebuilds the prefix table for p.
func (t *Tokenizer) SetProfile(p contract.PathProfile) error {
	next, err := t.build(p, t.secrets...)
	if err != nil {
		return err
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
