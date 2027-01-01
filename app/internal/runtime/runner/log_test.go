package runner

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The runner's whole log goes through logsafe (D-563), not only the lines of the file sync and the agent
// state sync: a value of its own first line that could name a path is gone too.
func TestRunKeepsPathsOutOfItsOwnLines(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	var out bytes.Buffer
	log := slog.New(slog.NewJSONHandler(writer(func(line []byte) (int, error) {
		if bytes.Contains(line, []byte("waits for its owner")) { // without a device token it goes no further
			stop()
		}
		return out.Write(line)
	}), nil))
	o := Options{Version: "secret-project/1", Logger: log, Env: Env{Provider: "local", Home: t.TempDir(), Data: t.TempDir()}}
	if err := Run(ctx, o); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, `"msg":"runner starting","provider":"local"`) || !strings.Contains(got, "waits for its owner") || strings.Contains(got, "secret-project") {
		t.Errorf("no first line, or one with a path: %s", got)
	}
}

// The setup sends a person to this log when a server does not come up, so it says why, without the
// address of the request, which has slashes as a path has.
func TestRunSaysWhyItCannotEnroll(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var out bytes.Buffer
	log := slog.New(slog.NewJSONHandler(writer(func(line []byte) (int, error) {
		if bytes.Contains(line, []byte("enrollment failed")) {
			stop()
		}
		return out.Write(line)
	}), nil))
	noName := roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "router.example"}}
	})
	o := Options{Logger: log, HTTPClient: &http.Client{Transport: noName},
		Env: Env{RouterURL: "https://router.example", EnrollCode: "code", Provider: "local", Home: t.TempDir(), Data: t.TempDir()}}
	if err := Run(ctx, o); err != nil {
		t.Fatal(err)
	}
	if want := `"error":"router unreachable: Post: dial tcp: lookup router.example: no such host"`; !strings.Contains(out.String(), want) {
		t.Errorf("the log does not say %s: %s", want, out.String())
	}
}

type writer func([]byte) (int, error)

func (w writer) Write(p []byte) (int, error) { return w(p) }

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }
