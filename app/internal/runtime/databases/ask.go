package databases

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Answer is who is at a port of this computer.
type Answer int

const (
	Nobody  Answer = iota
	Another        // somebody, and no server of the kind, or not yet: Docker's own proxy takes calls while a database still starts
	Answers        // a server of the kind, by its first bytes. Nobody signs in.
)

// hello is what a client of each kind says before it signs in, and how a server of the kind begins its answer.
var hello = map[contract.DatabaseKind]struct {
	says    string
	answers []string
}{
	contract.DatabasePostgres: {"\x00\x00\x00\x08\x04\xd2\x16\x2f", []string{"S", "N"}}, // SSLRequest: 8 bytes with the number 80877103
	contract.DatabaseRedis:    {"PING\r\n", []string{"+PONG", "-NOAUTH", "-DENIED"}},
}

// Ask asks a port by its kind, for at most projectServiceAskMs. Of a kind that Lunafold does not start it only says whether
// somebody is there.
func Ask(ctx context.Context, kind contract.DatabaseKind, port int) Answer {
	conn, err := Dial(ctx, port)
	if err != nil {
		return Nobody
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	_ = conn.SetDeadline(time.Now().Add(contract.ProjectServiceAskMs * time.Millisecond))
	h := hello[kind]
	if h.says == "" {
		return Another
	}
	if _, err := io.WriteString(conn, h.says); err != nil {
		return Another
	}
	said, b := "", make([]byte, 16)
	for {
		n, err := conn.Read(b)
		said += string(b[:n])
		open := false // it can still become an answer
		for _, a := range h.answers {
			if strings.HasPrefix(said, a) {
				return Answers
			}
			open = open || strings.HasPrefix(a, said)
		}
		if err != nil || !open {
			return Another
		}
	}
}
