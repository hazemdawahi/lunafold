package agentstate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A two-device world for AgentStateSync tests: one shared fake router storage and event store, and
// per device a Claude adapter, tokenizer, lease oracle and syncer in temporary directories. The
// transcripts are synthetic, built from the documented structure (claude-state.md §3).

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

const (
	sid       = "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"
	spaceID   = "spc_app"
	laptopID  = "dev_laptop"
	machineID = "dev_machine"
	ownSecret = "fake-own-secret-0123456789abcdef"
)

var ns = contract.AgentNamespace("claude")

type world struct {
	clock   *fakes.Clock
	storage *fakes.Storage
	events  *fakes.Events
}

func newWorld() *world {
	clock := fakes.NewClock(t0)
	return &world{clock: clock, storage: fakes.NewStorage(laptopID, "MacBook", clock.Now), events: fakes.NewEvents("router")}
}

type device struct {
	w                       *world
	id, name                string
	home, cfg, space, state string
	a                       *claude.Adapter
	tok                     *agentstate.Tokenizer
	leases                  *fakes.Leases
	blobs                   *blobLog
	deps                    contract.AgentDeps
	s                       *agentstate.Sync
}

// restart replaces the device's syncer with a new one on the same home and state directory, as
// after a restart of the runner or the daemon.
func (d *device) restart(t *testing.T) {
	t.Helper()
	s, err := agentstate.NewSync(d.deps)
	if err != nil {
		t.Fatal(err)
	}
	d.s = s
	d.s.NoSpread()
}

// batchLog is a device's storage client with the router's batch-get (fakes.BatchStorage). It
// records the single blob reads, and its hooks can hold or fail a request. The plain blobLog has no
// BatchGet, so the devices of the other tests keep one GetBlob per file.
type batchLog struct {
	*fakes.BatchStorage
	mu     sync.Mutex
	single []string
	gets   int
	puts   int
	// onBatch runs before every BatchGet with its ordinal (from 1); an error fails the call.
	onBatch func(ctx context.Context, n int) error
	// onPut runs before every PutBlobs with its ordinal (from 1).
	onPut func(ctx context.Context, n int) error
}

func (b *batchLog) BatchGet(ctx context.Context, hashes []string, fn func(sha string, data []byte) error) ([]string, error) {
	b.mu.Lock()
	b.gets++
	n, hook := b.gets, b.onBatch
	b.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, n); err != nil {
			return nil, err
		}
	}
	return b.BatchStorage.BatchGet(ctx, hashes, fn)
}

func (b *batchLog) GetBlob(ctx context.Context, sha256 string, r *contract.ByteRange) (io.ReadCloser, error) {
	b.mu.Lock()
	b.single = append(b.single, sha256)
	b.mu.Unlock()
	return b.BatchStorage.GetBlob(ctx, sha256, r)
}

func (b *batchLog) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	b.mu.Lock()
	b.puts++
	n, hook := b.puts, b.onPut
	b.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, n); err != nil {
			return err
		}
	}
	return b.BatchStorage.PutBlobs(ctx, blobs)
}

// reads returns the batch-get requests and the single blob reads made so far.
func (b *batchLog) reads() (batches [][]string, single []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.BatchRequests(), append([]string(nil), b.single...)
}

// batchDevice is device with a storage client that has the batch read.
func (w *world) batchDevice(t *testing.T, role contract.DeviceKind, id, name, spaceRel string, edit ...func(*contract.AgentDeps)) (*device, *batchLog) {
	t.Helper()
	b := &batchLog{BatchStorage: fakes.NewBatchStorage(w.storage.As(id, name))}
	d := w.device(t, role, id, name, spaceRel, append([]func(*contract.AgentDeps){func(deps *contract.AgentDeps) { deps.Storage = b }}, edit...)...)
	return d, b
}

// blobLog is the device's storage client, recording the blobs it reads.
type blobLog struct {
	contract.Storage
	mu   sync.Mutex
	read []string
}

func (b *blobLog) GetBlob(ctx context.Context, sha256 string, r *contract.ByteRange) (io.ReadCloser, error) {
	b.mu.Lock()
	b.read = append(b.read, sha256)
	b.mu.Unlock()
	return b.Storage.GetBlob(ctx, sha256, r)
}

// take returns the blobs read since the last take.
func (b *blobLog) take() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.read
	b.read = nil
	return r
}

