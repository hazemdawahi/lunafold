// Package hubtest is a small machine for tests against the real hub: it signs its changes, commits them and reads back what
// the hub gives out, with nothing between (state.md §18.1, §18.2). e2e/test/signed-changes.test.ts starts the hub.
package hubtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Env names the file that says where the hub is: a new one that is set up, with one computer and no list yet.
const Env = "LUNAFOLD_TEST_HUB"

type setup struct {
	URL       string `json:"url"`
	CAFile    string `json:"caFile"`
	Workspace string `json:"workspace"`
	SpaceID   string `json:"spaceId"`
	DeviceID  string `json:"deviceId"`
	Token     string `json:"token"`
}

// World is the workspace of that hub, with the machines of its list.
type World struct {
	setup
	T *testing.T
	// Mac is the hub's first computer. Air is another one and GPU a server that has the files.
	Mac, Air, GPU *Machine
	http          *http.Client
	code          signing.RecoveryKey
}

// Machine is one machine of the list, with its keys, its list and its token.
type Machine struct {
	*signing.Disk
	ID   string
	w    *World
	hub  *routerapi.Client
	line contract.Machine
	sent int
}

// Change is a change of a commit with its signature.
type Change struct {
	contract.Change
	Signed *contract.ChangeSigned `json:"signed,omitempty"`
}

// Entry is an entry with its signature.
type Entry struct {
	contract.Entry
	Signed *contract.ChangeSigned `json:"signed,omitempty"`
}

// Gone is a signed delete.
type Gone struct {
	Path   string                `json:"path"`
	Signed contract.ChangeSigned `json:"signed"`
}

// Item is one path of the feed.
type Item struct {
	Path   string                 `json:"path"`
	Op     contract.CommitOp      `json:"op"`
	Entry  *Entry                 `json:"entry"`
	Signed *contract.ChangeSigned `json:"signed"`
}

// OpSign signs an entry or a delete again (state.md §18.8).
const OpSign contract.CommitOp = "sign"

// Open makes the list of the hub that Env names. Without one the test does not run here.
func Open(t *testing.T) *World {
	t.Helper()
	file := os.Getenv(Env)
	if file == "" {
		t.Skipf("needs a hub: e2e/test/signed-changes.test.ts sets %s", Env)
	}
	w := &World{T: t}
	raw, err := os.ReadFile(file)
	w.must(err)
	w.must(json.Unmarshal(raw, &w.setup))
	pem, err := os.ReadFile(w.CAFile)
	w.must(err)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(pem)
	w.http = &http.Client{Timeout: time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}
	w.code, err = signing.NewCode().Keys(w.Workspace)
	w.must(err)

	w.Mac = w.machine(w.DeviceID, "mac", contract.KindComputer)
	w.Air = w.machine("dev_01kdq000000000000000000002", "air", contract.KindComputer)
	w.GPU = w.machine("dev_01kdq000000000000000000003", "gpu", contract.KindServer)
	list := contract.MachineList{At: time.Now().UnixMilli(), Spaces: []contract.ListSpace{{ID: w.SpaceID, Name: "dev"}}}
	for _, m := range w.all() {
		list.Machines = append(list.Machines, m.line)
	}
	first, err := w.code.SignFirst(w.Workspace, list)
	w.must(err)
	w.Mac.hub = w.Mac.hub.WithToken(w.Token)
	w.must(w.Mac.hub.PutList(t.Context(), first))
	for _, m := range w.all() {
		w.must(m.Begin(w.Workspace, first))
	}
	host, err := url.Parse(w.URL)
	w.must(err)
	for _, m := range []*Machine{w.Air, w.GPU} {
		token, err := signing.Token(t.Context(), m.hub, m.Disk, host.Host, time.Now().UnixMilli())
		w.must(err)
		m.hub = m.hub.WithToken(token)
	}
	// The person's yes to the whole folder there (contracts/whole-folder.md §1).
	w.must(w.Mac.Do(http.MethodPost, "/v1/devices/"+w.GPU.ID+"/whole-folder", nil, nil))
	return w
}

