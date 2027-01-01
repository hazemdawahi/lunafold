// Package control is the daemon's local control socket: HTTP/1.1 over a Unix socket that only
// the daemon's own uid may use (config.md §3), and the client the CLI, hooks and wrapper use.
package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// Backend is what the socket serves; the daemon implements it.
type Backend interface {
	Status(ctx context.Context) contract.DaemonStatus
	// WatchStatus calls fn after every status change until cancel is called.
	WatchStatus(fn func()) (cancel func())
	SetMode(ctx context.Context, mode contract.Mode) (contract.ModeResponse, error)
	Sessions(ctx context.Context) ([]contract.SessionSummary, error)
	// Hook answers `lunafold hook <event>`; tuiPID is the hook's parent process (the terminal
	// claude), 0 when unknown.
	Hook(ctx context.Context, event string, input json.RawMessage, tuiPID int64) (contract.HookReply, error)
	Wrappers() WrapperRegistry
	// Flush uploads everything pending of one space or of all. With a folder it names what of its project stays behind.
	Flush(ctx context.Context, r contract.FlushRequest) (contract.FlushResponse, error)
	Applied(ctx context.Context, namespace, folder string) (contract.AppliedResponse, error)
	Results(ctx context.Context, r contract.SyncResultsRequest) (contract.SyncResultsResponse, error)
	// Pause ends by itself at until.
	Pause(ctx context.Context, spaceID *string, until time.Time) error
	Resume(ctx context.Context, spaceID *string) error
	Rescan(ctx context.Context, spaceID *string) error
	// ReadChanges reads what the hub has and checks who signed it, without the pieces (state.md §18.8, 1).
	ReadChanges(ctx context.Context, spaceID *string) error
	// Seen says that a person has seen what `lunafold status` says (trust.md §11.4).
	Seen(ctx context.Context) error
	// RejectGuard rejects a guard held for this laptop's own commit (`lunafold sync reject`).
	RejectGuard(ctx context.Context, confirmationID string) (contract.GuardConfirmation, error)
	// HeldDeletes are the deletes that wait on this computer for its owner, and AnswerDeletes takes his answer.
	HeldDeletes(ctx context.Context) ([]contract.HeldDeletes, error)
	AnswerDeletes(ctx context.Context, a contract.HeldDeletesAnswer) (contract.HeldDeletesDone, error)
	// Ports is the router's list of listening ports and forwards; OpenPort opens a port of the machine on this laptop and
	// ClosePort ends that (not_found when it is not open).
	Ports(ctx context.Context) (contract.PortsStatus, error)
	OpenPort(ctx context.Context, port int) (contract.Forward, error)
	ClosePort(ctx context.Context, port int) error
	Doctor(ctx context.Context) ([]contract.DoctorCheck, error)
	// Whose adopts a server when this computer can show that it is the owner's (power.md §13), and else says how its
	// provider names it. SayMine is the owner's yes to what he saw. Both answer once the router knows of the adoption.
	Whose(ctx context.Context, machineID string) (Whose, error)
	SayMine(ctx context.Context, machineID string, saw Whose) error
	// Back is what is back on a computer that joined (state.md §13.8).
	Back(ctx context.Context) Back
	// BringValues takes now what the owner's other computers sealed for this one (values.md §10.5).
	BringValues(ctx context.Context) (Brought, error)
	// BackLook is what waits for the owner's look or failed: an item for each project and for each tool of Homebrew
	// (environment.md §11.6). BackLookYes is his yes to one: it runs now, and is a conflict when something of it changed since.
	// BackLookNot is his no: it is not said again until something of it changes.
	BackLook(ctx context.Context) []LookItem
	BackLookYes(ctx context.Context, id string) error
	BackLookNot(ctx context.Context, id string) error
	// Projects are this computer's own list of projects, each with its place (keep-here.md §8). KeepProject is the click "Keep on
	// this computer only", and SyncAgain the way back after its question was asked.
	Projects(ctx context.Context) contract.LocalProjects
	KeepProject(ctx context.Context, r contract.LocalProjectRequest) (contract.KeepAnswer, error)
	SyncAgain(ctx context.Context, r contract.LocalProjectRequest) error
	// Shutdown starts the graceful stop (flush, release, exit 0) and returns at once.
	Shutdown()
}

// Whose is GET /v1/servers/{id}/whose: the server's name at its provider and where it is; both empty once it is adopted.
type Whose struct {
	Name  string `json:"name"`
	Place string `json:"place"`
}

// Back is GET /v1/back. Restore and Facts are nil once everything was back before this daemon started, and on a computer
// that did not join another one. Facts are for the lunafold of the same version: the names, and what cannot come.
type Back struct {
	Restore *contract.RestoreReport `json:"restore"`
	Facts   *restore.Facts          `json:"facts,omitempty"`
	Tools   string                  `json:"tools,omitempty"` // one line on the npm tools that are not here
	// Values says how many projects have their environment values here (restore.ValuesLines), for a computer whose work is
	// back, and which so has no Facts.
	Values []string `json:"values,omitempty"`
	// Notes are what the owner can do for his projects' and Homebrew's tools, and Terminal the line for his own terminal
	// (environment.md §11.6). Facts have them too; here they stand also once everything was back. Terminals are the lines of
	// all projects that have one, and Now is what installs.
	Notes     []restore.Note     `json:"notes,omitempty"`
	Told      []restore.Note     `json:"told,omitempty"` // restore.Facts.Told, as Notes
	Terminal  *restore.Terminal  `json:"terminal,omitempty"`
	Terminals []restore.Terminal `json:"terminals,omitempty"`
	Now       []restore.Work     `json:"now,omitempty"`
}

// Brought is POST /v1/values/bring: the environment files that were written.
type Brought struct {
	Files []contract.ValuesFileRef `json:"files"`
}

// LookItem is what of one project waits for the owner, or failed; or a tool of Homebrew that does not come by itself.
type LookItem struct {
	ID      string       `json:"id"`                // the digest of all that it shows, and of the bytes that would run
	Project string       `json:"project"`           // or the tool
	Why     string       `json:"why"`               // restore.Trouble.Why, or the tool's note
	Command string       `json:"command,omitempty"` // what his yes runs; "": it only tries again
	Yours   bool         `json:"yours,omitempty"`   // his yes runs nothing here: the command, if any, is for his own terminal
	Scripts []LookScript `json:"scripts,omitempty"`
	Hosts   []string     `json:"hosts,omitempty"` // where packages come from, beside the registries that everybody uses
	Files   []string     `json:"files,omitempty"` // that a server changed, at most projectNamesShownMax
	More    int          `json:"more,omitempty"`  // and how many more
}

// LookScript is one of a project's own scripts as it stands.
type LookScript struct {
	Name string `json:"name"`
	Line string `json:"line"`
}

// LookList is GET /v1/back/look.
type LookList struct {
	Items []LookItem `json:"items"`
}

// LookAnswer is POST /v1/back/look: his yes, or with Not his no.
type LookAnswer struct {
	ID  string `json:"id"`
	Not bool   `json:"not,omitempty"`
}

// WrapperRegistry is the PTY wrapper registry (engine.Wrappers).
type WrapperRegistry interface {
	Register(ctx context.Context, h contract.WrapperHello) (contract.WrapperRegistered, error)
	Report(id string, r contract.WrapperStateReport) error
	Next(ctx context.Context, id string) (engine.WrapperEvent, error)
	Unread(id string, ev engine.WrapperEvent)
	Exists(id string) bool
	Unregister(id string) error
}

var _ WrapperRegistry = (*engine.Wrappers)(nil)

// TestHooks simulate power and network events on a running daemon; served only when the
// daemon runs with LUNAFOLD_TEST_HOOKS=1 (A3 report, contract issues).
// ReviewItem is a remote change held for `lunafold review` (state.md §10.1, §10.4).
type ReviewItem struct {
	Namespace string `json:"namespace"`
	Path      string `json:"path"`
	Kind      string `json:"kind"` // protected or rules
	Writer    string `json:"writer"`
	Seq       int64  `json:"seq"`
	Deleted   bool   `json:"deleted"`
	// ContentID and Stamp name the change, for the yes to it (contract.HereText).
	ContentID string `json:"contentId,omitempty"`
	Stamp     int64  `json:"stamp,omitempty"`
	// Waits is why no yes to it counts now, in whole sentences: a command keeps the files of its project (jobs.md §13.11).
	Waits string `json:"waits,omitempty"`
}

// ReviewDecision is POST /v1/review: accept applies the held change, else this laptop's version
// is committed over it.
type ReviewDecision struct {
	Namespace string `json:"namespace"`
	Path      string `json:"path"`
	Accept    bool   `json:"accept"`
	// Yes is the owner's to an accept, purpose "here"; Held is what he signed, once the daemon has checked it.
	Yes  *contract.Signed   `json:"yes,omitempty"`
	Held *contract.HereText `json:"-"`
}

