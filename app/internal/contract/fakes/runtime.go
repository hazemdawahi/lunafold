package fakes

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ---------------------------------------------------------------------------------------------
// SecretStore
// ---------------------------------------------------------------------------------------------

// Secrets is an in-memory contract.SecretStore.
type Secrets struct {
	mu     sync.Mutex
	values map[contract.KeychainAccount]string
}

var _ contract.SecretStore = (*Secrets)(nil)

// NewSecrets returns an empty store.
func NewSecrets() *Secrets { return &Secrets{values: map[contract.KeychainAccount]string{}} }

// Get returns contract.ErrSecretNotFound for a missing item.
func (s *Secrets) Get(_ context.Context, account contract.KeychainAccount) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[account]
	if !ok {
		return "", contract.ErrSecretNotFound
	}
	return v, nil
}

// Set stores a value.
func (s *Secrets) Set(_ context.Context, account contract.KeychainAccount, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[account] = value
	return nil
}

// Delete removes a value (no-op when missing).
func (s *Secrets) Delete(_ context.Context, account contract.KeychainAccount) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, account)
	return nil
}

// ---------------------------------------------------------------------------------------------
// LeaseOracle
// ---------------------------------------------------------------------------------------------

// Leases is a contract.LeaseOracle driven by the test: Grant, Release, Lose, Fence, Resume.
type Leases struct {
	mu       sync.Mutex
	now      func() time.Time
	held     map[string]int64
	fenced   map[string]int64
	last     map[string]int64
	watchers map[int]func(contract.LeaseChange)
	next     int
	// registrar marks sessions registered by this device (Registrar).
	registrar map[string]bool
}

var _ contract.LeaseOracle = (*Leases)(nil)

// NewLeases returns an oracle holding nothing; now may be nil (time.Now).
func NewLeases(now func() time.Time) *Leases {
	if now == nil {
		now = time.Now
	}
	return &Leases{now: now, held: map[string]int64{}, fenced: map[string]int64{}, last: map[string]int64{},
		watchers: map[int]func(contract.LeaseChange){}}
}

func (l *Leases) change(sessionID string, epoch int64, kind contract.LeaseChangeKind) {
	ev := contract.LeaseChange{SessionID: sessionID, Epoch: epoch, Kind: kind, At: l.now()}
	var fns []func(contract.LeaseChange)
	for i := 0; i < l.next; i++ {
		if fn, ok := l.watchers[i]; ok {
			fns = append(fns, fn)
		}
	}
	l.mu.Unlock()
	for _, fn := range fns {
		fn(ev)
	}
	l.mu.Lock()
}

// Grant makes this device the holder at epoch.
func (l *Leases) Grant(sessionID string, epoch int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held[sessionID] = epoch
	delete(l.fenced, sessionID)
	delete(l.last, sessionID)
	l.change(sessionID, epoch, contract.LeaseChangeGranted)
}

func (l *Leases) drop(sessionID string, kind contract.LeaseChangeKind) {
	l.mu.Lock()
	defer l.mu.Unlock()
	epoch, ok := l.held[sessionID]
	if !ok {
		epoch, ok = l.fenced[sessionID]
	}
	if !ok {
		return
	}
	delete(l.held, sessionID)
	delete(l.fenced, sessionID)
	l.last[sessionID] = epoch
	l.change(sessionID, epoch, kind)
}

// Release ends the lease normally (LastHolder stays ok).
func (l *Leases) Release(sessionID string) { l.drop(sessionID, contract.LeaseChangeReleased) }

// Lose ends the lease by lease.lost (LastHolder stays ok).
func (l *Leases) Lose(sessionID string) { l.drop(sessionID, contract.LeaseChangeLost) }

// Fence suspends the lease (self-fence or wake): Held is false until Resume.
func (l *Leases) Fence(sessionID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if epoch, ok := l.held[sessionID]; ok {
		delete(l.held, sessionID)
		l.fenced[sessionID] = epoch
		l.change(sessionID, epoch, contract.LeaseChangeFenced)
	}
}

// Resume confirms a fenced lease again.
func (l *Leases) Resume(sessionID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if epoch, ok := l.fenced[sessionID]; ok {
		delete(l.fenced, sessionID)
		l.held[sessionID] = epoch
		l.change(sessionID, epoch, contract.LeaseChangeResumed)
	}
}