func (w *World) all() []*Machine { return []*Machine{w.Mac, w.Air, w.GPU} }

func (w *World) must(err error) {
	w.T.Helper()
	if err != nil {
		w.T.Fatal(err)
	}
}

func (w *World) machine(id, name string, kind contract.MachineKind) *Machine {
	w.T.Helper()
	dir := w.T.TempDir()
	keys, err := signing.LoadKeys(dir)
	w.must(err)
	m := &Machine{Disk: signing.Open(dir), ID: id, w: w, hub: &routerapi.Client{BaseURL: w.URL, UserAgent: "lunafold-test", HTTP: w.http}}
	m.line = contract.Machine{ID: id, Name: name, Kind: kind, Since: 1, Day: keys.Day(), Seal: keys.Seal()}
	if kind == contract.KindServer {
		m.line.Files, m.line.Values.Only = contract.FilesAll, []contract.ValuesProject{}
		return m
	}
	yes, _, err := ed25519.GenerateKey(rand.Reader)
	w.must(err)
	m.line.Yes = &contract.MachineYes{Kind: contract.YesPassword, Key: base64.RawURLEncoding.EncodeToString(yes)}
	m.line.Folders, m.line.Values.All = map[string]string{w.SpaceID: "/Users/ana/dev"}, true
	return m
}

// Relist gives the hub and every machine that stays the next list, signed by the recovery code.
func (w *World) Relist(change func(*contract.MachineList)) {
	w.T.Helper()
	last, err := w.Mac.Newest()
	w.must(err)
	next, err := w.code.SignNext(w.Workspace, last, time.Now().UnixMilli(), change)
	w.must(err)
	w.must(w.Mac.hub.PutList(w.T.Context(), next))
	for _, m := range w.all() {
		w.must(m.Take([]contract.Signed{next}))
	}
}

// Do sends one request; an answer of the hub that is an error comes as *contract.Error.
func (m *Machine) Do(method, path string, body, out any) error {
	_, err := m.hub.Do(m.w.T.Context(), routerapi.Request{Method: method, Path: path, Body: body}, out)
	return err
}

func (m *Machine) ns(rest string) string { return "/v1/ns/" + m.w.SpaceID + "/" + rest }

// File stores the text and gives the put of it. base nil: nothing is there.
func (m *Machine) File(path, text string, base *contract.Base) contract.Change {
	m.w.T.Helper()
	sum := sha256.Sum256([]byte(text))
	sha := hex.EncodeToString(sum[:])
	token, err := m.hub.Token(m.w.T.Context())
	m.w.must(err)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, m.w.URL+"/v1/blobs/"+sha, bytes.NewReader([]byte(text)))
	m.w.must(err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := m.w.http.Do(req)
	m.w.must(err)
	_ = res.Body.Close()
	if res.StatusCode/100 != 2 {
		m.w.T.Fatalf("the piece was not stored: %s", res.Status)
	}
	return contract.PutFile(path, orAbsent(base), []contract.Chunk{{SHA256: sha, Size: int64(len(text))}},
		fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(text))), time.Now().UnixMilli(), false)
}

func orAbsent(b *contract.Base) *contract.Base {
	if b == nil {
		return &contract.Base{Absent: true}
	}
	return b
}

// EntryOf is what a change makes of its path, as its signature covers it.
func EntryOf(c contract.Change) contract.Entry {
	e := contract.Entry{Path: c.Path, Kind: c.Kind, ContentID: c.ContentID, Target: c.Target, BytesFrom: c.BytesFrom, NeverSyncOverride: c.NeverSyncOverride, Result: c.Result, Cut: c.Cut, Chunks: c.Chunks}
	switch c.Op {
	case contract.OpMkdir:
		e.Kind = contract.EntryDir
	case contract.OpDelete:
		e.Kind = contract.EntryKind(contract.ChangeGone)
	}
	if c.Size != nil {
		e.Size = *c.Size
	}
	if c.MtimeMs != nil {
		e.MtimeMs = *c.MtimeMs
	}
	if c.Exec != nil {
		e.Exec = *c.Exec
	}
	return e
}

