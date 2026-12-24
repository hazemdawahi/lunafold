package services

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// startRedis goes on after head. The configuration comes on standard input, since the password is in it, and what
// redis-server says about it goes nowhere: it repeats the line that it does not like. setsid is before it, since the one that
// goes to the background may still be of this script's group when the script ends, and end with it.
const startRedis = head + `command -v redis-server >/dev/null || { echo "it is not installed on this machine" >&2; exit 1; }
[ -d data ] || { mkdir data && echo new || exit 1; }
rm -f data/redis.pid || exit 1
[ ! -e log ] || mv -f log log.1
setsid redis-server - >/dev/null 2>&1 || { echo "it does not take its configuration" >&2; exit 1; }
`

// redis brings the server up. The numbered databases are always there, so made says that all of them are new.
func (p place) redis(ctx context.Context, s needs.Service) (made bool, version string, err error) {
	if strings.ContainsAny(s.User, " \x00") {
		return false, "", fmt.Errorf("Redis does not take the user of the address (%s)", s.From)
	}
	ask := func() (a answer, words string, err error) {
		a, words, version = askRedis(ctx, s)
		return a, words, nil
	}
	err = p.bring(ctx, ask, func(mode string) error {
		// An unknown locale in the caller's environment would keep it from starting.
		new, err := p.run(ctx, startRedis, machine.Command{Env: []string{"LC_ALL=C.UTF-8"}, Stdin: []byte(redisConfig(p.dir, s))}, mode)
		made = made || new
		return err
	})
	return made, version, err
}

// redisConfig: every write is in the append only file before its answer goes out, so a hard stop of the program loses none.
// Without "appendfsync no" Redis holds writes back for up to two seconds while the disk is busy. The system brings the file
// to the disk, so a power cut can cost the last half minute.
func redisConfig(dir string, s needs.Service) string {
	data := filepath.Join(dir, "data")
	lines := []string{"bind 127.0.0.1 -::1", "port " + strconv.Itoa(s.Port), "daemonize yes", "dir " + word(data),
		"pidfile " + word(filepath.Join(data, "redis.pid")), "logfile " + word(filepath.Join(dir, "log")), "appendonly yes", "appendfsync no", `save ""`,
		"databases " + strconv.Itoa(max(16, index(s)+1))}
	if s.Password != "" {
		lines = append(lines, "requirepass "+word(string(s.Password)))
		if s.User != "" && s.User != "default" {
			lines = append(lines, "user "+word(s.User)+" on "+word(">"+string(s.Password))+" ~* &* +@all")
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// word is a value as redis.conf reads it, with every odd byte as \xHH.
func word(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '/' || c == '-' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, `\x%02x`, c)
		}
	}
	return `"` + b.String() + `"`
}

// index is the number of the database in the address, 0 when it has none.
func index(s needs.Service) int {
	n, err := strconv.Atoi(s.Database)
	if err != nil || n < 0 || n > machine.RedisDatabaseMax {
		return 0
	}
	return n
}

// askRedis is the project's own first words to the server.
func askRedis(ctx context.Context, s needs.Service) (a answer, words, version string) {
	unknown := fmt.Sprintf("port %d is in use by a program that is no Redis, and the project expects Redis there (%s). End it, or give the project another port", s.Port, s.From)
	conn, err := (&net.Dialer{Timeout: machine.ProjectServiceAskMs * time.Millisecond}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port)))
	if errors.Is(err, syscall.ECONNREFUSED) && !held(ctx, s.Port) {
		return nobody, "", ""
	}
	if err != nil {
		return stranger, unknown, ""
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(machine.ProjectServiceAskMs * time.Millisecond))
	r := bufio.NewReader(conn)
	say := func(parts ...string) string {
		var b strings.Builder
		fmt.Fprintf(&b, "*%d\r\n", len(parts))
		for _, part := range parts {
			fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(part), part)
		}
		if _, err := io.WriteString(conn, b.String()); err != nil {
			return ""
		}
		return reply(r)
	}
	auth := []string{"AUTH", string(s.Password)}
	if s.User != "" {
		auth = []string{"AUTH", s.User, string(s.Password)}
	}
	if s.Password != "" {
		if got := say(auth...); strings.HasPrefix(got, "-") {
			return refused, fmt.Sprintf("Redis on port %d runs with another password than the project has (%s). Another project uses it, or a program of yours started it", s.Port, s.From), ""
		} else if got != "+OK" {
			return stranger, unknown, ""
		}
	}
	switch got := say("SELECT", strconv.Itoa(index(s))); {
	case strings.HasPrefix(got, "-LOADING"):
		return waiting, "", ""
	case strings.HasPrefix(got, "-NOAUTH"):
		return refused, fmt.Sprintf("Redis on port %d asks for a password, and the project has none (%s). Another project uses it, or a program of yours started it", s.Port, s.From), ""
	case strings.HasPrefix(got, "-"):
		return refused, fmt.Sprintf("Redis on port %d does not let the project in with its address (%s)", s.Port, s.From), ""
	case got != "+OK":
		return stranger, unknown, ""
	}
	for l := range strings.Lines(say("INFO", "server")) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "redis_version:"); ok {
			version = v
		}
	}
	return up, "", version
}

// reply is one answer: a line with its sign, or the text of a longer one. "" is anything that is no Redis.
func reply(r *bufio.Reader) string {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(line))
	n, ok := strings.CutPrefix(text, "$")
	if !ok {
		if strings.HasPrefix(text, "+") || strings.HasPrefix(text, "-") {
			return text
		}
		return ""
	}
	size, err := strconv.Atoi(n)
	if err != nil || size < 0 || size > 1<<20 {
		return ""
	}
	b := make([]byte, size+2)
	if _, err := io.ReadFull(r, b); err != nil {
		return ""
	}
	return string(b[:size])
}