// Held reports the epoch while the lease is held and not fenced.
func (l *Leases) Held(sessionID string) (int64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.held[sessionID]
	return e, ok
}

// SetRegistrar marks sessionID as registered by this device and never leased (rule c).
func (l *Leases) SetRegistrar(sessionID string, on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.registrar == nil {
		l.registrar = map[string]bool{}
	}
	l.registrar[sessionID] = on
}

// Registrar is true after SetRegistrar(sessionID, true) until the session is first granted.
func (l *Leases) Registrar(sessionID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, held := l.held[sessionID]
	_, last := l.last[sessionID]
	return l.registrar[sessionID] && !held && !last
}

// LastHolder reports the epoch this device last held after a release or loss.
func (l *Leases) LastHolder(sessionID string) (int64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.last[sessionID]
	return e, ok
}

// Watch registers fn until cancel.
func (l *Leases) Watch(fn func(contract.LeaseChange)) func() {
	l.mu.Lock()
	defer l.mu.Unlock()
	id := l.next
	l.next++
	l.watchers[id] = fn
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.watchers, id)
	}
}

// ---------------------------------------------------------------------------------------------
// EventSink
// ---------------------------------------------------------------------------------------------

// Events is a contract.EventSink that assigns seqs like the router: a repeated eventKey with the
// same contentHash returns the stored seq, a changed one gets a new seq. SetEpoch enables fencing.
type Events struct {
	mu        sync.Mutex
	DeviceID  string
	epochs    map[string]int64
	events    map[string][]contract.CanonicalEvent
	keys      map[string]map[string]contract.EventKeyInfo
	ephemeral map[string][]contract.EphemeralEvent
	states    []contract.SessionStateMsg
}

var _ contract.EventSink = (*Events)(nil)

// NewEvents returns an empty sink for deviceID.
func NewEvents(deviceID string) *Events {
	return &Events{DeviceID: deviceID, epochs: map[string]int64{}, events: map[string][]contract.CanonicalEvent{},
		keys: map[string]map[string]contract.EventKeyInfo{}, ephemeral: map[string][]contract.EphemeralEvent{}}
}

// SetEpoch makes writes for sessionID with another epoch fail with stale_epoch.
func (e *Events) SetEpoch(sessionID string, epoch int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.epochs[sessionID] = epoch
}

func (e *Events) checkEpoch(sessionID string, epoch int64) error {
	if want, ok := e.epochs[sessionID]; ok && want != epoch {
		return contract.Errorf(contract.CodeStaleEpoch, "epoch %d, session epoch %d", epoch, want)
	}
	return nil
}

// Canonical stores events and returns their seqs.
func (e *Events) Canonical(ctx context.Context, sessionID string, epoch int64, events []contract.CanonicalEventInput) ([]int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkEpoch(sessionID, epoch); err != nil {
		return nil, err
	}
	if len(events) > contract.EventsPageMax {
		return nil, contract.Errorf(contract.CodeTooLarge, "%d events, at most %d", len(events), contract.EventsPageMax)
	}
	keys := e.keys[sessionID]
	if keys == nil {
		keys = map[string]contract.EventKeyInfo{}
		e.keys[sessionID] = keys
	}
	seqs := make([]int64, 0, len(events))
	for _, in := range events {
		if k, ok := keys[in.EventKey]; ok && k.ContentHash == in.ContentHash && !k.Retracted {
			seqs = append(seqs, k.Seq)
			continue
		}
		seq := int64(len(e.events[sessionID]) + 1)
		e.events[sessionID] = append(e.events[sessionID], contract.CanonicalEvent{CanonicalEventInput: in, Seq: seq, DeviceID: e.DeviceID, Epoch: epoch})
		keys[in.EventKey] = contract.EventKeyInfo{EventKey: in.EventKey, Seq: seq, ContentHash: in.ContentHash}
		if in.Type == contract.EventRetract {
			var d contract.RetractData
			if json.Unmarshal(in.Data, &d) == nil {
				for _, key := range d.EventKeys {
					if k, ok := keys[key]; ok {
						k.Retracted = true
						keys[key] = k
					}
				}
			}
		}
		seqs = append(seqs, seq)
	}
	return seqs, nil
}