// Signed is the change with its signature. before is the stamp of what this machine knows at the path, 0 for nothing.
func (m *Machine) Signed(c contract.Change, before int64) Change {
	m.w.T.Helper()
	return m.SignedAs(c, EntryOf(c), before)
}

// SignedAs is Signed for the entry that stays, of a change OpSign.
func (m *Machine) SignedAs(c contract.Change, e contract.Entry, before int64) Change {
	m.w.T.Helper()
	s, err := m.SignChange(m.w.SpaceID, e, before)
	m.w.must(err)
	return Change{Change: c, Signed: &s}
}

// Commit sends the changes as they are.
func (m *Machine) Commit(changes ...Change) (contract.CommitResult, error) {
	m.sent++
	var out contract.CommitResult
	err := m.Do(http.MethodPost, m.ns("commit"), map[string]any{
		"idempotencyKey": fmt.Sprintf("hubtest-%s-%s-%06d", m.line.Name, strings.ToLower(rand.Text()[:8]), m.sent), "changes": changes,
	}, &out)
	return out, err
}

// Put signs a text at a path, sends it and gives the change with the version that it has now.
func (m *Machine) Put(path, text string, base *contract.Base, before int64) (Change, int64) {
	m.w.T.Helper()
	c := m.Signed(m.File(path, text, base), before)
	r, err := m.Commit(c)
	m.w.must(err)
	return c, r.Seq
}

// Index is the whole index below a path, with its signed deletes.
func (m *Machine) Index(prefix string) (entries []Entry, gone []Gone) {
	m.w.T.Helper()
	for cursor := ""; ; {
		var page struct {
			Entries    []Entry `json:"entries"`
			Gone       []Gone  `json:"gone"`
			NextCursor *string `json:"nextCursor"`
		}
		q := url.Values{"prefix": {prefix}, "cursor": {cursor}}
		m.w.must(m.Do(http.MethodGet, m.ns("index?"+q.Encode()), nil, &page))
		entries, gone = append(entries, page.Entries...), append(gone, page.Gone...)
		if page.NextCursor == nil {
			return entries, gone
		}
		cursor = *page.NextCursor
	}
}

// Feed is every item after a commit.
func (m *Machine) Feed(since int64) (items []Item) {
	m.w.T.Helper()
	for {
		var page struct {
			Changes []struct {
				Items []Item `json:"items"`
			} `json:"changes"`
			NextSince int64 `json:"nextSince"`
			HasMore   bool  `json:"hasMore"`
		}
		m.w.must(m.Do(http.MethodGet, m.ns(fmt.Sprintf("changes?since=%d", since)), nil, &page))
		for _, c := range page.Changes {
			items = append(items, c.Items...)
		}
		if !page.HasMore {
			return items
		}
		since = page.NextSince
	}
}

// Checks says who wrote an entry, or why it does not check out: steps 2 to 5 of state.md §18.4.
func (m *Machine) Checks(e Entry) (contract.Machine, error) {
	if e.Signed == nil {
		return contract.Machine{}, fmt.Errorf("%s has no signature", e.Path)
	}
	return m.CheckChange(m.w.SpaceID, e.Entry, *e.Signed)
}

// ChecksGone is Checks for a delete.
func (m *Machine) ChecksGone(path string, s contract.ChangeSigned) (contract.Machine, error) {
	return m.CheckChange(m.w.SpaceID, contract.Entry{Path: path, Kind: contract.EntryKind(contract.ChangeGone)}, s)
}
