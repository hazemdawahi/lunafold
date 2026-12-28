package agentstate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Canonical events (agents.md §3.3, stream.md §8.4–§8.7): the lease holder tails its logical
// transcript mirror, redacts every event, offloads images and oversized data and sends the events
// under its epoch. A new epoch or a rewritten transcript is reconciled with the router's keys:
// unchanged events are skipped and keys that vanished from the transcript are retracted.

const (
	neverSyncedText = "[never-synced file]"
	// neverToolsKept bounds the remembered tool calls that named a never-synced path.
	neverToolsKept = 4096
	// retractMaxKeys is the most keys one retract event carries (stream.md §8.3: 1–1000).
	retractMaxKeys = 1000
	// frameBudget keeps one session.events message below wsMessageMaxBytes.
	frameBudget = contract.WsMessageMaxBytes - 64*1024
)

// transcriptKeyPrefixes are the key namespaces the tailer derives from the transcript (stream.md
// §8.4); only these are ever retracted by it.
var transcriptKeyPrefixes = []string{"msg:", "tool:", "plan:", "compact:", "title:", "mode:", "sys:"}

func transcriptKey(k string) bool {
	for _, p := range transcriptKeyPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// outEvent is a prepared event and the blobs it references.
type outEvent struct {
	ev    contract.CanonicalEventInput
	blobs []contract.BlobSource
}

// emitEvents sends sid's transcript events under epoch, from the checkpoint when it belongs to epoch,
// else reconciled with the router's keys. The checkpoint advances only after every page is acked.
// While the router has no room the events go out without the pictures and long outputs they name; those
// are stored once it takes them (Owes, stream.md §8.7).
func (s *Sync) emitEvents(ctx context.Context, sid string, epoch int64) error {
	if s.deps.BackgroundOnly {
		return nil // no page shows a session (config.md §3): nothing is read, uploaded or asked for one
	}
	r := s.session(sid)
	f, err := os.Open(s.mirrorPath(sid))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
	}
	defer f.Close()
	size := r.Transcript.LogicalSize
	owed := r.Owes && s.held() == nil
	cp, reconcile := r.Tail, r.TailEpoch != epoch || owed
	if reconcile {
		cp = contract.TailCheckpoint{}
	}
	res, err := s.adapter.Tail(f, size, cp)
	if err != nil {
		return err
	}
	reason := "transcript_truncated" // a new holder retracts events whose records never reached storage
	if res.Rewritten {
		reconcile = true
		if cp.Offset <= size {
			reason = "transcript_rewritten"
		}
	}
	if !reconcile && len(res.Events) == 0 {
		r.Tail = res.Checkpoint
		return nil
	}
	if err := s.maySend(ctx, transcriptLP(sid)); err != nil {
		return err
	}
	prep := &eventPrep{never: map[string]bool{}}
	if sr, ok := s.tok.(SecretRedactor); ok {
		prep.secrets = sr
	}
	if !reconcile {
		prep.order = append(prep.order, r.NeverTools...)
		for _, id := range r.NeverTools {
			prep.never[id] = true
		}
	}
	prepared := make([]outEvent, 0, len(res.Events))
	for _, ev := range res.Events {
		o, err := prep.prepare(ev)
		if err != nil {
			return err
		}
		prepared = append(prepared, o)
	}
	send, retract := prepared, []string(nil)
	if reconcile {
		if send, retract, err = s.reconcile(ctx, sid, prepared); err != nil {
			return err
		}
	}
	evs, err := retractEvents(retract, reason, s.clock.Now())
	if err != nil {
		return err
	}
	var blobs []contract.BlobSource // images and full data: stored before the events that name them
	naming := send
	if owed {
		naming = prepared
	}
	for _, o := range naming {
		blobs = append(blobs, o.blobs...)
	}
	for _, o := range send {
		evs = append(evs, o.ev)
	}
	switch err := s.putMissing(ctx, blobs); {
	case contract.IsNoRoom(err):
		r.Owes = true
	case err != nil:
		return err
	case owed:
		r.Owes = false
	}
	if err := s.sendEvents(ctx, sid, epoch, evs); err != nil {
		return err
	}
	r.Tail, r.TailEpoch = res.Checkpoint, epoch
	r.NeverTools = prep.order
	if len(r.NeverTools) > neverToolsKept {
		r.NeverTools = append([]string(nil), r.NeverTools[len(r.NeverTools)-neverToolsKept:]...)
	}
	return nil
}

// reconcile drops events the router already has with the same hash and lists the transcript keys
// the router has that the transcript no longer produces (oldest first).
func (s *Sync) reconcile(ctx context.Context, sid string, prepared []outEvent) ([]outEvent, []string, error) {
	known, err := s.events.KnownKeys(ctx, sid)
	if err != nil {
		return nil, nil, err
	}
	have := make(map[string]bool, len(prepared))
	var send []outEvent
	for _, o := range prepared {
		have[o.ev.EventKey] = true
		if k, ok := known[o.ev.EventKey]; ok && !k.Retracted && k.ContentHash == o.ev.ContentHash {
			continue
		}
		send = append(send, o)
	}
	var gone []contract.EventKeyInfo
	for k, info := range known {
		if !info.Retracted && transcriptKey(k) && !have[k] {
			info.EventKey = k
			gone = append(gone, info)
		}
	}
	sort.Slice(gone, func(i, j int) bool {
		if gone[i].Seq != gone[j].Seq {
			return gone[i].Seq < gone[j].Seq
		}
		return gone[i].EventKey < gone[j].EventKey
	})
	retract := make([]string, len(gone))
	for i, g := range gone {
		retract[i] = g.EventKey
	}
	return send, retract, nil
}

// retractEvents builds one retract event per retractMaxKeys keys.
func retractEvents(keys []string, reason string, now time.Time) ([]contract.CanonicalEventInput, error) {
	var out []contract.CanonicalEventInput
	for len(keys) > 0 {
		n := min(len(keys), retractMaxKeys)
		ev, err := contract.NewEvent("retract:"+contract.NewULID(now), now.UnixMilli(),
			contract.RetractData{EventKeys: keys[:n], Reason: reason})
		if err != nil {
			return nil, contract.Errorf(contract.CodeInternal, "retract event: %v", err)
		}
		out = append(out, ev)
		keys = keys[n:]
	}
	return out, nil
}

// sendEvents sends events in order, at most EventsPageMax and frameBudget bytes per call.
func (s *Sync) sendEvents(ctx context.Context, sid string, epoch int64, evs []contract.CanonicalEventInput) error {
	if len(evs) > 0 {
		s.goFirst(ctx)
	}
	for len(evs) > 0 {
		n, size := 0, 0
		for n < len(evs) && n < contract.EventsPageMax {
			sz := len(evs[n].Data) + len(evs[n].EventKey) + 256
			if n > 0 && size+sz > frameBudget {
				break
			}
			size += sz
			n++
		}
		if _, err := s.events.Canonical(ctx, sid, epoch, evs[:n]); err != nil {
			return err
		}
		evs = evs[n:]
	}
	return nil
}

// eventPrep redacts events (stream.md §8.7). never holds the tool calls whose input named a
// never-synced path, in order; their results are redacted too.
type eventPrep struct {
	never   map[string]bool
	order   []string
	secrets SecretRedactor
	whole   bool // no event is cut to the most that a message may have
}

// RedactEvents are evs, a whole transcript's, as the router gets them (stream.md §8.7): without secrets, pictures and what
// tools said of files that are never synced. But each is whole, however long: they become the text of a handover.
func RedactEvents(evs []contract.CanonicalEventInput) ([]contract.CanonicalEventInput, error) {
	p := &eventPrep{never: map[string]bool{}, whole: true}
	out := make([]contract.CanonicalEventInput, 0, len(evs))
	for _, ev := range evs {
		o, err := p.prepare(ev)
		if err != nil {
			return nil, err
		}
		out = append(out, o.ev)
	}
	return out, nil
}