// device builds a device whose space spc_app lives at <home>/<spaceRel> (a git repository root).
func (w *world) device(t *testing.T, role contract.DeviceKind, id, name, spaceRel string, edit ...func(*contract.AgentDeps)) *device {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &device{w: w, id: id, name: name, home: home, cfg: filepath.Join(home, ".claude"),
		space: filepath.Join(home, spaceRel), state: filepath.Join(home, ".lunafold", "state")}
	for _, dir := range []string{d.cfg, filepath.Join(d.space, ".git")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tmp := filepath.Join(home, "tmp", "claude-501")
	d.a, err = claude.New(claude.Options{Role: role, Home: home, ConfigDir: d.cfg, TmpRoot: tmp,
		Executable: "/opt/test/claude", LunafoldDir: filepath.Join(home, ".lunafold"),
		AdapterPrefix: filepath.Join(home, "acp"), Environ: func() []string { return nil }, Clock: w.clock})
	if err != nil {
		t.Fatal(err)
	}
	d.tok, err = agentstate.NewTokenizer(contract.PathProfile{Home: home, Spaces: map[string]string{spaceID: d.space},
		TmpRoot: tmp, ClaudeConfigDir: d.cfg, UID: 501}, ownSecret)
	if err != nil {
		t.Fatal(err)
	}
	d.leases = fakes.NewLeases(w.clock.Now)
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: id, DeviceName: name, Kind: role})
	d.blobs = &blobLog{Storage: w.storage.As(id, name)}
	deps := contract.AgentDeps{Storage: d.blobs, Router: router, Clock: w.clock,
		Leases: d.leases, Events: w.events, Tokenizer: d.tok, Adapter: d.a, Role: role, StateDir: d.state}
	for _, e := range edit {
		e(&deps)
	}
	d.deps = deps
	d.s, err = agentstate.NewSync(deps)
	if err != nil {
		t.Fatal(err)
	}
	d.s.NoSpread()
	return d
}

// run is one background pass after the router's sync.head hint.
func (d *device) run(t *testing.T) {
	t.Helper()
	d.s.OnHead(ns, d.w.storage.Head(ns))
	if err := d.s.RunOnce(context.Background()); err != nil {
		t.Fatalf("%s RunOnce: %v", d.name, err)
	}
}

// transcriptPath is where Claude keeps sid's transcript for this device's space root.
func (d *device) transcriptPath() string {
	return filepath.Join(d.cfg, "projects", d.a.ProjectDirName(d.space), sid+".jsonl")
}

func (d *device) writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	p := d.transcriptPath()
	writeFile(t, p, strings.Join(lines, ""))
	return p
}

func (d *device) appendTranscript(t *testing.T, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(d.transcriptPath(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "")); err != nil {
		t.Fatal(err)
	}
}

func (d *device) readTranscript(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(d.transcriptPath())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// logical is the device text in its stored (tokenized) form.
func (d *device) logical(t *testing.T, device string) string {
	t.Helper()
	out, err := d.tok.TokenizeFile("sessions/"+sid+"/transcript.jsonl", []byte(device))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// inJSON is path as it stands inside a JSON text: on Windows each backslash is there twice.
func inJSON(path string) string {
	b, _ := json.Marshal(path)
	return string(b[1 : len(b)-1])
}

// onDevice is lines, which were written on from, as the agent on to has them.
func onDevice(lines string, from, to *device) string {
	return strings.ReplaceAll(lines, inJSON(from.space), inJSON(to.space))
}

// private: nobody but the owner reads the file. The mode says nothing of that on Windows.
func private(info fs.FileInfo) bool { return runtime.GOOS == "windows" || info.Mode().Perm() == 0o600 }

// mayLink: this user may make symlinks, which not every one on a PC may.
func mayLink(t *testing.T) bool {
	return os.Symlink("x", filepath.Join(t.TempDir(), "link")) == nil
}

// serverRunsHere skips a test of what only a server does with links and modes: no server runs Windows.
func serverRunsHere(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a server runs Linux")
	}
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// stored returns the content of a stored entry (ok false when the path is not stored).
func (w *world) stored(t *testing.T, p string) (string, bool) {
	t.Helper()
	e, ok := w.storage.Entry(ns, p)
	if !ok {
		return "", false
	}
	var buf bytes.Buffer
	for _, c := range e.Chunks {
		b, ok := w.storage.Blob(c.SHA256)
		if !ok {
			t.Fatalf("%s: chunk %s missing", p, c.SHA256)
		}
		buf.Write(b)
	}
	return buf.String(), true
}

// storedUnder lists stored file paths with prefix.
func (w *world) storedUnder(t *testing.T, prefix string) []string {
	t.Helper()
	page, err := w.storage.Index(context.Background(), ns, contract.IndexOptions{Limit: contract.PageMax})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range page.Entries {
		if strings.HasPrefix(e.Path, prefix) && e.Kind == contract.EntryFile {
			out = append(out, e.Path)
		}
	}
	return out
}

// commitAs commits content to sessions/<sid>/transcript.jsonl as another device under epoch.
func (w *world) commitAs(t *testing.T, deviceID, name string, epoch int64, logical string) {
	t.Helper()
	st := w.storage.As(deviceID, name)
	sum := w.storage.AddBlob([]byte(logical))
	lp := "sessions/" + sid + "/transcript.jsonl"
	base := contract.BaseAbsent()
	if e, ok := w.storage.Entry(ns, lp); ok {
		base = contract.BaseVersion(e.Version)
	}
	auto := true
	_, err := st.Commit(context.Background(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(w.clock.Now()),
		Epochs: map[string]int64{sid: epoch}, Options: &contract.CommitOptions{AutoParents: &auto},
		Changes: []contract.Change{contract.PutFile(lp, base, []contract.Chunk{{SHA256: sum, Size: int64(len(logical))}},
			contract.CRC32Hex(crc(logical)), w.clock.Now().UnixMilli(), false)}})
	if err != nil {
		t.Fatal(err)
	}
}

func crc(s string) uint32 { return crc32.ChecksumIEEE([]byte(s)) }

func eventKeys(evs []contract.CanonicalEvent) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.EventKey)
	}
	return out
}

