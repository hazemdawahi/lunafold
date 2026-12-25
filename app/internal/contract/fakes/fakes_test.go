package fakes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var t0 = time.UnixMilli(1797431405000)

func TestClock(t *testing.T) {
	c := NewClock(t0)
	timer := c.NewTimer(2 * time.Second)
	ticker := c.NewTicker(time.Second)
	stopped := c.NewTimer(time.Second)
	stopped.Stop()
	c.Advance(1500 * time.Millisecond)
	select {
	case <-timer.C():
		t.Fatal("timer fired early")
	default:
	}
	if got := <-ticker.C(); !got.Equal(t0.Add(time.Second)) {
		t.Errorf("tick at %v", got)
	}
	c.Advance(time.Second)
	if got := <-timer.C(); !got.Equal(t0.Add(2 * time.Second)) {
		t.Errorf("timer at %v", got)
	}
	select {
	case <-stopped.C():
		t.Error("stopped timer fired")
	default:
	}
	if !c.Now().Equal(t0.Add(2500 * time.Millisecond)) {
		t.Errorf("now %v", c.Now())
	}
}

func TestSecretsAndPower(t *testing.T) {
	ctx := context.Background()
	s := NewSecrets()
	if _, err := s.Get(ctx, contract.KeychainDeviceToken); !errors.Is(err, contract.ErrSecretNotFound) {
		t.Errorf("missing: %v", err)
	}
	s.Set(ctx, contract.KeychainDeviceToken, "lfd_x")
	if v, _ := s.Get(ctx, contract.KeychainDeviceToken); v != "lfd_x" {
		t.Errorf("got %q", v)
	}
	s.Delete(ctx, contract.KeychainDeviceToken)
	if _, err := s.Get(ctx, contract.KeychainDeviceToken); err == nil {
		t.Error("deleted value still there")
	}

	p := NewPower()
	cancel := p.Subscribe(func(ev contract.PowerEvent) { ev.Allow(); ev.Allow() })
	p.Subscribe(func(contract.PowerEvent) {})
	if n := p.Emit(contract.PowerWillSleep, t0)(); n != 1 {
		t.Errorf("allowed %d", n)
	}
	cancel()
	if n := p.Emit(contract.PowerWillSleep, t0)(); n != 0 {
		t.Errorf("allowed after cancel %d", n)
	}
}

func TestLeases(t *testing.T) {
	l := NewLeases(func() time.Time { return t0 })
	var kinds []contract.LeaseChangeKind
	cancel := l.Watch(func(c contract.LeaseChange) {
		kinds = append(kinds, c.Kind)
		l.Held(c.SessionID) // re-entrant reads must not deadlock
	})
	l.Grant("s1", 3)
	l.Fence("s1")
	if _, ok := l.Held("s1"); ok {
		t.Error("held while fenced")
	}
	l.Resume("s1")
	if e, ok := l.Held("s1"); !ok || e != 3 {
		t.Errorf("held %d %v", e, ok)
	}
	l.Release("s1")
	if e, ok := l.LastHolder("s1"); !ok || e != 3 {
		t.Errorf("last holder %d %v", e, ok)
	}
	cancel()
	l.Grant("s1", 4)
	want := []contract.LeaseChangeKind{"granted", "fenced", "resumed", "released"}
	if strings.Join(toStrings(kinds), ",") != strings.Join(toStrings(want), ",") {
		t.Errorf("changes %v", kinds)
	}
}

func toStrings[T ~string](xs []T) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = string(x)
	}
	return out
}

func TestEvents(t *testing.T) {
	ctx := context.Background()
	e := NewEvents("dev_x")
	e.SetEpoch("s1", 2)
	a, _ := contract.NewEvent(contract.TurnStartEventKey("trn_1"), 1, contract.TurnStartedData{TurnID: "trn_1", Source: "terminal"})
	b, _ := contract.NewEvent(contract.TurnEndEventKey("trn_1"), 2, contract.TurnEndedData{TurnID: "trn_1", StopReason: contract.TurnEndEndTurn})
	seqs, err := e.Canonical(ctx, "s1", 2, []contract.CanonicalEventInput{a, b})
	if err != nil || len(seqs) != 2 || seqs[0] != 1 || seqs[1] != 2 {
		t.Fatalf("seqs %v %v", seqs, err)
	}
	again, _ := e.Canonical(ctx, "s1", 2, []contract.CanonicalEventInput{a})
	b2, _ := contract.NewEvent(b.EventKey, 3, contract.TurnEndedData{TurnID: "trn_1", StopReason: contract.TurnEndCancelled})
	changed, _ := e.Canonical(ctx, "s1", 2, []contract.CanonicalEventInput{b2})
	if again[0] != 1 || changed[0] != 3 {
		t.Errorf("dedupe %v, changed %v", again, changed)
	}
	if _, err := e.Canonical(ctx, "s1", 1, []contract.CanonicalEventInput{a}); !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Errorf("stale epoch: %v", err)
	}
	r, _ := contract.NewEvent(contract.RetractEventKey("01m9zm56h8wy8eb36fp69aq5pb"), 4, contract.RetractData{EventKeys: []string{a.EventKey}, Reason: "superseded"})
	e.Canonical(ctx, "s1", 2, []contract.CanonicalEventInput{r})
	keys, _ := e.KnownKeys(ctx, "s1")
	if !keys[a.EventKey].Retracted || keys[b.EventKey].Seq != 3 || len(e.Stored("s1")) != 4 {
		t.Errorf("keys %+v", keys)
	}
}

