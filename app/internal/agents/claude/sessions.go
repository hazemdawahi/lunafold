package claude

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

// TranscriptNameRe matches transcript file names (state.md §13.2).
var TranscriptNameRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.jsonl$`)

// SessionIDRe matches session ids (lowercase UUIDs).
var SessionIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// titleMaxRunes is the first-prompt fallback title length (agents.md §3.5).
const titleMaxRunes = 80

// transcriptMeta is what one streaming pass over a transcript learns; it is extended on appends.
type transcriptMeta struct {
	size, mtimeNs int64
	tailHash      string
	createdAt     int64
	firstPrompt   string
	start, cwd    string   // the first one, the folder the session was started in, and the last one
	cwdLine       [2]int64 // offset, length of the last line with a cwd
	customTitle   string
	aiTitle       string
	handed        bool // it began with a handover (agent-profiles.md §7)
	entrypoint    string
	// mode is the permission mode of the last prompt.
	mode string
	// neverSynced are sha256(path)[0:16] of never-synced files named by file-history records.
	neverSynced map[string]bool
	// historyPaths are the absolute or cwd-relative paths of file-history records, each with a NUL and the hash in its
	// backup's name, deduplicated.
	historyPaths map[string]bool
}

var (
	keyCwd       = []byte(`"cwd":"`)
	keyTimestamp = []byte(`"timestamp":"`)
	keyHistory   = []byte(`"file-history-`)
)

// scanTranscript reads the transcript at p, reusing prev when the file only grew.
func (a *Adapter) scanTranscript(p string) (*transcriptMeta, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	prev := a.meta[p]
	a.mu.Unlock()
	if prev != nil && prev.size == st.Size() && prev.mtimeNs == st.ModTime().UnixNano() {
		return prev, nil
	}
	m := &transcriptMeta{neverSynced: map[string]bool{}, historyPaths: map[string]bool{}}
	from := int64(0)
	if prev != nil && st.Size() >= prev.size && prev.size > 0 {
		if h, err := TailHash(f, prev.size); err == nil && h == prev.tailHash {
			cp := *prev
			cp.neverSynced, cp.historyPaths = clone(prev.neverSynced), clone(prev.historyPaths)
			m, from = &cp, prev.size
		}
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, from, st.Size()-from), 256*1024)
	off := from
	end := from
	for {
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// a long line: gather it fully (no line limit)
			full := append([]byte(nil), line...)
			for errors.Is(err, bufio.ErrBufferFull) {
				line, err = r.ReadSlice('\n')
				full = append(full, line...)
			}
			line = full
		}
		if len(line) > 0 && line[len(line)-1] == '\n' {
			m.observe(line[:len(line)-1], off)
			off += int64(len(line))
			end = off
		}
		if err != nil {
			break
		}
	}
	if m.cwdLine[1] > 0 {
		buf := make([]byte, m.cwdLine[1])
		if _, err := f.ReadAt(buf, m.cwdLine[0]); err == nil {
			var rec struct {
				Cwd string `json:"cwd"`
			}
			if json.Unmarshal(buf, &rec) == nil && rec.Cwd != "" {
				m.cwd = rec.Cwd
			}
		}
	}
	m.size, m.mtimeNs = end, st.ModTime().UnixNano()
	if end != st.Size() {
		m.mtimeNs = 0 // an incomplete last line: rescan from end next time
	}
	if m.tailHash, err = TailHash(f, end); err != nil {
		return nil, err
	}
	m.collectNeverSynced()
	a.mu.Lock()
	a.meta[p] = m
	a.mu.Unlock()
	return m, nil
}