// prepare redacts one event, offloads its images and, when the data is still above
// EventPayloadMaxBytes, truncates it with the full data as a blob. contentHash is recomputed.
func (p *eventPrep) prepare(ev contract.CanonicalEventInput) (outEvent, error) {
	if ev.Type != contract.EventACPUpdate {
		return outEvent{ev: ev}, nil
	}
	var data map[string]any
	dec := json.NewDecoder(bytes.NewReader(ev.Data))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil {
		return outEvent{}, contract.Errorf(contract.CodeInternal, "event %s: %v", ev.EventKey, err)
	}
	upd, _ := data["update"].(map[string]any)
	if upd == nil {
		return outEvent{ev: ev}, nil
	}
	changed := false
	switch kind, _ := upd["sessionUpdate"].(string); kind {
	case "tool_call", "tool_call_update":
		id, _ := upd["toolCallId"].(string)
		if id != "" && !p.never[id] && namesNeverSynced(upd) {
			p.never[id] = true
			p.order = append(p.order, id)
		}
		if p.never[id] || (id == "" && namesNeverSynced(upd)) {
			redactNeverSynced(upd)
			changed = true
		}
	}
	var out outEvent
	if offloadImages(upd, func(b contract.BlobSource) { out.blobs = append(out.blobs, b) }) {
		changed = true
	}
	walkStrings(upd, func(v string) string {
		nv, _ := RedactText(v)
		if p.secrets != nil {
			nv = p.secrets.RedactOwnSecrets(nv)
		}
		if nv != v {
			changed = true
		}
		return nv
	})
	raw := []byte(ev.Data)
	if changed {
		var err error
		if raw, err = contract.Marshal(data); err != nil {
			return outEvent{}, contract.Errorf(contract.CodeInternal, "event %s: %v", ev.EventKey, err)
		}
	}
	if len(raw) > contract.EventPayloadMaxBytes && !p.whole {
		var full contract.BlobSource
		var err error
		if raw, full, err = truncateData(data, raw); err != nil {
			return outEvent{}, contract.Errorf(contract.CodeInternal, "event %s: %v", ev.EventKey, err)
		}
		out.blobs = append(out.blobs, full)
		changed = true
	}
	if changed {
		ev.Data = raw
		ev.ContentHash = contract.SHA256Hex(raw)
	}
	out.ev = ev
	return out, nil
}

// contentKeys are tool input fields that hold file content or prose, not paths: a never-synced
// name inside them does not make the tool call about that file.
var contentKeys = map[string]bool{"content": true, "new_string": true, "old_string": true, "new_source": true,
	"prompt": true, "description": true, "text": true, "body": true, "message": true}

// namesNeverSynced reports whether a tool call's locations, diff paths or input name a never-synced
// path (state.md §10.3).
func namesNeverSynced(upd map[string]any) bool {
	if locs, ok := upd["locations"].([]any); ok {
		for _, l := range locs {
			if m, ok := l.(map[string]any); ok {
				if p, ok := m["path"].(string); ok && neverSyncedPath(p) {
					return true
				}
			}
		}
	}
	if items, ok := upd["content"].([]any); ok {
		for _, it := range items {
			if m, ok := it.(map[string]any); ok && m["type"] == "diff" {
				if p, ok := m["path"].(string); ok && neverSyncedPath(p) {
					return true
				}
			}
		}
	}
	return inputNamesNeverSynced(upd["rawInput"], "")
}

func inputNamesNeverSynced(v any, key string) bool {
	switch x := v.(type) {
	case string:
		if contentKeys[key] {
			return false
		}
		for _, w := range strings.FieldsFunc(x, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune("\"'`;|&<>(){}=,:", r) // git show HEAD:.env
		}) {
			if neverSyncedPath(w) {
				return true
			}
		}
	case map[string]any:
		for k, e := range x {
			if inputNamesNeverSynced(e, k) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if inputNamesNeverSynced(e, key) {
				return true
			}
		}
	}
	return false
}

