package logsafe

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Handler wraps h for the parts that work with the user's files: the file sync, the agent state sync
// and environment values (D-324). A line at info level or above goes on without file paths, a line
// below goes on as it is (machine.md §1.8, SEC-24). It loses the attributes that carry a path
// (pathKeys), every list, map and structure, and every text that can name a path (clean). An error is
// described by Err, never in its own words: here they also name a file without its folder.
func Handler(h slog.Handler) slog.Handler { return &handler{h: h, describe: Err} }

// Whole wraps h, a device's whole log, with the same rule (D-563). Only an error that Err has no word
// for but "internal" shows in its own words, when they name no path: they are what says why a server
// does not reach its router.
func Whole(h slog.Handler) slog.Handler { return &handler{h: h, describe: words} }

func words(err error) string {
	var ce *contract.Error
	if s := Err(err); s != string(contract.CodeInternal) || errors.As(err, &ce) {
		return s
	}
	if s, ok := clean(err.Error()); ok {
		return s
	}
	return string(contract.CodeInternal)
}

// pathKeys are the attribute keys under which the file sync and the agent state sync log a path.
var pathKeys = map[string]bool{"path": true, "root": true, "cwd": true, "mount": true, "dir": true, "file": true}

type handler struct {
	h        slog.Handler
	describe func(error) string
}

func (p *handler) Enabled(ctx context.Context, l slog.Level) bool { return p.h.Enabled(ctx, l) }

func (p *handler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level < slog.LevelInfo {
		return p.h.Handle(ctx, r)
	}
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if a, ok := p.safe(a); ok {
			out.AddAttrs(a)
		}
		return true
	})
	return p.h.Handle(ctx, out)
}

// WithAttrs keeps the rule for attributes set once for every line, whatever its level.
func (p *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	kept := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		if a, ok := p.safe(a); ok {
			kept = append(kept, a)
		}
	}
	return &handler{h: p.h.WithAttrs(kept), describe: p.describe}
}

func (p *handler) WithGroup(name string) slog.Handler {
	return &handler{h: p.h.WithGroup(name), describe: p.describe}
}

// safe is a without a path: false for an attribute that is or can hold one, an error as p describes
// it, a group with its members checked.
func (p *handler) safe(a slog.Attr) (slog.Attr, bool) {
	if pathKeys[a.Key] {
		return slog.Attr{}, false
	}
	v := a.Value
	if _, ok := v.Any().(error); !ok { // one that has words of its own for a log is described here all the same
		v = v.Resolve()
	}
	if v.Kind() == slog.KindAny || v.Kind() == slog.KindLogValuer {
		if err, ok := v.Any().(error); ok {
			v = slog.StringValue(p.describe(err))
		} else {
			switch r := reflect.ValueOf(v.Any()); r.Kind() {
			case reflect.String: // a named one, such as a lease status
				v = slog.StringValue(r.String())
			case reflect.Array, reflect.Slice, reflect.Map, reflect.Struct, reflect.Pointer:
				return slog.Attr{}, false
			}
		}
	}
	switch v.Kind() {
	case slog.KindGroup:
		var kept []any
		for _, m := range v.Group() {
			if m, ok := p.safe(m); ok {
				kept = append(kept, m)
			}
		}
		return slog.Group(a.Key, kept...), true
	case slog.KindString:
		s, ok := clean(v.String())
		return slog.String(a.Key, s), ok
	}
	return slog.Attr{Key: a.Key, Value: v}, true
}

var (
	packageName = regexp.MustCompile(`^@[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*$`)
	// address is the address of a request as net/http writes it into its errors: Post "https://...".
	address = regexp.MustCompile(` "(?:https?|wss?)://(?:[^"\\]|\\.)*"`)
	// noPath are the words with a slash that Go and the system use in errors and that name no file.
	noPath = regexp.MustCompile(`^(?i:i/o|input/output|net/http|fork/exec):?$`)
)

// clean is s without the addresses of requests, and false when s can still name a file or a folder:
// when a word of it has a slash or a backslash and is none of noPath. The name of a package may stay
// ("install failed", machine.md §1.8).
func clean(s string) (string, bool) {
	if packageName.MatchString(s) {
		return s, true
	}
	s = address.ReplaceAllString(s, "")
	return s, !slices.ContainsFunc(strings.Fields(s), func(word string) bool {
		return strings.ContainsAny(word, `/\`) && !noPath.MatchString(word)
	})
}
