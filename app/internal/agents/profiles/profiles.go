// Package profiles is what one device knows of the agents (agent-profiles.md §2, §8): the shipped profiles and the
// person's own files, which agents this computer has, whether each is signed in, and a machine's pinned copies.
package profiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Problem is a file that adds no agent, and why, in one line that does not name the file.
type Problem struct {
	File string
	Err  error
}

// Load returns the shipped profiles, then the agents of the person's files in dir (~/.lunafold/agents; "" on a machine),
// and what is wrong with each file it left out. Only *.json files are his: setup keeps an adapter in that folder too. A
// folder that is a link does not count: it can lead into one that Lunafold syncs, where a web page could write an agent.
// detect names the kind of credential that a text holds, "" for none (agentstate.DetectSecret).
func Load(dir string, detect func(string) string) ([]contract.AgentProfile, []Problem) {
	ps := contract.AgentProfiles()
	for _, d := range []string{dir, filepath.Dir(dir)} {
		if st, err := os.Lstat(d); err == nil && st.Mode()&fs.ModeSymlink != 0 {
			return ps, []Problem{{File: d, Err: errors.New("must be a folder, not a link")}}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ps, []Problem{{File: dir, Err: cause(err)}}
	}
	var problems []Problem
	most := len(ps) + contract.OwnAgentsMax
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || !strings.EqualFold(filepath.Ext(e.Name()), ".json") {
			continue // hidden ones are an editor's own copies
		}
		p, err := readOwn(dir, e, detect)
		if err == nil && len(ps) == most {
			err = fmt.Errorf("only the first %d agents count", contract.OwnAgentsMax)
		}
		if err != nil {
			problems = append(problems, Problem{File: e.Name(), Err: cause(err)})
			continue
		}
		ps = append(ps, p)
	}
	return ps, problems
}

func readOwn(dir string, e fs.DirEntry, detect func(string) string) (contract.AgentProfile, error) {
	if !e.Type().IsRegular() {
		return contract.AgentProfile{}, errors.New("must be a file, not a link or a folder")
	}
	f, err := os.Open(filepath.Join(dir, e.Name()))
	if err != nil {
		return contract.AgentProfile{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, contract.OwnAgentFileMaxBytes+1)) // with the byte too many OwnAgent refuses it
	if err != nil {
		return contract.AgentProfile{}, err
	}
	text := bytes.TrimRight(data, " \t\r\n")
	if bad, ok := errors.AsType[*json.SyntaxError](json.Unmarshal(text, new(any))); ok && len(data) <= contract.OwnAgentFileMaxBytes {
		return contract.AgentProfile{}, fmt.Errorf("line %d: %w", 1+bytes.Count(text[:max(0, bad.Offset-1)], []byte("\n")), bad)
	}
	p, err := contract.OwnAgent(e.Name(), data)
	if err == nil && slices.ContainsFunc(slices.Concat(p.Own.Command, p.Own.Login, slices.Collect(maps.Values(p.Own.Env))), func(s string) bool { return detect(s) != "" }) {
		err = errors.New("holds a key or a token: sign in with the agent itself")
	}
	return p, err
}

// cause is err without the code, path or address in front of it, for a line that names those itself or must not.
func cause(err error) error {
	if e, ok := errors.AsType[*contract.Error](err); ok {
		return errors.New(e.Message)
	}
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err
	}
	if e, ok := errors.AsType[*fs.PathError](err); ok {
		return e.Err
	}
	if e, ok := errors.AsType[*os.LinkError](err); ok {
		return e.Err
	}
	return err
}
