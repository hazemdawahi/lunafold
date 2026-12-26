package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// What a client writes reaches the socket and the answer comes back, also when nobody listened at first.
func TestCarry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	l, err := listen("0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { carry(l, path); close(done) }()
	ask := func() string {
		c, err := net.Dial("tcp4", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, _ = io.WriteString(c, "ping")
		_ = c.(*net.TCPConn).CloseWrite()
		b, _ := io.ReadAll(c)
		return string(b)
	}
	if got := ask(); got != "" {
		t.Fatalf("nobody listens, and it says %q", got)
	}
	s, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go func() {
		for {
			c, err := s.Accept()
			if err != nil {
				return
			}
			b, _ := io.ReadAll(c)
			_, _ = c.Write(append(b, " pong"...))
			_ = c.Close()
		}
	}()
	if got := ask(); got != "ping pong" {
		t.Fatalf("%q", got)
	}
	_ = l.Close()
	<-done
	for _, bad := range []string{"", "70000", "x", "-1", "0.0.0.0:80"} {
		if l, err := listen(bad); err == nil {
			l.Close()
			t.Errorf("%q is a port", bad)
		}
	}
}

// The program sees a terminal, reads what is typed, and its status comes back.
func TestTerminal(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LF_TERMINAL_TEST", "1")
	in, typed := io.Pipe()
	defer typed.Close()
	go func() { _, _ = io.WriteString(typed, "hello\r") }()
	var out bytes.Buffer
	code, err := terminal([]string{exe}, in, &out)
	if err != nil || code != 7 || !bytes.Contains(out.Bytes(), []byte("read hello")) {
		t.Fatalf("%d %v %q", code, err, out.String())
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("LF_TERMINAL_TEST") == "" {
		os.Exit(m.Run())
	}
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		os.Stdout.WriteString("no terminal")
		os.Exit(1)
	}
	line := make([]byte, 100)
	n, _ := os.Stdin.Read(line)
	os.Stdout.WriteString("read " + string(line[:n]))
	os.Exit(7)
}
