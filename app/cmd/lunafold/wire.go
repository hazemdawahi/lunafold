package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/localtools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// components wires A1 (sync) and A2 (agentstate, agents/claude) into the runtime (architecture.md §5.1).
func components() node.Components {
	backgroundOnly := !contract.SessionsOn(os.Environ())
	return node.Components{
		Storage: func(o node.StorageOptions) (contract.Storage, error) {
			return lfsync.NewStorage(lfsync.StorageOptions{BaseURL: o.BaseURL, Token: o.Token, UserAgent: o.UserAgent,
				HTTPClient: o.HTTPClient, Clock: o.Clock, Caps: o.Caps, UploadConcurrency: o.UploadConcurrency})
		},
		Syncer:    lfsync.New,
		AgentSync: agentstate.New,
		Adapter: func(role contract.DeviceKind, executable, configDir string) (contract.AgentAdapter, error) {
			return newClaude(claude.Options{Role: role, Executable: executable, ConfigDir: configDir,
				GenerateManifest: role == contract.DeviceLaptop, BackgroundOnly: backgroundOnly})
		},
		// The agent's HOME, config dir and temp root (on the machine the agent user's, which the runner decides) and the
		// machine's data volume.
		AgentAdapter: func(o node.AdapterOptions) (contract.AgentAdapter, error) {
			return newClaude(claude.Options{Role: o.Role, Executable: o.Executable, ConfigDir: o.ConfigDir, Home: o.Home, TmpRoot: o.TmpRoot,
				ToolDataDir: o.DataDir, AgentHome: o.AgentHome, GenerateManifest: o.Role == contract.DeviceLaptop, ToolSource: toolSource(o.Role),
				BackgroundOnly: backgroundOnly})
		},
		Tokenizer: func(p contract.PathProfile, secrets ...string) (contract.Tokenizer, error) {
			all := append(append([]string{}, secrets...), agentstate.CredentialEnvSecrets(os.Environ())...)
			return agentstate.NewTokenizer(p, all...)
		},
		Hooks:       newHookHandler,
		RedactText:  agentstate.RedactText,
		ReplaceKeys: agentstate.ReplaceKeysText,
		Handovers:   handovers,
	}
}

// handovers reads the conversation of any agent for another one. This device's secrets stay out of it: the tokenizer that
// puts its paths in knows none, so their marks stay.
func handovers(profile func() contract.PathProfile) engine.Handovers {
	return engine.Handovers{Tail: readTranscript, Redact: agentstate.RedactEvents,
		Paths: func(name string, data []byte) ([]byte, error) {
			t, err := agentstate.NewTokenizer(profile())
			if err != nil {
				return nil, err
			}
			return t.DetokenizeFile(name, data)
		}}
}

// readTranscript is how the stored transcripts of an agent of kind are read; the agent need not be on this device. nil for
// one that keeps its own and that this version does not start.
func readTranscript(kind string) engine.ReadTranscript {
	if read := (map[string]engine.ReadTranscript{claude.Kind: claude.TailTranscript})[kind]; read != nil {
		return read
	}
	if p, ok := contract.AgentProfileOf(kind); ok && p.Level != contract.AgentLevelBasic {
		return nil
	}
	return basic.ReadRecord(kind)
}

// toolSources asks each version once, however many adapters this process builds.
var toolSources = &localtools.Sources{Env: os.Environ}

// toolSource says where the packages of a laptop come from. A machine makes no list of its own.
func toolSource(role contract.DeviceKind) func(ctx context.Context, name, version string) contract.ToolSource {
	if role != contract.DeviceLaptop {
		return nil
	}
	return toolSources.Of
}

func newHookHandler(d node.HookDeps) (node.HookHandler, error) {
	deps, err := hookDeps(d)
	if err != nil {
		return nil, err
	}
	h, err := claude.NewHookHandler(deps)
	if err != nil {
		return nil, err
	}
	return hookHandler{h}, nil
}

// hookDeps passes the runtime's hook deps on to A2's handler.
func hookDeps(d node.HookDeps) (none claude.HookDeps, _ error) {
	ad, ok := d.Adapter.(*claude.Adapter)
	if !ok {
		return none, contract.NewError(contract.CodeInvalidState, "hooks need their own agent's adapter")
	}
	return claude.HookDeps{Adapter: ad, Leases: d.Leases, Oracle: d.Oracle, Events: d.Events,
		Permissions: d.Permissions, Router: d.Router, Registration: d.Registration, Profile: d.Profile, DeviceName: d.DeviceName,
		Wrapped: d.Wrapped, Returning: d.Returning, Waiting: d.Waiting, Closed: d.Closed, OnAuthFailed: d.OnAuthFailed, OnReply: d.OnReply, Ahead: d.Ahead, Clock: d.Clock}, nil
}

// hookHandler passes the terminal claude's pid to A2's handler.
type hookHandler struct{ *claude.HookHandler }

func (h hookHandler) Handle(ctx context.Context, event string, input json.RawMessage, tuiPID int64) (contract.HookReply, error) {
	if tuiPID > 0 {
		ctx = claude.WithHookCaller(ctx, claude.HookCaller{PID: tuiPID})
	}
	return h.HookHandler.Handle(ctx, event, input)
}

func review() func(contract.Syncer) control.ReviewBackend {
	return func(s contract.Syncer) control.ReviewBackend {
		if rs, ok := s.(*lfsync.Syncer); ok {
			return reviewQueue{rs}
		}
		return nil
	}
}

// reviewQueue adapts A1's review queue to the control socket.
type reviewQueue struct{ s *lfsync.Syncer }

func (r reviewQueue) Reviews(context.Context) ([]control.ReviewItem, error) {
	out := []control.ReviewItem{}
	for _, sp := range r.s.Report() {
		for _, it := range sp.Reviews {
			out = append(out, waiting(it))
		}
	}
	return out, nil
}

func waiting(it lfsync.ReviewItem) control.ReviewItem {
	return control.ReviewItem{Namespace: it.Namespace, Path: it.Path, Kind: it.Kind, Writer: it.Writer, Seq: it.Seq, Deleted: it.Entry == nil,
		ContentID: it.ContentID(), Stamp: it.Stamp}
}

func (r reviewQueue) Change(ctx context.Context, namespace, path string) (control.ReviewChange, error) {
	c, err := r.s.ReviewChange(ctx, namespace, path)
	out := control.ReviewChange{ReviewItem: waiting(c.ReviewItem), Old: c.Old, New: c.New, Whole: c.Whole}
	if c.Entry != nil {
		out.Size = c.Entry.Size
	}
	return out, err
}

func (r reviewQueue) Decide(ctx context.Context, d control.ReviewDecision) error {
	if d.Accept && d.Held != nil {
		return r.accept(ctx, d)
	}
	if d.Accept {
		return r.s.AcceptReview(ctx, d.Namespace, d.Path)
	}
	return r.s.RejectReview(ctx, d.Namespace, d.Path)
}

// accept takes exactly the change that the owner signed: another one that waits there by now is not his.
func (r reviewQueue) accept(ctx context.Context, d control.ReviewDecision) error {
	for _, it := range r.s.Reviews(d.Namespace) {
		if it.Path == d.Path && it.Writer == d.Held.From && it.ContentID() == d.Held.ContentID && it.Stamp == d.Held.Stamp {
			return r.s.AcceptReviewOf(ctx, it)
		}
	}
	return contract.NewError(contract.CodeConflict, "another change of "+d.Path+" waits by now: look at it first")
}