// ReviewList is GET /v1/review.
type ReviewList struct {
	Items []ReviewItem `json:"items"`
}

// ReviewChange is GET /v1/review/change: the change that waits at a path, with the text of its file here and the one that waits.
type ReviewChange struct {
	ReviewItem
	Old  []byte `json:"old,omitempty"`
	New  []byte `json:"new,omitempty"`
	Size int64  `json:"size"` // of the file that waits
	// Whole is false when one of them is too long to be read.
	Whole bool `json:"whole"`
}

// ReviewBackend serves GET/POST /v1/review (an A3 addition to config.md §3).
type ReviewBackend interface {
	Reviews(ctx context.Context) ([]ReviewItem, error)
	Change(ctx context.Context, namespace, path string) (ReviewChange, error)
	Decide(ctx context.Context, d ReviewDecision) error
}

// HereBackend serves /v1/here: what the owner may allow on this computer alone (trust.md §5.1).
type HereBackend interface {
	// AskHere makes the question, which waits from then on for `lunafold yes` and the icon, and gives the text to sign.
	AskHere(ctx context.Context, a contract.HereAsk) (text string, err error)
	HereWaits(ctx context.Context) []contract.HereText
	// NoHere ends the question. Nothing is changed.
	NoHere(ctx context.Context, a contract.HereAsk) error
}

type TestHooks interface {
	Power(kind contract.PowerEventKind) error
	Network(online bool) error
}

// TestHooksEnv enables the test-only routes.
const TestHooksEnv = contract.EnvTestHooks

// PauseTooLong is what a person reads who asks for more than syncPauseMaxMs, or for nothing.
const PauseTooLong = "A pause can last up to 24 hours."

// maxBody bounds request bodies (controlBodyMaxBytes; hook inputs carry tool inputs).
const maxBody = contract.ControlBodyMaxBytes

// Server serves the control socket.
type Server struct {
	Backend Backend
	// Test is non-nil only when test hooks are enabled.
	Test TestHooks
	// Review serves the review routes; nil answers not_supported.
	Review ReviewBackend
	// Here serves the questions for this computer alone; nil answers not_supported.
	Here HereBackend
	// Icon brings Lunafold's icon back after somebody quit it; nil answers not_supported.
	Icon   func() error
	Logger *slog.Logger
	// StatusEvery is the minimum gap between status pushes (default deviceStatusMinIntervalMs).
	StatusEvery time.Duration
	// Sleeping are the features that this version does not have (launch.md): their routes answer so.
	Sleeping contract.Sleeping
	// Ping is the SSE keep-alive comment interval (default 15 s).
	Ping time.Duration
}

// Listen creates the socket at path: parent dir private (config.PrivateDir), a stale socket file
// removed, the socket for this user alone (listenUnix). A live daemon on path is reported as
// already_exists.
func Listen(path string) (net.Listener, error) {
	if err := config.PrivateDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		c.Close()
		return nil, contract.NewError(contract.CodeAlreadyExists, "a daemon is already listening on "+path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := listenUnix(path)
	if err != nil {
		return nil, err
	}
	return &peerListener{Listener: l, uid: os.Getuid()}, nil
}

// Serve serves l until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	if s.Logger == nil {
		s.Logger = slog.New(slog.DiscardHandler)
	}
	if s.StatusEvery <= 0 {
		s.StatusEvery = time.Duration(contract.DeviceStatusMinIntervalMs) * time.Millisecond
	}
	if s.Ping <= 0 {
		s.Ping = 15 * time.Second
	}
	if pl, ok := l.(*peerListener); ok {
		pl.log = s.Logger
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx },
		ConnContext: func(c context.Context, conn net.Conn) context.Context {
			if pc, ok := conn.(*peerConn); ok {
				return context.WithValue(c, peerKey{}, pc.peer)
			}
			return c
		}}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(sctx)
			cancel()
			_ = srv.Close()
		case <-done:
		}
	}()
	err := srv.Serve(l)
	close(done)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// sleepingRoutes are those of features that this version does not have (launch.md): a program can call them without the
