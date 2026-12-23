package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Claude-format transcripts (claude-state.md §3): one JSON record per line; message records chain
// through parentUuid.

var (
	transcriptName = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.jsonl$`)
	sessionIDRe    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// transcriptPath is <cfg>/projects/<enc(realpath(cwd))>/<sid>.jsonl.
func (a *agent) transcriptPath(sid, cwd string) string {
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		real = filepath.Clean(cwd)
	}
	return filepath.Join(a.cfgDir, "projects", agentstate.Enc(agentstate.EncInput(real)), sid+".jsonl")
}

type transcript struct {
	mu       sync.Mutex
	path     string
	sid, cwd string
	parent   string // uuid of the last message record ("" → null)
}

// openTranscript continues an existing transcript (its last uuid becomes the parent).
func openTranscript(path, sid, cwd string) *transcript {
	t := &transcript{path: path, sid: sid, cwd: cwd}
	if data, err := os.ReadFile(path); err == nil {
		t.parent = lastUUID(data)
	}
	return t
}

func lastUUID(data []byte) string {
	last := ""
	for _, line := range bytes.Split(data, []byte("\n")) {
		var r struct {
			UUID string `json:"uuid"`
		}
		if json.Unmarshal(line, &r) == nil && r.UUID != "" {
			last = r.UUID
		}
	}
	return last
}

// lastMode is the permission mode of the transcript's last prompt, which records its own as Claude Code's do.
func lastMode(path string) string {
	data, _ := os.ReadFile(path)
	last := ""
	for _, line := range bytes.Split(data, []byte("\n")) {
		var r struct {
			Mode string `json:"permissionMode"`
		}
		if json.Unmarshal(line, &r) == nil && r.Mode != "" {
			last = r.Mode
		}
	}
	return last
}

func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// write appends one record.
func (t *transcript) write(rec map[string]any) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writeLocked(rec)
}

func (t *transcript) writeLocked(rec map[string]any) error {
	raw, err := contract.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(t.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// message appends a user, assistant or system record in the parentUuid chain and returns its uuid.
func (t *transcript) message(typ string, fields map[string]any) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	u := uuidV4()
	rec := map[string]any{"parentUuid": nil, "isSidechain": false, "userType": "external", "cwd": t.cwd,
		"sessionId": t.sid, "version": version, "type": typ, "uuid": u, "timestamp": now()}
	if t.parent != "" {
		rec["parentUuid"] = t.parent
	}
	for k, v := range fields {
		rec[k] = v
	}
	if err := t.writeLocked(rec); err != nil {
		return "", err
	}
	t.parent = u
	return u, nil
}

// meta appends a record without uuid (ai-title, last-prompt).
func (t *transcript) meta(typ string, fields map[string]any) error {
	rec := map[string]any{"type": typ, "sessionId": t.sid}
	for k, v := range fields {
		rec[k] = v
	}
	return t.write(rec)
}

// truncate removes the last n lines.
func (t *transcript) truncate(n int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	data, err := os.ReadFile(t.path)
	if err != nil {
		return err
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	keep := max(len(lines)-n, 0)
	out := bytes.Join(lines[:keep], nil)
	tmp := t.path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, t.path); err != nil {
		return err
	}
	t.parent = lastUUID(out)
	return nil
}

// turnEnded reports whether the transcript's last turn ended (claude adapter turn-state rules).
func turnEnded(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	ts, err := claude.TranscriptTurnState(f, st.Size())
	return ts != contract.TurnMidTurn, err
}

// listSessions finds transcripts under <cfg>/projects (session/list), filtered by cwd when set.
func (a *agent) listSessions(cwd string) []map[string]any {
	dirs, _ := os.ReadDir(filepath.Join(a.cfgDir, "projects"))
	var out []map[string]any
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(a.cfgDir, "projects", d.Name()))
		for _, f := range files {
			if !f.Type().IsRegular() || !transcriptName.MatchString(f.Name()) {
				continue
			}
			p := filepath.Join(a.cfgDir, "projects", d.Name(), f.Name())
			info, err := f.Info()
			if err != nil {
				continue
			}
			sessCwd, title := scanInfo(p)
			if sessCwd == "" || (cwd != "" && sessCwd != cwd) {
				continue
			}
			item := map[string]any{"sessionId": f.Name()[:36], "cwd": sessCwd,
				"updatedAt": info.ModTime().UTC().Format(time.RFC3339)}
			if title != "" {
				item["title"] = title
			}
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["sessionId"].(string) < out[j]["sessionId"].(string) })
	return out
}

// scanInfo returns the first recorded cwd and the latest title of a transcript.
func scanInfo(path string) (cwd, title string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 64<<20)
	for sc.Scan() {
		var r struct {
			Type, Cwd, AITitle, CustomTitle string
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if cwd == "" {
			cwd = r.Cwd
		}
		switch r.Type {
		case "ai-title":
			title = r.AITitle
		case "custom-title":
			title = r.CustomTitle
		}
	}
	return cwd, title
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
