// The stand-in for the claude CLI in the day of a PC (never the real one; e2e/src/stubs.ts has the one of the other
// scenarios, a shell script). `--version` and `auth status` answer as Claude Code does. Without either it plays
// claude in a terminal: it writes itself into the list of live sessions, runs the hooks that stand in the owner's
// settings.json, keeps the conversation where Claude Code keeps it, and takes these lines:
//
//	say <text>    a reply: "claude says <text>"
//	work          a reply that goes on until Esc or Ctrl+C, then "interrupted"
//	ask           a command that needs a yes: the PermissionRequest hook, then "allowed" or "denied"
//	bye           the end
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const version = "2.1.347 (Claude Code)" // STUB_CLAUDE_VERSION

func main() {
	args := os.Args[1:]
	switch {
	case len(args) > 0 && (args[0] == "--version" || args[0] == "-v"):
		fmt.Println(version)
	case len(args) > 1 && args[0] == "auth" && args[1] == "status":
		os.Exit(status())
	case len(args) == 0 || args[0] == "--resume" || args[0] == "-r" || args[0] == "--session-id":
		play(args)
	default:
		fmt.Fprintln(os.Stderr, "lunafold e2e: the claude stand-in refuses:", args)
		os.Exit(3)
	}
}

func configDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func status() int {
	var login struct {
		End string `json:"loginExpiresAt"`
	}
	b, _ := os.ReadFile(filepath.Join(configDir(), ".credentials.json"))
	_ = json.Unmarshal(b, &login)
	if end, err := time.Parse(time.RFC3339, login.End); err != nil || time.Now().After(end) {
		fmt.Println(`{"loggedIn":false,"authMethod":"none","apiProvider":"firstParty"}`)
		return 1
	}
	fmt.Printf(`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","loginExpiresAt":%q}`+"\n", login.End)
	return 0
}

type session struct{ id, cwd, transcript, last string }

func play(args []string) {
	s := &session{id: newID()}
	if len(args) > 1 {
		s.id = args[1]
	}
	s.cwd, _ = os.Getwd()
	if real, err := filepath.EvalSymlinks(s.cwd); err == nil {
		s.cwd = real
	}
	folder := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(s.cwd, "-")
	s.transcript = filepath.Join(configDir(), "projects", folder, s.id+".jsonl")
	raw()
	live := filepath.Join(configDir(), "sessions", fmt.Sprintf("%d.json", os.Getpid()))
	_ = os.MkdirAll(filepath.Dir(live), 0o700)
	b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "sessionId": s.id, "cwd": s.cwd, "entrypoint": "cli"})
	_ = os.WriteFile(live, b, 0o600)
	defer os.Remove(live)
	s.hook("SessionStart", map[string]any{"source": "startup"})
	show("ready " + s.id)

	keys := make(chan rune, 100)
	go func() {
		in := bufio.NewReader(os.Stdin)
		for {
			r, _, err := in.ReadRune()
			if err != nil {
				close(keys)
				return
			}
			keys <- r
		}
	}()
	line := ""
	for r := range keys {
		if r != '\r' && r != '\n' {
			line += string(r)
			continue
		}
		word, rest, _ := strings.Cut(line, " ")
		line = ""
		switch word {
		case "say":
			s.reply(rest, "claude says "+rest)
			show("claude says " + rest)
		case "work":
			s.reply("work", "")
			show("working")
			for r := range keys {
				if r == 0x1b || r == 0x03 {
					break
				}
			}
			s.record("user", "[Request interrupted by user]")
			show("interrupted")
		case "ask":
			s.reply("ask", "")
			show(s.ask())
			s.hook("Stop", nil)
		case "bye":
			s.hook("SessionEnd", map[string]any{"reason": "prompt_input_exit"})
			return
		}
	}
}

// reply takes a prompt and answers it. Without an answer the reply goes on.
func (s *session) reply(prompt, answer string) {
	s.hook("UserPromptSubmit", map[string]any{"prompt": prompt})
	s.record("user", prompt)
	if answer != "" {
		s.record("assistant", answer)
		s.hook("Stop", nil)
	}
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// record adds one message to the conversation's file.
func (s *session) record(who, text string) {
	id := newID()
	message := map[string]any{"role": who, "content": text}
	if who == "assistant" {
		message = map[string]any{"id": "msg_" + id[:8], "type": "message", "role": who, "model": "fake", "stop_reason": "end_turn",
			"content": []any{map[string]any{"type": "text", "text": text}}}
	}
	var parent any
	if s.last != "" {
		parent = s.last
	}
	line, _ := json.Marshal(map[string]any{"parentUuid": parent, "isSidechain": false, "userType": "external", "cwd": s.cwd, "sessionId": s.id,
		"version": strings.Fields(version)[0], "type": who, "uuid": id, "timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "message": message})
	s.last = id
	_ = os.MkdirAll(filepath.Dir(s.transcript), 0o700)
	if f, err := os.OpenFile(s.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write(append(line, '\n'))
		f.Close()
	}
}

func show(text string) { fmt.Print(text + "\r\n") }

// ask runs the hook as Claude Code does before it shows its own question.
func (s *session) ask() string {
	out := s.hook("PermissionRequest", map[string]any{"permission_mode": "default", "tool_name": "Bash", "tool_input": map[string]any{"command": "make release", "description": "Builds it"}})
	var reply struct {
		Specific struct {
			Decision struct {
				Behavior string `json:"behavior"`
			} `json:"decision"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return fmt.Sprintf("no answer: %q", out)
	}
	switch reply.Specific.Decision.Behavior {
	case "allow":
		return "allowed"
	case "deny":
		return "denied"
	}
	return fmt.Sprintf("another answer: %q", out)
}

// hook runs what settings.json names for the event: the program with its arguments, without a shell.
func (s *session) hook(event string, extra map[string]any) []byte {
	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	b, err := os.ReadFile(filepath.Join(configDir(), "settings.json"))
	if err != nil || json.Unmarshal(b, &settings) != nil {
		show("no settings.json: " + event)
		return nil
	}
	input := map[string]any{"session_id": s.id, "cwd": s.cwd, "hook_event_name": event, "transcript_path": s.transcript}
	for k, v := range extra {
		input[k] = v
	}
	in, _ := json.Marshal(input)
	var out []byte
	for _, group := range settings.Hooks[event] {
		for _, h := range group.Hooks {
			cmd := exec.Command(h.Command, h.Args...)
			cmd.Stdin, cmd.Dir = bytes.NewReader(in), s.cwd
			o, err := cmd.Output()
			if err != nil {
				show(fmt.Sprintf("hook %s failed: %v", event, err))
			}
			out = append(out, o...)
		}
	}
	return out
}
