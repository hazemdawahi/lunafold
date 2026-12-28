package main

import (
	"bufio"
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// typedAnswer is the line that a typed Codex says once its session is open and after each command.
type typedAnswer struct {
	OK        bool     `json:"ok"`
	Error     string   `json:"error,omitempty"`
	SessionID string   `json:"sessionId,omitempty"`
	File      string   `json:"file,omitempty"`
	Known     []string `json:"known,omitzero"`
}

// runCodexTyped is a person's own Codex in a terminal (agents.md §8.11): it opens, locks and writes its session as the other
// fake Codex does, with no client and no hook. What the conversation holds it reads once, when it opens it: a line that
// somebody else adds to the file later is not in known, as Codex would not give it to the model.
//
// Commands, one a line: say <text>, leave open, close, and close <ms>, which ends the terminal at once and keeps the
// session's lock for that long, as the background server of a real Codex does.
func runCodexTyped(args []string, in io.Reader, out io.Writer) int {
	answer := func(a typedAnswer) {
		raw, _ := contract.Marshal(a)
		_, _ = out.Write(append(raw, '\n'))
	}
	flags := flag.NewFlagSet("codex-typed", flag.ContinueOnError)
	home, cwd, id := flags.String("home", "", "CODEX_HOME"), flags.String("cwd", "", "the session's folder"), flags.String("resume", "", "a session's id")
	if err := flags.Parse(args); err != nil || *home == "" || *cwd == "" {
		answer(typedAnswer{Error: "codex-typed needs --home and --cwd"})
		return 2
	}
	options, err := codexOptionsOf(*home)
	if err != nil {
		answer(typedAnswer{Error: err.Error()})
		return 2
	}
	c := &codex{agent: newAgent(strings.NewReader(""), io.Discard, os.Getenv), codexOptions: options, home: *home, client: "codex-tui", source: "cli", chats: map[string]*codexChat{}}
	var failed *codexError
	if *id == "" {
		_, failed = c.start(*cwd)
	} else {
		_, failed = c.resume(*id, *cwd)
	}
	var s *codexChat
	for _, s = range c.chats { // the only one
	}
	if failed == nil && s.path == "" {
		c.close(s)
		failed = codexInternal("the session " + *id + " has no file")
	}
	if failed != nil {
		answer(typedAnswer{Error: strings.TrimSpace(fmt.Sprint(failed.Message, " ", failed.Data))})
		return 1
	}
	known := []string{}
	for _, m := range s.said() {
		if m["who"] != "tool" {
			known = append(known, m["text"])
		}
	}
	say := func() { answer(typedAnswer{OK: true, SessionID: s.id, File: s.path, Known: known}) }
	turn := func(text string) *codexTurn {
		t := s.begin(context.Background(), s.codexPolicy)
		t.prompt([]codexBlock{{Type: "text", Text: text}})
		known = append(known, text)
		return t
	}
	say()
	var stay time.Duration
	for r := bufio.NewReader(in); ; {
		line, err := r.ReadString('\n')
		command, text, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		switch ms, wrong := strconv.Atoi(cmp.Or(text, "0")); {
		case command == "say" && text != "":
			t := turn(text)
			t.say([]string{"heard " + text}, 0)
			t.finish()
			known = append(known, t.last)
			say()
		case command == "leave" && text == "open":
			turn("leave open")
			say()
		case command == "close" && wrong == nil:
			stay, err = time.Duration(ms)*time.Millisecond, io.EOF
		case command != "":
			answer(typedAnswer{Error: fmt.Sprintf("no command %q", command)})
		}
		if err != nil {
			break
		}
	}
	if stay > 0 {
		say()
		time.Sleep(stay)
	}
	c.close(s)
	if stay == 0 {
		say()
	}
	return 0
}
