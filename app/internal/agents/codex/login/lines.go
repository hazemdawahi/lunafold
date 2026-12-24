// Package login signs Codex in on a server, by a page in the browser of the person's computer or by a short code (agents.md
// §3.11, D-750). Serve is the half in the server's container and drives `codex app-server` there. Drive is the half at the
// person. Nothing calls them yet.
//
// A code, a link's parameters and what the browser brings back can sign somebody in. They stand in no error and no log.
package login

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	codePage     = "https://auth.openai.com/codex/device"
	callbackPath = "/auth/callback"
)

var (
	// codexPorts are the two that OpenAI sends a browser back to: Codex's own, and its second one when that is taken.
	codexPorts = []string{"1455", "1457"}

	// linkNames are all that Codex puts into its link (codex-rs/login/src/server.rs and src/oauth/authorization.rs).
	linkNames = []string{"response_type", "client_id", "redirect_uri", "scope", "resource", "state", "code_challenge", "code_challenge_method",
		"id_token_add_organizations", "codex_cli_simplified_flow", "originator", "allowed_workspace_id", "current_workspace_id", "login_hint", "connection"}

	// One page of one host. A shell would still find words of its own in it, such as &.
	linkShape  = regexp.MustCompile(`^https://auth\.openai\.com/oauth/authorize\?[A-Za-z0-9._~%&=+:/?,-]+$`)
	codeShape  = regexp.MustCompile(`^[A-Za-z0-9]{1,32}-[A-Za-z0-9]{1,32}$`)
	queryShape = regexp.MustCompile(`^[!"$-~]+$`) // one word of ASCII without a #
)

// link is OpenAI's page for one sign-in, whose answer comes back to host and port.
type link struct{ url, host, port, state string }

// parseLink is false for a link that is not exactly Codex's, or whose answer would not come back to this machine.
func parseLink(text string, ports []string) (link, bool) {
	u, err := url.Parse(text)
	if err != nil || !linkShape.MatchString(text) {
		return link{}, false
	}
	q, err := url.ParseQuery(u.RawQuery)
	for name, values := range q {
		if len(values) != 1 || !slices.Contains(linkNames, name) {
			return link{}, false
		}
	}
	back, web := strings.CutPrefix(q.Get("redirect_uri"), "http://")
	back, exact := strings.CutSuffix(back, callbackPath)
	host, port, _ := strings.Cut(back, ":")
	return link{text, host, port, q.Get("state")}, err == nil && q.Get("state") != "" && web && exact &&
		(host == "127.0.0.1" || host == "localhost") && slices.Contains(ports, port)
}

var errLong = errors.New("a line is too long")

func newLines(r io.Reader) *bufio.Reader {
	return bufio.NewReaderSize(r, contract.AgentSignInLineMaxBytes+len("\r\n"))
}

// nextLine returns the next whole line, good until the next call. After errLong the rest of that line comes next.
func nextLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return nil, errLong
	}
	return bytes.TrimSpace(line), err
}

// received is a line of the other half. bad: it was too long, and nothing comes after it.
type received struct {
	contract.AgentSignInLine
	bad bool
}

// receive reads the other half's lines until they end, which closes the channel, or until over. What is no line of theirs
// is left out: a server can greet first, and a newer half can say more.
func receive(r io.Reader, over <-chan struct{}) <-chan received {
	out := make(chan received)
	go func() {
		defer close(out)
		for in := newLines(r); ; {
			raw, err := nextLine(in)
			l := received{bad: errors.Is(err, errLong)}
			if err != nil && !l.bad {
				return
			}
			if !l.bad && json.Unmarshal(raw, &l.AgentSignInLine) != nil {
				continue
			}
			select {
			case out <- l:
			case <-over:
				return
			}
			if l.bad {
				return
			}
		}
	}()
	return out
}

// send writes one line. It does not wait for a reader that is gone longer than ctx.
func send(ctx context.Context, w io.Writer, line any) error {
	raw, err := contract.Marshal(line)
	if err != nil {
		return err
	}
	if len(raw) > contract.AgentSignInLineMaxBytes {
		return errLong
	}
	wrote := make(chan error, 1)
	go func() {
		_, err := w.Write(append(raw, '\n'))
		wrote <- err
	}()
	select {
	case err := <-wrote:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
