package localtools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Source says where a global package of this computer came from (agents.md §5.1), which npm does not record. It is public
// when this npm takes the name from npm's public registry, and that registry's record of the version has the commands and
// the dependencies of the package here; "" when the registry did not answer.
func (n *Npm) Source(ctx context.Context, name, version string) contract.ToolSource {
	t := Tool{Name: name, Version: version, Source: SourcePublic}
	if refuse(t) != "" || n.elsewhere(name) != "" {
		return contract.ToolOther
	}
	data, err := os.ReadFile(filepath.Join(n.Folder, filepath.FromSlash(name), "package.json"))
	var own manifest
	if err != nil || json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &own) != nil {
		return ""
	}
	limited, cancel := context.WithTimeout(ctx, contract.ToolListTimeoutMs*time.Millisecond)
	defer cancel()
	record, err := n.record(limited, t)
	switch {
	case errors.Is(err, errGone):
		return contract.ToolOther
	case err != nil:
		return ""
	}
	mine, _ := own.bins(nil)
	theirs, _ := record.bins(nil)
	if own.Name != name || own.Version != version || !maps.Equal(mine, theirs) || !maps.Equal(own.needs(), record.needs()) {
		return contract.ToolOther
	}
	return contract.ToolPublic
}

// needs are the dependencies of a package. An older npm published the optional ones among the others too.
func (m manifest) needs() map[string]string {
	out := map[string]string{}
	for _, raw := range []json.RawMessage{m.rawDeps, m.rawOptional} {
		var some map[string]string
		_ = json.Unmarshal(raw, &some)
		maps.Copy(out, some)
	}
	return out
}

// elsewhere names whose tools this npm takes from another registry than npm's public one, when name is one of them.
func (n *Npm) elsewhere(name string) string {
	scope := ""
	if strings.HasPrefix(name, "@") {
		scope, _, _ = strings.Cut(name, "/")
	}
	_, own := n.Scopes[scope]
	_, all := n.Scopes[""]
	switch {
	case own && scope != "":
		return scope
	case own || all:
		return "its tools"
	}
	return ""
}

// Sources answers Source for the list of this computer's tools. It asks once for each version.
type Sources struct {
	Env      func() []string
	Registry string // Registry when it is ""; a test sets its own

	mu    sync.Mutex
	npm   *Npm
	until time.Time // the npm that was found counts until then
	known map[string]contract.ToolSource
}

// Of is Source of the npm on this computer's PATH; "" while there is none, or no answer.
func (s *Sources) Of(ctx context.Context, name, version string) contract.ToolSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := name + "@" + version
	if known := s.known[key]; known != "" {
		return known
	}
	if now().After(s.until) {
		// Also after a failure: a list asks for each of its tools.
		s.npm, _ = Find(ctx, s.Env())
		s.until = now().Add(time.Minute)
		if s.npm != nil && s.Registry != "" {
			s.npm.Registry = s.Registry
		}
	}
	if s.npm == nil {
		return ""
	}
	from := s.npm.Source(ctx, name, version)
	if from != "" {
		if s.known == nil {
			s.known = map[string]contract.ToolSource{}
		}
		s.known[key] = from
	}
	return from
}