// Ephemeral records live updates.
func (e *Events) Ephemeral(sessionID string, epoch int64, events []contract.EphemeralEvent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.checkEpoch(sessionID, epoch) == nil {
		e.ephemeral[sessionID] = append(e.ephemeral[sessionID], events...)
	}
}

// State records a session.state.
func (e *Events) State(ctx context.Context, msg contract.SessionStateMsg) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkEpoch(msg.SessionID, msg.Epoch); err != nil {
		return err
	}
	e.states = append(e.states, msg)
	return nil
}

// KnownKeys returns a copy of the stored keys.
func (e *Events) KnownKeys(_ context.Context, sessionID string) (map[string]contract.EventKeyInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]contract.EventKeyInfo{}
	for k, v := range e.keys[sessionID] {
		out[k] = v
	}
	return out, nil
}

// Stored returns the stored events of a session in seq order.
func (e *Events) Stored(sessionID string) []contract.CanonicalEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]contract.CanonicalEvent(nil), e.events[sessionID]...)
}

// EphemeralEvents returns the recorded ephemeral events of a session.
func (e *Events) EphemeralEvents(sessionID string) []contract.EphemeralEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]contract.EphemeralEvent(nil), e.ephemeral[sessionID]...)
}

// States returns the recorded session.state messages.
func (e *Events) States() []contract.SessionStateMsg {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]contract.SessionStateMsg(nil), e.states...)
}

// ---------------------------------------------------------------------------------------------
// Tokenizer
// ---------------------------------------------------------------------------------------------

// Tokenizer replaces the profile's paths with path tokens by plain string replacement (longest
// path first, existing "@@LF_" escaped). It ignores path boundaries and file formats, unlike the
// real state.md §15 tokenizer.
type Tokenizer struct {
	profile    contract.PathProfile
	tokenize   *strings.Replacer
	detokenize *strings.Replacer
}

var _ contract.Tokenizer = (*Tokenizer)(nil)

// NewTokenizer builds a tokenizer for profile.
func NewTokenizer(profile contract.PathProfile) *Tokenizer {
	type pair struct{ path, token string }
	var pairs []pair
	for id, p := range profile.Spaces {
		pairs = append(pairs, pair{p, contract.PathTokenSpace(id)})
	}
	pairs = append(pairs, pair{profile.ClaudeConfigDir, contract.PathTokenClaudeConfig},
		pair{profile.TmpRoot, contract.PathTokenTmp}, pair{profile.Home, contract.PathTokenHome})
	for i := range pairs {
		for j := i + 1; j < len(pairs); j++ {
			if len(pairs[j].path) > len(pairs[i].path) || (len(pairs[j].path) == len(pairs[i].path) && pairs[j].path < pairs[i].path) {
				pairs[i], pairs[j] = pairs[j], pairs[i]
			}
		}
	}
	tok := []string{"@@LF_", contract.PathTokenEscape}
	detok := []string{contract.PathTokenEscape, "@@LF_"}
	for _, p := range pairs {
		if p.path == "" {
			continue
		}
		tok = append(tok, p.path, p.token)
		detok = append(detok, p.token, p.path)
	}
	return &Tokenizer{profile: profile, tokenize: strings.NewReplacer(tok...), detokenize: strings.NewReplacer(detok...)}
}

// Profile returns the profile.
func (t *Tokenizer) Profile() contract.PathProfile { return t.profile }

// TokenizeFile tokenizes the whole content.
func (t *Tokenizer) TokenizeFile(_ string, data []byte) ([]byte, error) {
	return []byte(t.tokenize.Replace(string(data))), nil
}

// DetokenizeFile reverses TokenizeFile.
func (t *Tokenizer) DetokenizeFile(_ string, data []byte) ([]byte, error) {
	return []byte(t.detokenize.Replace(string(data))), nil
}

// TokenizeString tokenizes s.
func (t *Tokenizer) TokenizeString(s string) string { return t.tokenize.Replace(s) }

// DetokenizeString reverses TokenizeString.
func (t *Tokenizer) DetokenizeString(s string) string { return t.detokenize.Replace(s) }

// ---------------------------------------------------------------------------------------------
// RouterClient
// ---------------------------------------------------------------------------------------------