// command in front of them.
var sleepingRoutes = map[string]contract.Feature{
	"PUT /v1/mode":                contract.FeatureSessions,
	"GET /v1/sessions":            contract.FeatureSessions,
	"POST /v1/hooks/{event}":      contract.FeatureAgentState,
	"POST /v1/wrapper":            contract.FeatureAgentState,
	"GET /v1/wrapper/{id}/events": contract.FeatureAgentState,
	"POST /v1/wrapper/{id}/state": contract.FeatureAgentState,
	"DELETE /v1/wrapper/{id}":     contract.FeatureAgentState,
	"GET /v1/servers/{id}/whose":  contract.FeaturePower,
	"POST /v1/servers/{id}/whose": contract.FeaturePower,
	"GET /v1/ports":               contract.FeaturePorts,
	"POST /v1/ports/open":         contract.FeaturePorts,
	"POST /v1/ports/close":        contract.FeaturePorts,
	"GET /v1/back/look":           contract.FeatureReady,
	"POST /v1/back/look":          contract.FeatureReady,
}

// Handler returns the routes (config.md §3), without those that sleep.
func (s *Server) Handler() http.Handler {
	mux := s.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, route := mux.Handler(r)
		if f, sleeps := sleepingRoutes[route]; sleeps && !s.Sleeping.Awake(f) {
			writeError(w, contract.Asleep(f))
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	b := s.Backend
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, b.Status(r.Context())) })
	mux.HandleFunc("GET /v1/events", s.statusEvents)
	mux.HandleFunc("GET /v1/back", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, b.Back(r.Context())) })
	mux.HandleFunc("GET /v1/back/look", func(w http.ResponseWriter, r *http.Request) {
		items := b.BackLook(r.Context())
		if items == nil {
			items = []LookItem{}
		}
		writeJSON(w, http.StatusOK, LookList{Items: items})
	})
	mux.HandleFunc("POST /v1/back/look", func(w http.ResponseWriter, r *http.Request) {
		var req LookAnswer
		if !readJSON(w, r, &req) {
			return
		}
		if req.ID == "" {
			writeError(w, contract.NewError(contract.CodeBadRequest, "id is required"))
			return
		}
		say := b.BackLookYes
		if req.Not {
			say = b.BackLookNot
		}
		reply(w, http.StatusOK, map[string]bool{"ok": true}, say(r.Context(), req.ID))
	})
	mux.HandleFunc("PUT /v1/mode", func(w http.ResponseWriter, r *http.Request) {
		var req contract.SetModeRequest
		if !readJSON(w, r, &req) {
			return
		}
		switch req.Mode {
		case contract.ModeAuto, contract.ModeLaptop, contract.ModeCloud:
		default:
			writeError(w, contract.NewError(contract.CodeBadRequest, "mode must be auto, laptop or cloud"))
			return
		}
		res, err := b.SetMode(r.Context(), req.Mode)
		reply(w, http.StatusOK, res, err)
	})
	mux.HandleFunc("GET /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		list, err := b.Sessions(r.Context())
		if list == nil {
			list = []contract.SessionSummary{}
		}
		reply(w, http.StatusOK, contract.LocalSessionsResponse{Sessions: list}, err)
	})
	mux.HandleFunc("POST /v1/hooks/{event}", func(w http.ResponseWriter, r *http.Request) {
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		if len(strings.TrimSpace(string(body))) == 0 {
			body = []byte("{}")
		}
		if !json.Valid(body) {
			writeError(w, contract.NewError(contract.CodeBadRequest, "hook input is not JSON"))
			return
		}
		res, err := b.Hook(r.Context(), r.PathValue("event"), body, tuiPID(r.Context()))
		reply(w, http.StatusOK, res, err)
	})
	mux.HandleFunc("POST /v1/wrapper", func(w http.ResponseWriter, r *http.Request) {
		var hello contract.WrapperHello
		if !readJSON(w, r, &hello) {
			return
		}
		res, err := b.Wrappers().Register(r.Context(), hello)
		reply(w, http.StatusOK, res, err)
	})
	mux.HandleFunc("GET /v1/wrapper/{id}/events", s.wrapperEvents)
	mux.HandleFunc("POST /v1/wrapper/{id}/state", func(w http.ResponseWriter, r *http.Request) {
		var rep contract.WrapperStateReport
		if !readJSON(w, r, &rep) {
			return
		}
		noContent(w, b.Wrappers().Report(r.PathValue("id"), rep))
	})
	mux.HandleFunc("DELETE /v1/wrapper/{id}", func(w http.ResponseWriter, r *http.Request) {
		noContent(w, b.Wrappers().Unregister(r.PathValue("id")))
	})
	mux.HandleFunc("POST /v1/sync/flush", func(w http.ResponseWriter, r *http.Request) {
		var req contract.FlushRequest
		if !readJSON(w, r, &req) {
			return
		}
		if (req.Folder != nil && req.Namespace == nil) || (req.Folder == nil && (req.Data || req.For != "")) {
			reply(w, 0, nil, contract.NewError(contract.CodeBadRequest, "folder needs namespace, and data and for need folder"))
			return
		}
		res, err := b.Flush(r.Context(), req)
		if res.Heads == nil {
			res.Heads = map[string]int64{}
		}
		reply(w, http.StatusOK, res, err)
	})
	mux.HandleFunc("GET /v1/sync/applied", func(w http.ResponseWriter, r *http.Request) {
		at, err := b.Applied(r.Context(), r.URL.Query().Get("namespace"), r.URL.Query().Get("folder"))
		reply(w, http.StatusOK, at, err)
	})
	mux.HandleFunc("POST /v1/sync/results", func(w http.ResponseWriter, r *http.Request) {
		var req contract.SyncResultsRequest
		if !readJSON(w, r, &req) {
			return
		}
		if len(req.Paths) == 0 || len(req.Paths) > contract.RunResultsMax {
			reply(w, 0, nil, contract.NewError(contract.CodeBadRequest, "paths has none or too many"))
			return
		}
		res, err := b.Results(r.Context(), req)
		reply(w, http.StatusOK, res, err)
	})
	scope := func(fn func(context.Context, *string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var req contract.SpaceScopeRequest
			if !readJSON(w, r, &req) {
				return
			}
			noContent(w, fn(r.Context(), req.SpaceID))
		}
	}
	mux.HandleFunc("POST /v1/sync/pause", func(w http.ResponseWriter, r *http.Request) {
		var req contract.SyncPauseRequest
		if !readJSON(w, r, &req) {
			return
		}
		ms := int64(contract.SyncPauseMs)
		if req.ForMs != nil {
			ms = *req.ForMs
		}
		if ms < 1 || ms > contract.SyncPauseMaxMs {
			writeError(w, contract.NewError(contract.CodeInvalidRequest, PauseTooLong).WithDetails(map[string]any{"field": "forMs"}))
			return
		}
		noContent(w, b.Pause(r.Context(), req.SpaceID, time.Now().Add(time.Duration(ms)*time.Millisecond)))
	})
	mux.HandleFunc("POST /v1/sync/resume", scope(b.Resume))
	mux.HandleFunc("POST /v1/sync/rescan", scope(b.Rescan))
	mux.HandleFunc("POST /v1/sync/read", scope(b.ReadChanges))
	mux.HandleFunc("POST /v1/sync/seen", scope(func(ctx context.Context, _ *string) error { return b.Seen(ctx) }))
	mux.HandleFunc("POST /v1/sync/reject", func(w http.ResponseWriter, r *http.Request) {
		var req contract.GuardRejectRequest
		if !readJSON(w, r, &req) {
			return
		}
		if req.ConfirmationID == "" {
			writeError(w, contract.NewError(contract.CodeBadRequest, "confirmationId is required"))
			return
		}
		g, err := b.RejectGuard(r.Context(), req.ConfirmationID)
		reply(w, http.StatusOK, contract.GuardRejectResponse{Guard: g}, err)
	})
	mux.HandleFunc("GET /v1/sync/deletes", func(w http.ResponseWriter, r *http.Request) {
		all, err := b.HeldDeletes(r.Context())
		reply(w, http.StatusOK, contract.HeldDeletesResponse{Deletes: all}, err)
	})
	mux.HandleFunc("POST /v1/sync/deletes", func(w http.ResponseWriter, r *http.Request) {
		var a contract.HeldDeletesAnswer
		if !readJSON(w, r, &a) {
			return
		}
		done, err := b.AnswerDeletes(r.Context(), a)
		reply(w, http.StatusOK, done, err)
	})
	mux.HandleFunc("GET /v1/servers/{id}/whose", func(w http.ResponseWriter, r *http.Request) {
		at, err := b.Whose(r.Context(), r.PathValue("id"))
		reply(w, http.StatusOK, at, err)
	})
	mux.HandleFunc("POST /v1/servers/{id}/whose", func(w http.ResponseWriter, r *http.Request) {
		var req Whose
		if readJSON(w, r, &req) {
			noContent(w, b.SayMine(r.Context(), r.PathValue("id"), req))
		}
	})
	mux.HandleFunc("POST /v1/values/bring", func(w http.ResponseWriter, r *http.Request) {
		came, err := b.BringValues(r.Context())
		reply(w, http.StatusOK, came, err)
	})
	mux.HandleFunc("GET /v1/projects", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, b.Projects(r.Context())) })
	mux.HandleFunc("POST /v1/projects/keep", func(w http.ResponseWriter, r *http.Request) {
		var req contract.LocalProjectRequest
		if readJSON(w, r, &req) {
			a, err := b.KeepProject(r.Context(), req)
			reply(w, http.StatusOK, a, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/sync-again", func(w http.ResponseWriter, r *http.Request) {
		var req contract.LocalProjectRequest
		if readJSON(w, r, &req) {
			noContent(w, b.SyncAgain(r.Context(), req))
		}
	})
	mux.HandleFunc("GET /v1/ports", func(w http.ResponseWriter, r *http.Request) {
		st, err := b.Ports(r.Context())
		reply(w, http.StatusOK, st, err)
	})
	port := func(w http.ResponseWriter, r *http.Request) (int, bool) {
		var req contract.PortRequest
		if !readJSON(w, r, &req) {
			return 0, false
		}
		if req.Port < 1 || req.Port > 65535 {
			writeError(w, contract.NewError(contract.CodeBadRequest, "port must be a number from 1 to 65535"))
			return 0, false
		}
		return req.Port, true
	}
	mux.HandleFunc("POST /v1/ports/open", func(w http.ResponseWriter, r *http.Request) {
		if p, ok := port(w, r); ok {
			fw, err := b.OpenPort(r.Context(), p)
			reply(w, http.StatusOK, fw, err)
		}
	})
	mux.HandleFunc("POST /v1/ports/close", func(w http.ResponseWriter, r *http.Request) {
		if p, ok := port(w, r); ok {
			noContent(w, b.ClosePort(r.Context(), p))
		}
	})
	mux.HandleFunc("POST /v1/doctor", func(w http.ResponseWriter, r *http.Request) {
		checks, err := b.Doctor(r.Context())
		if checks == nil {
			checks = []contract.DoctorCheck{}
		}
		reply(w, http.StatusOK, contract.DoctorResponse{Checks: checks}, err)
	})
	mux.HandleFunc("POST /v1/icon", func(w http.ResponseWriter, r *http.Request) {
		if s.Icon == nil {
			writeError(w, contract.NewError(contract.CodeNotSupported, "this daemon has no icon"))
			return
		}
		noContent(w, s.Icon())
	})
	mux.HandleFunc("POST /v1/shutdown", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		b.Shutdown()
	})
	mux.HandleFunc("GET /v1/review", func(w http.ResponseWriter, r *http.Request) {
		if s.Review == nil {
			writeError(w, contract.NewError(contract.CodeNotSupported, "review is not available"))
			return
		}
		items, err := s.Review.Reviews(r.Context())
		if items == nil {
			items = []ReviewItem{}
		}
		reply(w, http.StatusOK, ReviewList{Items: items}, err)
	})
	mux.HandleFunc("GET /v1/review/change", func(w http.ResponseWriter, r *http.Request) {
		if s.Review == nil {
			writeError(w, contract.NewError(contract.CodeNotSupported, "review is not available"))
			return
		}
		c, err := s.Review.Change(r.Context(), r.URL.Query().Get("namespace"), r.URL.Query().Get("path"))
		reply(w, http.StatusOK, c, err)
	})
	mux.HandleFunc("POST /v1/review", func(w http.ResponseWriter, r *http.Request) {
		if s.Review == nil {
			writeError(w, contract.NewError(contract.CodeNotSupported, "review is not available"))
			return
		}
		var d ReviewDecision
		if !readJSON(w, r, &d) {
			return
		}
		if d.Namespace == "" || d.Path == "" {
			writeError(w, contract.NewError(contract.CodeBadRequest, "namespace and path are required"))
			return
		}
		noContent(w, s.Review.Decide(r.Context(), d))
	})
	s.hereRoutes(mux)
	if s.Test != nil {
		mux.HandleFunc("POST /v1/test/power", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Event contract.PowerEventKind `json:"event"`
			}
			if !readJSON(w, r, &req) {
				return
			}
			noContent(w, s.Test.Power(req.Event))
		})
		mux.HandleFunc("POST /v1/test/network", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Online bool `json:"online"`
			}
			if !readJSON(w, r, &req) {
				return
			}
			noContent(w, s.Test.Network(req.Online))
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, contract.NewError(contract.CodeNotFound, "no route "+r.Method+" "+r.URL.Path))
	})
	return mux
}