// neverSyncedPath matches a logical or relative path against the never-synced list at any depth.
func neverSyncedPath(p string) bool {
	p = strings.Trim(strings.TrimSpace(p), "/")
	return p != "" && contract.IsNeverSyncedHere(p)
}

// redactNeverSynced replaces a tool call's input, output and content with neverSyncedText. Content
// stays an array of ACP tool call content so viewers can still parse it.
func redactNeverSynced(upd map[string]any) {
	for _, k := range []string{"rawInput", "rawOutput"} {
		if _, ok := upd[k]; ok {
			upd[k] = neverSyncedText
		}
	}
	items, ok := upd["content"].([]any)
	if !ok {
		if _, has := upd["content"]; has && upd["content"] != nil {
			upd["content"] = neverSyncedText
		}
		return
	}
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		switch m["type"] {
		case "diff":
			if m["oldText"] != nil {
				m["oldText"] = neverSyncedText
			}
			m["newText"] = neverSyncedText
		case "content":
			m["content"] = map[string]any{"type": "text", "text": neverSyncedText}
		}
	}
}

// offloadImages replaces the data of every ACP image block with a lunafold-blob: URI and reports
// the decoded bytes as blobs (stream.md §8.7).
func offloadImages(v any, add func(contract.BlobSource)) bool {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		if x["type"] == "image" {
			if d, ok := x["data"].(string); ok && d != "" {
				b, err := base64.StdEncoding.DecodeString(d)
				if err != nil {
					b = []byte(d)
				}
				sum := sha256.Sum256(b)
				h := hex.EncodeToString(sum[:])
				add(memBlob(h, b))
				x["data"] = ""
				x["uri"] = contract.BlobURIScheme + h
				changed = true
			}
		}
		for _, e := range x {
			changed = offloadImages(e, add) || changed
		}
	case []any:
		for _, e := range x {
			changed = offloadImages(e, add) || changed
		}
	}
	return changed
}

func memBlob(sha string, b []byte) contract.BlobSource {
	return contract.BlobSource{SHA256: sha, Size: int64(len(b)), Open: func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(b)), nil
	}}
}

// walkStrings replaces every string value (not object keys) in place.
func walkStrings(v any, fn func(string) string) any {
	switch x := v.(type) {
	case string:
		return fn(x)
	case map[string]any:
		for k, e := range x {
			x[k] = walkStrings(e, fn)
		}
	case []any:
		for i, e := range x {
			x[i] = walkStrings(e, fn)
		}
	}
	return v
}

// cutUTF8 cuts s to at most n bytes on a UTF-8 boundary.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// truncateData keeps the full data as a blob, cuts every text field to EventTextPreviewBytes on a
// UTF-8 boundary and sets data.truncated (stream.md §8.7). When many fields keep it above the cap,
// the preview shrinks; as a last resort only the update's scalar fields stay.
func truncateData(data map[string]any, full []byte) ([]byte, contract.BlobSource, error) {
	sum := sha256.Sum256(full)
	blob := memBlob(hex.EncodeToString(sum[:]), full)
	data["truncated"] = contract.Truncation{OriginalBytes: int64(len(full)),
		Ref: contract.BlobRef{SHA256: blob.SHA256, Size: blob.Size, ContentType: "application/json"}}
	upd, _ := data["update"].(map[string]any)
	for preview := contract.EventTextPreviewBytes; ; preview /= 2 {
		walkStrings(upd, func(v string) string { return cutUTF8(v, preview) })
		raw, err := contract.Marshal(data)
		if err != nil {
			return nil, blob, err
		}
		if len(raw) <= contract.EventPayloadMaxBytes {
			return raw, blob, nil
		}
		if preview <= 256 {
			break
		}
	}
	slim := map[string]any{}
	for k, v := range upd {
		switch v.(type) {
		case string, json.Number, bool, nil:
			slim[k] = v
		}
	}
	data["update"] = slim
	raw, err := contract.Marshal(data)
	return raw, blob, err
}
