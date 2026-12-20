package logsafe

import (
	"context"
	"log/slog"
)

// Handler wraps h for the components that log file paths (the file sync and the agent state sync,
// D-324): a line at info level or above goes on without them, a line below goes on as it is
// (machine.md §1.8, SEC-24). The attributes that carry a path (pathKeys) are dropped and an error is
// described by Err: its operation and cause, or its code.
func Handler(h slog.Handler) slog.Handler { return &handler{h: h} }

// pathKeys are the attribute keys under which those components log a path.
var pathKeys = map[string]bool{"path": true, "root": true, "cwd": true, "mount": true, "dir": true, "file": true}

type handler struct{ h slog.Handler }

func (p *handler) Enabled(ctx context.Context, l slog.Level) bool { return p.h.Enabled(ctx, l) }

func (p *handler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level < slog.LevelInfo {
		return p.h.Handle(ctx, r)
	}
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if a, ok := safe(a); ok {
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
		if a, ok := safe(a); ok {
			kept = append(kept, a)
		}
	}
	return &handler{h: p.h.WithAttrs(kept)}
}

func (p *handler) WithGroup(name string) slog.Handler { return &handler{h: p.h.WithGroup(name)} }

// safe is a without a path: false for an attribute that is one, an error as Err describes it, a
// group with its members checked.
func safe(a slog.Attr) (slog.Attr, bool) {
	if pathKeys[a.Key] {
		return slog.Attr{}, false
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		var kept []any
		for _, m := range v.Group() {
			if m, ok := safe(m); ok {
				kept = append(kept, m)
			}
		}
		return slog.Group(a.Key, kept...), true
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			return slog.String(a.Key, Err(err)), true
		}
	}
	return slog.Attr{Key: a.Key, Value: v}, true
}