// Router is a contract.RouterClient that records outgoing messages and answers Call from Results
// and Errors (keyed by message type); Deliver plays a router→device message to the handlers.
type Router struct {
	mu       sync.Mutex
	Now      func() int64
	Results  map[string]any
	Errors   map[string]*contract.Error
	sent     []contract.Message
	handlers map[string]contract.MessageHandler
	welcome  *contract.DeviceWelcomeMsg
	state    contract.ConnState
	watchers map[int]func(contract.ConnState)
	next     int
	ids      int
}

var _ contract.RouterClient = (*Router)(nil)

// NewRouter returns a connected fake router client.
func NewRouter() *Router {
	return &Router{Now: func() int64 { return time.Now().UnixMilli() }, Results: map[string]any{},
		Errors: map[string]*contract.Error{}, handlers: map[string]contract.MessageHandler{},
		state: contract.ConnReady, watchers: map[int]func(contract.ConnState){}}
}

func (r *Router) record(msg contract.Message) error {
	if r.state != contract.ConnReady {
		return contract.NewError(contract.CodeUnavailable, "not connected")
	}
	r.ids++
	contract.Stamp(msg, "m"+strconv.Itoa(r.ids), r.Now())
	r.sent = append(r.sent, msg)
	return nil
}

// Call records msg and answers from Errors or Results.
func (r *Router) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.record(msg); err != nil {
		return nil, err
	}
	if e := r.Errors[msg.MsgType()]; e != nil {
		return nil, e
	}
	res, ok := r.Results[msg.MsgType()]
	if !ok {
		return nil, nil
	}
	return contract.Marshal(res)
}

// Send records msg.
func (r *Router) Send(msg contract.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.record(msg)
}

// Handle registers a handler.
func (r *Router) Handle(msgType string, h contract.MessageHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[msgType] = h
}

// Deliver runs the handler of msg; messages without a handler are acked without result.
func (r *Router) Deliver(ctx context.Context, msg contract.Message) (any, error) {
	r.mu.Lock()
	h := r.handlers[msg.MsgType()]
	r.mu.Unlock()
	if h == nil {
		return nil, nil
	}
	return h(ctx, msg)
}

// Sent returns the recorded outgoing messages.
func (r *Router) Sent() []contract.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]contract.Message(nil), r.sent...)
}

// SetWelcome sets the welcome of the current connection.
func (r *Router) SetWelcome(w contract.DeviceWelcomeMsg) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.welcome = &w
}

// Welcome returns the welcome set by SetWelcome.
func (r *Router) Welcome() (contract.DeviceWelcomeMsg, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.welcome == nil {
		return contract.DeviceWelcomeMsg{}, false
	}
	return *r.welcome, true
}

// State returns the connection state.
func (r *Router) State() contract.ConnState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// SetState changes the state and notifies watchers.
func (r *Router) SetState(s contract.ConnState) {
	r.mu.Lock()
	r.state = s
	var fns []func(contract.ConnState)
	for i := 0; i < r.next; i++ {
		if fn, ok := r.watchers[i]; ok {
			fns = append(fns, fn)
		}
	}
	r.mu.Unlock()
	for _, fn := range fns {
		fn(s)
	}
}

// OnState registers fn until cancel.
func (r *Router) OnState(fn func(contract.ConnState)) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.next
	r.next++
	r.watchers[id] = fn
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.watchers, id)
	}
}

// ---------------------------------------------------------------------------------------------
// PortTunnel
// ---------------------------------------------------------------------------------------------

// PortTunnel is a contract.PortTunnel without a tunnel: program plays the machine's program on every
// connection, and Connects counts those that asked for the machine.
type PortTunnel struct {
	program  func(machineID string, port int, conn net.Conn) error
	connects atomic.Int64
}

var _ contract.PortTunnel = (*PortTunnel)(nil)

// NewPortTunnel returns a tunnel to program; an error it returns resets the connection.
func NewPortTunnel(program func(machineID string, port int, conn net.Conn) error) *PortTunnel {
	return &PortTunnel{program: program}
}