// statusEvents is GET /v1/events: the status now, then on change at most every StatusEvery.
func (s *Server) statusEvents(w http.ResponseWriter, r *http.Request) {
	sse, ok := startSSE(w)
	if !ok {
		return
	}
	changed := make(chan struct{}, 1)
	cancel := s.Backend.WatchStatus(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer cancel()
	ping := time.NewTicker(s.Ping)
	defer ping.Stop()
	var last time.Time
	send := func() bool {
		last = time.Now()
		return sse.event("status", s.Backend.Status(r.Context())) == nil
	}
	if !send() {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if sse.comment("ping") != nil {
				return
			}
		case <-changed:
			if wait := s.StatusEvery - time.Since(last); wait > 0 {
				t := time.NewTimer(wait)
				select {
				case <-r.Context().Done():
					t.Stop()
					return
				case <-t.C:
				}
			}
			if !send() {
				return
			}
		}
	}
}

// wrapperEvents is GET /v1/wrapper/{id}/events.
func (s *Server) wrapperEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ws := s.Backend.Wrappers()
	if !ws.Exists(id) {
		writeError(w, contract.NewError(contract.CodeNotFound, "unknown wrapper "+id))
		return
	}
	sse, ok := startSSE(w)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	evs := make(chan engine.WrapperEvent)
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			ev, err := ws.Next(ctx, id)
			if err != nil {
				return
			}
			select {
			case evs <- ev:
			case <-ctx.Done():
				ws.Unread(id, ev)
				return
			}
		}
	}()
	ping := time.NewTicker(s.Ping)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-gone:
			return // wrapper unregistered: EOF
		case <-ping.C:
			if sse.comment("ping") != nil {
				return
			}
		case ev := <-evs:
			if sse.event(string(ev.Name), ev.Data) != nil {
				ws.Unread(id, ev) // the wrapper reconnects and gets it again
				return
			}
		}
	}
}