func clone(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// observe looks at one complete line; only lines that can matter are decoded.
func (m *transcriptMeta) observe(line []byte, off int64) {
	hasCwd := bytes.Contains(line, keyCwd) && !bytes.Contains(line, []byte(`"isSidechain":true`))
	if hasCwd {
		m.cwdLine = [2]int64{off, int64(len(line))}
	}
	needStart := hasCwd && m.start == ""
	needTS := m.createdAt == 0 && bytes.Contains(line, keyTimestamp)
	needPrompt := m.firstPrompt == "" && bytes.Contains(line, []byte(`"type":"user"`))
	isTitle := bytes.Contains(line, []byte(`"type":"custom-title"`)) || bytes.Contains(line, []byte(`"type":"ai-title"`))
	isHistory := bytes.Contains(line, keyHistory)
	needEntry := m.entrypoint == "" && bytes.Contains(line, []byte(`"entrypoint":"`))
	hasMode := bytes.Contains(line, []byte(`"permissionMode":"`))
	if !needStart && !needTS && !needPrompt && !isTitle && !isHistory && !needEntry && !hasMode {
		return
	}
	var rec record
	if json.Unmarshal(line, &rec) != nil {
		return
	}
	if needStart {
		m.start = rec.Cwd
	}
	if needTS {
		if ts := parseTS(rec.Timestamp); ts > 0 {
			m.createdAt = ts
		}
	}
	if needEntry && rec.Entrypoint != "" {
		m.entrypoint = rec.Entrypoint
	}
	if mode := rawString(rec.PermissionMode); hasMode && mode != "" && rec.Type == "user" && !rec.IsSidechain {
		m.mode = mode
	}
	switch rec.Type {
	case "custom-title":
		if rec.CustomTitle != "" {
			m.customTitle = rec.CustomTitle
		}
	case "ai-title":
		if rec.AITitle != "" && !m.handed {
			m.aiTitle = rec.AITitle
		}
	case "user":
		if needPrompt && !rec.IsSidechain && !rec.IsMeta && !rec.IsCompactSummary {
			text := promptText(rec.Message)
			if handover.Starts(text) { // another agent had the conversation before: neither its text nor a title made of it counts
				m.handed, m.aiTitle = true, ""
				if text = strings.TrimSpace(handover.Behind(allText(rec.Message))); text == handover.GoOn {
					text = ""
				}
			}
			if text != "" && !isInterruptText(text) {
				m.firstPrompt = cutRunes(text, titleMaxRunes)
			}
		}
	case "file-history-snapshot":
		for p, b := range rec.Snapshot.TrackedFileBackups {
			m.history(p, b)
		}
	case "file-history-delta":
		if rec.TrackingPath != "" {
			m.history(rec.TrackingPath, rec.Backup)
		}
	}
}

// history keeps a path of a file-history record. The hash in its backup's name is of the letters that a tool typed the
// path with, which on Windows need not be those of the record.
func (m *transcriptMeta) history(path string, backup json.RawMessage) {
	var b struct {
		Name string `json:"backupFileName"`
	}
	_ = json.Unmarshal(backup, &b)
	hash, _, _ := strings.Cut(b.Name, "@")
	m.historyPaths[path+"\x00"+hash] = true
}

// collectNeverSynced hashes the never-synced paths named by file-history records (state.md §13.2).
func (m *transcriptMeta) collectNeverSynced() {
	for known := range m.historyPaths {
		p, hash, _ := strings.Cut(known, "\x00")
		abs := p
		if !filepath.IsAbs(abs) && m.cwd != "" {
			abs = filepath.Join(m.cwd, p)
		}
		if contract.IsNeverSyncedHere(strings.TrimPrefix(filepath.ToSlash(abs), "/")) {
			m.neverSynced[BackupHash(abs)] = true
			if hash != "" {
				m.neverSynced[hash] = true
			}
		}
	}
}

// BackupHash is sha256(absolute path)[0:16], the prefix of file-history backup names.
func BackupHash(abs string) string {
	sum := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(sum[:])[:16]
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

func parseTS(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// title is custom-title > ai-title > first prompt (agents.md §3.5; the Lunafold title is the router's).
func (m *transcriptMeta) title() string {
	switch {
	case m.customTitle != "":
		return m.customTitle
	case m.aiTitle != "":
		return m.aiTitle
	}
	return m.firstPrompt
}

// allText is the text of all blocks of a message: a handover is one, with the owner's words in the next.
func allText(message json.RawMessage) string {
	m, _ := decodeMessage(message)
	var b strings.Builder
	for _, bl := range blocks(m.Content) {
		if bl.Type == "text" {
			b.WriteString(bl.Text)
		}
	}
	return b.String()
}

// transcriptPaths lists <cfg>/projects/*/<uuid>.jsonl.
func (a *Adapter) transcriptPaths(sessionID string) ([]string, error) {
	root := filepath.Join(a.opts.ConfigDir, "projects")
	dirs, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "read %s: %v", root, err)
	}
	var out []string
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if sessionID != "" {
			p := filepath.Join(root, d.Name(), sessionID+".jsonl")
			if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() {
				out = append(out, p)
			}
			continue
		}
		ents, err := os.ReadDir(filepath.Join(root, d.Name()))
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.Type().IsRegular() && TranscriptNameRe.MatchString(e.Name()) {
				out = append(out, filepath.Join(root, d.Name(), e.Name()))
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListLocal returns the sessions on this device's disk (agents.md §3.1).
func (a *Adapter) ListLocal(ctx context.Context) ([]contract.LocalSession, error) {
	paths, err := a.transcriptPaths("")
	if err != nil {
		return nil, err
	}
	out := make([]contract.LocalSession, 0, len(paths))
	for _, p := range paths {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		ls, err := a.localSession(p)
		if err != nil {
			continue // vanished or unreadable: not a session right now
		}
		out = append(out, ls)
	}
	return out, nil
}

func (a *Adapter) localSession(p string) (contract.LocalSession, error) {
	m, err := a.scanTranscript(p)
	if err != nil {
		return contract.LocalSession{}, err
	}
	st, err := os.Stat(p)
	if err != nil {
		return contract.LocalSession{}, err
	}
	sid := strings.TrimSuffix(filepath.Base(p), ".jsonl")
	files := a.sessionFiles(p, sid, m.cwd)
	size := st.Size()
	for _, dir := range []string{files.SessionDir, files.FileHistoryDir, files.UploadsDir, files.ScratchpadDir} {
		size += dirSize(dir)
	}
	return contract.LocalSession{SessionID: sid, CwdAbs: m.cwd, StartAbs: m.start, TranscriptPath: p, CreatedAt: m.createdAt,
		UpdatedAt: st.ModTime().UnixMilli(), Title: m.title(), StateBytes: size}, nil
}

// SessionMeta is the cached transcript scan of a session (title sources, entrypoint, permission mode).
type SessionMeta struct {
	Cwd, Entrypoint, CustomTitle, AITitle, FirstPrompt string
	CreatedAt                                          int64
	Mode                                               string
}

// Meta scans (or reuses the scan of) a session's transcript.
func (a *Adapter) Meta(ctx context.Context, sessionID string) (SessionMeta, error) {
	files, err := a.Locate(ctx, sessionID)
	if err != nil {
		return SessionMeta{}, err
	}
	m, err := a.scanTranscript(files.Transcript)
	if err != nil {
		return SessionMeta{}, contract.Errorf(contract.CodeNotFound, "transcript: %v", err)
	}
	return SessionMeta{Cwd: m.cwd, Entrypoint: m.entrypoint, CustomTitle: m.customTitle, AITitle: m.aiTitle,
		FirstPrompt: m.firstPrompt, CreatedAt: m.createdAt, Mode: m.mode}, nil
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

func (a *Adapter) sessionFiles(transcript, sid, cwd string) contract.SessionFiles {
	f := contract.SessionFiles{Transcript: transcript,
		SessionDir:     filepath.Join(filepath.Dir(transcript), sid),
		FileHistoryDir: filepath.Join(a.opts.ConfigDir, "file-history", sid),
		UploadsDir:     filepath.Join(a.opts.ConfigDir, "uploads", sid)}
	if cwd != "" {
		f.ScratchpadDir = filepath.Join(a.opts.TmpRoot, a.ProjectDirName(cwd), sid, "scratchpad")
	}
	return f
}

// Locate finds a session's files by scanning for <sid>.jsonl (never by computing enc). With several
// copies the most recently modified wins.
func (a *Adapter) Locate(ctx context.Context, sessionID string) (contract.SessionFiles, error) {
	if !SessionIDRe.MatchString(sessionID) {
		return contract.SessionFiles{}, contract.Errorf(contract.CodeNotFound, "invalid session id %q", sessionID)
	}
	if err := ctxErr(ctx); err != nil {
		return contract.SessionFiles{}, err
	}
	paths, err := a.transcriptPaths(sessionID)
	if err != nil {
		return contract.SessionFiles{}, err
	}
	if len(paths) == 0 {
		return contract.SessionFiles{}, contract.Errorf(contract.CodeNotFound, "no transcript for session %s", sessionID)
	}
	best, bestT := paths[0], int64(-1)
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.ModTime().UnixNano() > bestT {
			best, bestT = p, st.ModTime().UnixNano()
		}
	}
	m, err := a.scanTranscript(best)
	cwd := ""
	if err == nil {
		cwd = m.cwd
	}
	return a.sessionFiles(best, sessionID, cwd), nil
}

// TranscriptCopies lists every <sid>.jsonl under <cfg>/projects (materialization keeps one).
func (a *Adapter) TranscriptCopies(sessionID string) ([]string, error) {
	return a.transcriptPaths(sessionID)
}

// Title is the display title or "" (agents.md §3.5 without the Lunafold title).
func (a *Adapter) Title(ctx context.Context, sessionID string) (string, error) {
	m, err := a.Meta(ctx, sessionID)
	if err != nil {
		return "", err
	}
	switch {
	case m.CustomTitle != "":
		return m.CustomTitle, nil
	case m.AITitle != "":
		return m.AITitle, nil
	}
	return m.FirstPrompt, nil
}