func TestStorage(t *testing.T) {
	ctx := context.Background()
	s := NewStorage("dev_01m2h6rpe8nq3q1hhw4qwhkr9d", "Studio MacBook", func() time.Time { return t0 })
	const ns = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz"
	data := []byte("hello world\n")
	sha := contract.SHA256Hex(data)
	missing, _ := s.MissingBlobs(ctx, []string{sha})
	if len(missing) != 1 {
		t.Fatalf("missing %v", missing)
	}
	open := func(b []byte) func() (io.ReadCloser, error) {
		return func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
	}
	if err := s.PutBlobs(ctx, []contract.BlobSource{{SHA256: sha, Size: 12, Open: open([]byte("tampered!!!\n"))}}); !contract.IsCode(err, contract.CodeDigestMismatch) {
		t.Errorf("digest: %v", err)
	}
	gone := func() (io.ReadCloser, error) { return nil, io.ErrUnexpectedEOF }
	if err := s.PutBlobs(ctx, []contract.BlobSource{{SHA256: sha, Size: 12, Open: gone}}); !contract.IsCode(err, contract.CodeDigestMismatch) {
		t.Errorf("a file that is gone: %v", err)
	}
	if err := s.PutBlobs(ctx, []contract.BlobSource{{SHA256: sha, Size: 12, Open: open(data)}}); err != nil {
		t.Fatal(err)
	}
	rc, _ := s.GetBlob(ctx, sha, &contract.ByteRange{Offset: 6, Length: 5})
	if got, _ := io.ReadAll(rc); string(got) != "world" {
		t.Errorf("range %q", got)
	}

	auto := true
	put := contract.PutFile("docs/a.txt", contract.BaseAbsent(), []contract.Chunk{{SHA256: sha, Size: 12}}, "af083b2d", t0.UnixMilli(), false)
	req := contract.CommitRequest{IdempotencyKey: "key-0000000000000001", Changes: []contract.Change{put}, Options: &contract.CommitOptions{AutoParents: &auto}}
	res, err := s.Commit(ctx, ns, req)
	if err != nil || res.Seq != 1 || res.Results[0].Entry.Version != 1 {
		t.Fatalf("commit %+v %v", res, err)
	}
	if again, _ := s.Commit(ctx, ns, req); again.Seq != 1 {
		t.Error("idempotent retry made a new commit")
	}
	req.Message = new(string)
	if _, err := s.Commit(ctx, ns, req); !contract.IsCode(err, contract.CodeIdempotencyMismatch) {
		t.Errorf("mismatch: %v", err)
	}
	stale := contract.PutFile("docs/a.txt", contract.BaseVersion(7), nil, "00000000", 0, false)
	_, err = s.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: "key-0000000000000002", Changes: []contract.Change{stale}})
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeConflict || len(ce.Details["conflicts"].([]any)) != 1 {
		t.Errorf("conflict: %v", err)
	}
	if _, err := s.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: "key-0000000000000003",
		Changes: []contract.Change{contract.Delete("docs", contract.BaseAny(), false)}}); !contract.IsCode(err, contract.CodeDirNotEmpty) {
		t.Errorf("dir_not_empty: %v", err)
	}
	moved, err := s.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: "key-0000000000000004",
		Changes: []contract.Change{contract.Move("docs", "archive", contract.BaseAny(), nil)}})
	if err != nil || moved.Results[0].Affected != 2 {
		t.Fatalf("move %+v %v", moved, err)
	}
	page, _ := s.Index(ctx, ns, contract.IndexOptions{})
	if len(page.Entries) != 2 || page.Entries[1].Path != "archive/a.txt" || page.AsOfSeq != 2 {
		t.Errorf("index %+v", page)
	}
	feed, _ := s.Changes(ctx, ns, 1, contract.ChangesOptions{})
	var movedFrom []string
	for _, it := range feed.Changes[0].Items {
		if it.MovedFrom != nil {
			movedFrom = append(movedFrom, *it.MovedFrom+">"+it.Path)
		}
	}
	if strings.Join(movedFrom, ",") != "docs>archive,docs/a.txt>archive/a.txt" || feed.NextSince != 2 {
		t.Errorf("feed %v %+v", movedFrom, feed)
	}

	lock, err := s.AcquireLock(ctx, ns, contract.CreateLockRequest{Path: "archive/a.txt", Reason: contract.LockReasonUploading})
	if err != nil || lock.BaseEtag == nil || !strings.HasPrefix(*lock.Token, "urn:uuid:") {
		t.Fatalf("lock %+v %v", lock, err)
	}
	if _, err := s.AcquireLock(ctx, ns, contract.CreateLockRequest{Path: "archive", Depth: contract.DepthInfinity, Reason: contract.LockReasonUser}); !contract.IsCode(err, contract.CodeLocked) {
		t.Errorf("overlapping lock: %v", err)
	}
	if err := s.ReleaseLock(ctx, ns, lock.LockID, false); err != nil {
		t.Error(err)
	}

	if _, err := s.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: "key-0000000000000005",
		Changes: []contract.Change{contract.Delete("archive", contract.BaseAny(), true)}}); err != nil {
		t.Fatal(err)
	}
	deleted, _ := s.Deleted(ctx, ns, contract.DeletedOptions{})
	hist, _ := s.History(ctx, ns, contract.HistoryOptions{Path: "archive/a.txt"})
	if len(deleted.Items) != 2 || len(hist.Versions) != 2 || hist.Versions[0].Op != contract.HistoryDelete {
		t.Errorf("deleted %+v history %+v", deleted, hist)
	}
	// As the router: an entry of the history has no chunks, one read by its version has.
	was := hist.Versions[1]
	if en, err := s.EntryAt(ctx, ns, "archive/a.txt", was.Seq); err != nil || en.ContentID != put.ContentID || len(en.Chunks) == 0 || len(was.Entry.Chunks) != 0 {
		t.Errorf("EntryAt %+v, %v; in the history %+v", en, err, was.Entry)
	}
	if _, err := s.EntryAt(ctx, ns, "archive/a.txt", hist.Versions[0].Seq); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("EntryAt after the delete: %v", err)
	}
	restored, err := s.Restore(ctx, ns, contract.RestoreRequest{IdempotencyKey: "key-0000000000000006", Path: "archive/a.txt", Seq: 2})
	if err != nil || restored.Results[0].Entry.ContentID != put.ContentID {
		t.Errorf("restore %+v %v", restored, err)
	}
	s.FailNext("Index", contract.NewError(contract.CodeFeedExpired, ""))
	if _, err := s.Index(ctx, ns, contract.IndexOptions{}); !contract.IsCode(err, contract.CodeFeedExpired) {
		t.Errorf("FailNext: %v", err)
	}
}

