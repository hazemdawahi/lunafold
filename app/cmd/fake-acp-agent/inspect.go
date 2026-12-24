package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Commands that let a test see what the agent sees: the files of its working directory and the
// conversation it would send to the model.

// readFile is fake:read <rel>: a Read tool call whose result is the file's text.
func (t *turnRun) readFile(rel string) {
	path := filepath.Join(t.cwd, filepath.FromSlash(rel))
	t.tool("Read", map[string]any{"file_path": path}, "in_progress", func(string) (string, bool, any) {
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return "path is outside the working directory", true, nil
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return "File does not exist.", true, nil
		}
		if err != nil {
			return err.Error(), true, nil
		}
		return string(data), false, nil
	})
}

// quote is fake:quote <rel>: the agent repeats the file in its reply, as a model does with what it read.
func (t *turnRun) quote(rel string) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		t.say("path is outside the working directory")
		return
	}
	data, err := os.ReadFile(filepath.Join(t.cwd, filepath.FromSlash(rel)))
	if err != nil {
		t.say("nothing to quote")
		return
	}
	t.say(string(data))
}

// list is fake:ls <rel>: a Bash `ls -1A` whose result is the directory's names, one per line.
func (t *turnRun) list(rel string) {
	if rel == "" {
		rel = "."
	}
	t.tool("Bash", map[string]any{"command": "ls -1A " + rel}, "in_progress", func(string) (string, bool, any) {
		if !filepath.IsLocal(filepath.FromSlash(rel)) && rel != "." {
			return "path is outside the working directory", true, nil
		}
		entries, err := os.ReadDir(filepath.Join(t.cwd, filepath.FromSlash(rel)))
		if err != nil {
			return "ls: " + rel + ": No such file or directory", true, nil
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		return strings.Join(names, "\n"), false, nil
	})
}

// contextRecord is one message of the conversation the agent resumed.
type contextRecord struct {
	UUID           string `json:"uuid"`
	Type           string `json:"type"`
	CompactSummary bool   `json:"compactSummary,omitempty"`
	Boundary       bool   `json:"boundary,omitempty"`
	Text           string `json:"text"`
}

// context is fake:context: the agent says "context " + JSON {"chain": [...]}, the messages it would
// send to the model, oldest first. Like Claude Code loading a session, it follows parentUuid from the
// transcript's last message back to a record without a parent: the first record, or the last
// compact_boundary (whose summary record and everything after it is the context; nothing before).
// Tool results and tool uses are named, not quoted (their text holds device paths).
func (t *turnRun) context() {
	t.flush(nil)
	t.tr.mu.Lock()
	data, err := os.ReadFile(t.tr.path)
	leaf := t.tr.parent
	t.tr.mu.Unlock()
	if err != nil {
		t.say("context error: " + err.Error())
		return
	}
	type rec struct {
		parent *string
		out    contextRecord
	}
	byID := map[string]rec{}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var r struct {
			UUID             string  `json:"uuid"`
			ParentUUID       *string `json:"parentUuid"`
			Type             string  `json:"type"`
			Subtype          string  `json:"subtype"`
			IsCompactSummary bool    `json:"isCompactSummary"`
			Message          struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &r) != nil || r.UUID == "" {
			continue
		}
		byID[r.UUID] = rec{parent: r.ParentUUID, out: contextRecord{UUID: r.UUID, Type: r.Type,
			CompactSummary: r.IsCompactSummary, Boundary: r.Type == "system" && r.Subtype == "compact_boundary",
			Text: contentText(r.Message.Content)}}
	}
	var chain []contextRecord
	seen := map[string]bool{}
	for id := leaf; id != "" && !seen[id]; {
		r, ok := byID[id]
		if !ok {
			break
		}
		seen[id] = true
		chain = append(chain, r.out)
		if r.parent == nil {
			break
		}
		id = *r.parent
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	raw, err := json.Marshal(map[string]any{"chain": chain})
	if err != nil {
		t.say("context error: " + err.Error())
		return
	}
	t.say("context " + string(raw))
}

// contentText is a message's text: a string content, or its text blocks joined; tool blocks are
// named only.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "tool_use":
			parts = append(parts, "tool_use:"+b.Name)
		case "tool_result":
			parts = append(parts, "tool_result")
		}
	}
	return strings.Join(parts, "")
}