func findEvent(evs []contract.CanonicalEvent, key string) (contract.CanonicalEvent, bool) {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].EventKey == key {
			return evs[i], true
		}
	}
	return contract.CanonicalEvent{}, false
}

func retracts(t *testing.T, evs []contract.CanonicalEvent) []contract.RetractData {
	t.Helper()
	var out []contract.RetractData
	for _, e := range evs {
		if e.Type == contract.EventRetract {
			var d contract.RetractData
			if err := json.Unmarshal(e.Data, &d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
	}
	return out
}

// update decodes the ACP update of an acp.update event.
func update(t *testing.T, e contract.CanonicalEvent) map[string]any {
	t.Helper()
	var d struct {
		Update    map[string]any       `json:"update"`
		Truncated *contract.Truncation `json:"truncated"`
	}
	if err := json.Unmarshal(e.Data, &d); err != nil {
		t.Fatal(err)
	}
	return d.Update
}

// Synthetic transcript records.

func ts(sec int) string { return t0.Add(time.Duration(sec) * time.Second).Format(time.RFC3339Nano) }

func rec(t *testing.T, v map[string]any) string {
	t.Helper()
	v["sessionId"] = sid
	raw, err := contract.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

func prompt(t *testing.T, uuid, cwd string, sec int, content any) string {
	return rec(t, map[string]any{"type": "user", "uuid": uuid, "timestamp": ts(sec), "cwd": cwd, "entrypoint": "cli",
		"message": map[string]any{"role": "user", "content": content}})
}

func reply(t *testing.T, uuid, msgID, cwd string, sec int, content ...map[string]any) string {
	return rec(t, map[string]any{"type": "assistant", "uuid": uuid, "timestamp": ts(sec), "cwd": cwd,
		"message": map[string]any{"id": msgID, "role": "assistant", "content": content, "stop_reason": "end_turn"}})
}

func toolResult(t *testing.T, uuid, toolUseID, cwd, text string, sec int) string {
	return rec(t, map[string]any{"type": "user", "uuid": uuid, "timestamp": ts(sec), "cwd": cwd,
		"message": map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result",
			"tool_use_id": toolUseID, "content": text}}}})
}

func compactBoundary(t *testing.T, uuid, cwd string, sec int) string {
	return rec(t, map[string]any{"type": "system", "subtype": "compact_boundary", "uuid": uuid, "timestamp": ts(sec),
		"cwd": cwd, "content": "Conversation compacted"})
}

func compactSummary(t *testing.T, uuid, cwd string, sec int) string {
	return rec(t, map[string]any{"type": "user", "uuid": uuid, "timestamp": ts(sec), "cwd": cwd, "isCompactSummary": true,
		"message": map[string]any{"role": "user", "content": "Summary of the conversation so far."}})
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}