func TestSyncerAndAgentState(t *testing.T) {
	s := NewSyncer()
	go func() {
		time.Sleep(10 * time.Millisecond)
		s.SetApplied("spc_x", 5)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.WaitApplied(ctx, "spc_x", 5); err != nil {
		t.Fatal(err)
	}
	short, cancel2 := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel2()
	if err := s.WaitApplied(short, "spc_x", 6); !contract.IsCode(err, contract.CodeSyncTimeout) {
		t.Errorf("timeout: %v", err)
	}
	a := NewAgentState()
	a.FlushResults["s1"] = contract.FlushResult{AgentSeq: 9}
	if r, _ := a.FlushSession(context.Background(), "s1", 2); r.AgentSeq != 9 || a.Calls()[0].Epoch != 2 {
		t.Errorf("flush %+v %+v", r, a.Calls())
	}
}

func TestPortTunnel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tun := NewPortTunnel(func(_ string, _ int, conn net.Conn) error {
		_, err := io.Copy(conn, conn)
		return err
	})
	open := func(ctx context.Context) (net.Conn, chan error) {
		here, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		there, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- tun.Connect(ctx, "dev_m", 3000, there.(*net.TCPConn)) }()
		return here, done
	}
	here, done := open(context.Background())
	defer here.Close()
	here.Write([]byte("ping"))
	here.(*net.TCPConn).CloseWrite()
	if got, err := io.ReadAll(here); err != nil || string(got) != "ping" {
		t.Errorf("echo %q %v", got, err)
	}
	if err := <-done; err != nil || tun.Connects() != 1 {
		t.Errorf("connect %v, %d connections", err, tun.Connects())
	}
	ctx, cancel := context.WithCancel(context.Background())
	here, done = open(ctx)
	defer here.Close()
	cancel()
	if _, err := io.ReadAll(here); err == nil {
		t.Error("the end of ctx did not reset the connection")
	}
	if <-done == nil {
		t.Error("connect gave no error after a reset")
	}
}