// Connect runs the program on conn and closes it.
func (p *PortTunnel) Connect(ctx context.Context, machineID string, port int, conn contract.PortConn) error {
	p.connects.Add(1)
	reset := func() {
		_ = conn.SetLinger(0)
		_ = conn.Close()
	}
	defer context.AfterFunc(ctx, reset)()
	if err := p.program(machineID, port, conn); err != nil {
		reset()
		return err
	}
	return conn.Close()
}

// Connects returns how many times Connect was called.
func (p *PortTunnel) Connects() int { return int(p.connects.Load()) }

// ---------------------------------------------------------------------------------------------
// PowerEvents
// ---------------------------------------------------------------------------------------------

// Power is a contract.PowerEvents the test drives with Emit.
type Power struct {
	mu   sync.Mutex
	subs map[int]func(contract.PowerEvent)
	next int
}

var _ contract.PowerEvents = (*Power)(nil)

// NewPower returns a Power without subscribers.
func NewPower() *Power { return &Power{subs: map[int]func(contract.PowerEvent){}} }

// Subscribe registers fn until cancel.
func (p *Power) Subscribe(fn func(contract.PowerEvent)) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := p.next
	p.next++
	p.subs[id] = fn
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.subs, id)
	}
}

// Emit delivers an event to every subscriber and returns how many called Allow (for will_sleep
// and will_shutdown; subscribers that allow later are counted by the returned func).
func (p *Power) Emit(kind contract.PowerEventKind, at time.Time) (allowed func() int) {
	p.mu.Lock()
	var fns []func(contract.PowerEvent)
	for i := 0; i < p.next; i++ {
		if fn, ok := p.subs[i]; ok {
			fns = append(fns, fn)
		}
	}
	p.mu.Unlock()
	var mu sync.Mutex
	count := 0
	for _, fn := range fns {
		ev := contract.PowerEvent{Kind: kind, At: at}
		if kind != contract.PowerDidWake {
			var once sync.Once
			ev.Allow = func() {
				once.Do(func() {
					mu.Lock()
					count++
					mu.Unlock()
				})
			}
		}
		fn(ev)
	}
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return count
	}
}

// ---------------------------------------------------------------------------------------------
// AgentProcess
// ---------------------------------------------------------------------------------------------

// Process is a contract.AgentProcess backed by pipes: the test plays the agent through AgentIn
// (what the client wrote to stdin) and AgentOut (what the client reads from stdout).
type Process struct {
	mu      sync.Mutex
	pid     int
	stdinR  *io.PipeReader
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	done    chan struct{}
	exitErr error
	exited  bool
	signals []os.Signal
}

var _ contract.AgentProcess = (*Process)(nil)

// NewProcess returns a running fake process.
func NewProcess(pid int) *Process {
	p := &Process{pid: pid, done: make(chan struct{})}
	p.stdinR, p.stdinW = io.Pipe()
	p.stdoutR, p.stdoutW = io.Pipe()
	return p
}

func (p *Process) Stdin() io.WriteCloser { return p.stdinW }
func (p *Process) Stdout() io.ReadCloser { return p.stdoutR }
func (p *Process) Pid() int              { return p.pid }

// AgentIn is the agent's stdin (read what the client sent).
func (p *Process) AgentIn() io.Reader { return p.stdinR }

// AgentOut is the agent's stdout (write what the client reads).
func (p *Process) AgentOut() io.Writer { return p.stdoutW }

// Exit ends the process with err (nil = exit 0) and closes its pipes.
func (p *Process) Exit(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exited {
		return
	}
	p.exited, p.exitErr = true, err
	p.stdoutW.Close()
	p.stdinR.Close()
	close(p.done)
}

// Wait waits for Exit.
func (p *Process) Wait() error {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitErr
}

// Exited reports whether the process has ended.
func (p *Process) Exited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exited
}

// Signal records sig; os.Kill ends the process.
func (p *Process) Signal(sig os.Signal) error {
	p.mu.Lock()
	p.signals = append(p.signals, sig)
	p.mu.Unlock()
	if sig == os.Kill {
		p.Exit(contract.NewError(contract.CodeAgentCrashed, "killed"))
	}
	return nil
}

// Kill sends os.Kill.
func (p *Process) Kill() error { return p.Signal(os.Kill) }

// Signals returns the received signals.
func (p *Process) Signals() []os.Signal {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]os.Signal(nil), p.signals...)
}