// ---- helpers ----

type sseWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func startSSE(w http.ResponseWriter) (*sseWriter, bool) {
	f, ok := w.(http.Flusher)
	if !ok {
		writeError(w, contract.NewError(contract.CodeInternal, "streaming unsupported"))
		return nil, false
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	return &sseWriter{w: w, f: f}, true
}

func (s *sseWriter) event(name string, data any) error {
	raw, err := contract.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, raw); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

func (s *sseWriter) comment(text string) error {
	if _, err := fmt.Fprintf(s.w, ": %s\n\n", text); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, contract.NewError(contract.CodeTooLarge, "request body too large").
				WithDetails(map[string]any{"limitName": "controlBodyMaxBytes"}))
		} else {
			writeError(w, contract.NewError(contract.CodeBadRequest, "reading body: "+err.Error()))
		}
		return nil, false
	}
	return body, true
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	body, ok := readBody(w, r)
	if !ok {
		return false
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		body = []byte("{}")
	}
	if err := json.Unmarshal(body, v); err != nil {
		writeError(w, contract.NewError(contract.CodeBadRequest, "invalid JSON: "+err.Error()))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, err := contract.Marshal(v)
	if err != nil {
		writeError(w, contract.NewError(contract.CodeInternal, err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func reply(w http.ResponseWriter, status int, v any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, status, v)
}

func noContent(w http.ResponseWriter, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeError writes the router error body (files-api.md §3.1).
func writeError(w http.ResponseWriter, err error) {
	ce := asError(err)
	status := ce.Status
	if status == 0 {
		status = contract.ErrorCodes[ce.Code].Status
	}
	if status == 0 {
		status = http.StatusBadRequest
		if ce.Code == contract.CodeInternal {
			status = http.StatusInternalServerError
		}
	}
	raw, _ := contract.Marshal(contract.ErrorResponse{Error: ce.Body()})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func asError(err error) *contract.Error {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return contract.NewError(contract.CodeUnavailable, err.Error())
	}
	return contract.NewError(contract.CodeInternal, err.Error())
}