func TestRouterAndProcess(t *testing.T) {
	ctx := context.Background()
	r := NewRouter()
	r.Now = func() int64 { return 7 }
	r.Results[contract.TypeLeaseRenew] = contract.LeaseRenewResult{Leases: []contract.LeaseRenewal{{SessionID: "s1", Epoch: 2, OK: true}}}
	got, err := contract.CallResult[contract.LeaseRenewResult](ctx, r, &contract.LeaseRenewMsg{Leases: []contract.HeldLease{{SessionID: "s1", Epoch: 2}}})
	if err != nil || !got.Leases[0].OK {
		t.Fatalf("call %+v %v", got, err)
	}
	r.Errors[contract.TypeLeaseRequest] = contract.NewError(contract.CodeLeaseHeld, "")
	if _, err := r.Call(ctx, &contract.LeaseRequestMsg{SessionID: "s1"}); !contract.IsCode(err, contract.CodeLeaseHeld) {
		t.Errorf("error frame: %v", err)
	}
	if sent := r.Sent(); len(sent) != 2 || sent[0].(*contract.LeaseRenewMsg).ID != "m1" || sent[0].(*contract.LeaseRenewMsg).TS != 7 {
		t.Errorf("sent %+v", sent)
	}
	r.Handle(contract.TypeSyncHead, func(_ context.Context, m contract.Message) (any, error) {
		return m.(*contract.SyncHeadMsg).Seq, nil
	})
	if res, _ := r.Deliver(ctx, &contract.SyncHeadMsg{Seq: 4}); res != int64(4) {
		t.Errorf("deliver %v", res)
	}
	r.SetState(contract.ConnDisconnected)
	if err := r.Send(&contract.PresenceAwakeMsg{}); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("offline send: %v", err)
	}

	ad := NewAdapter()
	proc, _ := ad.Spawn(ctx, contract.SpawnOptions{Cwd: "/tmp"})
	p := proc.(*Process)
	go func() {
		line, _ := io.ReadAll(io.LimitReader(p.AgentIn(), 9))
		p.AgentOut().Write(append(line, '\n'))
	}()
	proc.Stdin().Write([]byte(`{"id":1}` + "\n"))
	buf := make([]byte, 10)
	if _, err := io.ReadFull(proc.Stdout(), buf); err != nil || string(buf) != "{\"id\":1}\n\n" {
		t.Errorf("echo %q %v", buf, err)
	}
	proc.Kill()
	if err := proc.Wait(); !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Errorf("wait: %v", err)
	}
	var caps map[string]any
	if json.Unmarshal(ad.ClientCapabilities(), &caps) != nil || caps["terminal"] != false {
		t.Errorf("client caps %s", ad.ClientCapabilities())
	}
	in, err := ad.SignIn(ctx, false, nil, nil, nil)
	if st, _ := ad.AuthStatus(ctx); err != nil || !in.OK || !st.OK || *st.Method != "claude.ai" {
		t.Errorf("signed in: %+v %+v %v", in, st, err)
	}
	err = ad.SignOut(ctx, nil, nil, nil)
	if st, _ := ad.AuthStatus(ctx); err != nil || st.OK || st.Kind != contract.AuthNone {
		t.Errorf("signed out: %+v %v", st, err)
	}
}

func TestTokenizer(t *testing.T) {
	tok := NewTokenizer(contract.PathProfile{Home: "/Users/sam", TmpRoot: "/private/tmp",
		ClaudeConfigDir: "/Users/sam/.claude", Spaces: map[string]string{"spc_1": "/Users/sam/Projects"}})
	in := `{"cwd":"/Users/sam/Projects/app","cfg":"/Users/sam/.claude/x","lit":"@@LF_HOME@@","h":"/Users/sam"}`
	out, _ := tok.TokenizeFile("sessions/s/transcript.jsonl", []byte(in))
	want := `{"cwd":"@@LF_SPACE:spc_1@@/app","cfg":"@@LF_CLAUDE_CONFIG@@/x","lit":"@@LF_ESC@@HOME@@","h":"@@LF_HOME@@"}`
	if string(out) != want {
		t.Errorf("tokenized %s", out)
	}
	back, _ := tok.DetokenizeFile("x", out)
	if string(back) != in {
		t.Errorf("round trip %s", back)
	}
}
