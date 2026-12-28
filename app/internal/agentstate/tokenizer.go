package agentstate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Path tokens (state.md §15). The Tokenizer is pure after construction and safe for concurrent use.

const (
	tokenPrefix    = "@@LF_"
	secretTokenPre = "@@LF_SECRET:"
	spaceTokenPre  = "@@LF_SPACE:"
	// fileURL: a path right after it is percent-encoded (state.md §15.2).
	fileURL = "file://"
	// minSecretLen keeps short values (flags, regions) from being replaced everywhere.
	minSecretLen = 8
	// minEnvSecretLen applies to credential-variable values that no detector recognizes.
	minEnvSecretLen = 16
	// maxPathLen is more than any system lets a path have.
	maxPathLen = 4 << 10
)

type prefixEntry struct {
	path  string
	url   string // path as it stands after file://
	token string
	rank  int // tie-break among equal lengths: spaces, config dir, tmp, home
}

// pcPaths is the table of a PC, which the folders of its sessions add to while others read it.
type pcPaths struct {
	now   atomic.Pointer[windowsPaths]
	grows sync.Mutex
}

// Tokenizer implements contract.Tokenizer for one device's PathProfile and secrets.
type Tokenizer struct {
	profile  contract.PathProfile
	prefixes []prefixEntry     // longest first
	paths    map[string]string // token → configured path
	win      *pcPaths          // a PC's table, in place of prefixes (D-858); nil elsewhere
	secrets  map[string]string // token → secret value
	search   *strings.Replacer // every secret value to its token, a longer one first
	sorted   []string          // the secret values, for OpenSecret
	longest  int               // the length of the longest one
}

var _ contract.Tokenizer = (*Tokenizer)(nil)

// NewTokenizer builds the prefix table of profile (configured paths, their realpaths and on macOS the
// /tmp and /private/tmp variants of the temp root). secrets are the device's own secret values (device
// token, agent credential, credential variables, see CredentialEnvSecrets); values shorter than 8
// bytes are ignored.
func NewTokenizer(profile contract.PathProfile, secrets ...string) (*Tokenizer, error) {
	t := &Tokenizer{profile: profile, paths: map[string]string{}, secrets: map[string]string{}}
	add := func(p, token string, rank int, variants bool) error {
		if p == "" || runtime.GOOS == "windows" { // newWindowsPaths has the table of a PC
			return nil
		}
		if !filepath.IsAbs(p) {
			return contract.Errorf(contract.CodeInvalidRequest, "path profile: %s is not absolute: %q", token, p)
		}
		p = filepath.Clean(p)
		if p == "/" {
			return contract.Errorf(contract.CodeInvalidRequest, "path profile: %s is the root directory", token)
		}
		t.paths[token] = p
		cands := []string{p}
		if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
			cands = append(cands, real)
		}
		if variants && runtime.GOOS == "darwin" {
			for _, c := range append([]string(nil), cands...) {
				switch {
				case strings.HasPrefix(c, "/private/tmp/"):
					cands = append(cands, strings.TrimPrefix(c, "/private"))
				case strings.HasPrefix(c, "/tmp/"):
					cands = append(cands, "/private"+c)
				}
			}
		}
		for _, c := range cands {
			for _, c := range []string{c, norm.NFC.String(c), norm.NFD.String(c)} { // a disk can have the name in the other form
				t.prefixes = append(t.prefixes, prefixEntry{path: c, url: urlPath(c), token: token, rank: rank})
			}
		}
		return nil
	}
	ids := make([]string, 0, len(profile.Spaces))
	for id := range profile.Spaces {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if strings.Contains(id, "@") || id == "" {
			return nil, contract.Errorf(contract.CodeInvalidRequest, "path profile: invalid space id %q", id)
		}
		if err := add(profile.Spaces[id], contract.PathTokenSpace(id), 0, false); err != nil {
			return nil, err
		}
	}
	for _, e := range []struct {
		p, token string
		rank     int
		variants bool
	}{
		{profile.ClaudeConfigDir, contract.PathTokenClaudeConfig, 1, false},
		{profile.TmpRoot, contract.PathTokenTmp, 2, true},
		{profile.Home, contract.PathTokenHome, 3, false},
	} {
		if err := add(e.p, e.token, e.rank, e.variants); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(t.prefixes, func(i, j int) bool {
		a, b := t.prefixes[i], t.prefixes[j]
		if len(a.path) != len(b.path) {
			return len(a.path) > len(b.path)
		}
		return a.rank < b.rank
	})
	seen := map[string]bool{}
	uniq := t.prefixes[:0]
	for _, p := range t.prefixes {
		if !seen[p.path] {
			seen[p.path] = true
			uniq = append(uniq, p)
		}
	}
	t.prefixes = uniq
	if runtime.GOOS == "windows" {
		win, paths, err := newWindowsPaths(profile, otherSpellings)
		if err != nil {
			return nil, err
		}
		t.paths, t.win = paths, &pcPaths{}
		t.win.now.Store(win)
	}
	secrets = slices.DeleteFunc(slices.Clone(secrets), func(s string) bool { return len(s) < minSecretLen })
	slices.SortStableFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, 2*len(secrets))
	for _, s := range secrets {
		tok := SecretToken(s)
		if _, dup := t.secrets[tok]; !dup {
			t.secrets[tok] = s
			pairs = append(pairs, s, tok)
			t.sorted = append(t.sorted, s)
			t.longest = max(t.longest, len(s))
		}
	}
	slices.Sort(t.sorted)
	t.search = strings.NewReplacer(pairs...) // one search, however many there are
	return t, nil
}

// SecretToken is @@LF_SECRET:<first 8 hex of sha256(value)>@@ (state.md §15.1).
func SecretToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return secretTokenPre + hex.EncodeToString(sum[:])[:8] + "@@"
}

// credentialVars are the §14.1 credential variable names (AWS_* by prefix).
var credentialVars = map[string]bool{
	"ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true, "CLAUDE_CODE_OAUTH_TOKEN": true,
	"CLAUDE_CODE_OAUTH_REFRESH_TOKEN": true, "CLAUDE_CODE_USE_BEDROCK": true, "CLAUDE_CODE_USE_VERTEX": true,
	"CLAUDE_CODE_USE_FOUNDRY": true, "GOOGLE_APPLICATION_CREDENTIALS": true, "ANTHROPIC_PROFILE": true,
	"ANTHROPIC_FEDERATION_RULE_ID": true, "ANTHROPIC_ORGANIZATION_ID": true,
}

// IsCredentialVar reports whether name is a credential variable of state.md §14.1.
func IsCredentialVar(name string) bool {
	name = strings.ToUpper(name) // Windows looks a variable up in any case, and the settings of a PC go to every device
	return credentialVars[name] || strings.HasPrefix(name, "AWS_")
}

// CredentialEnvSecrets returns the values of credential variables in env (KEY=value pairs) that look
// like secrets: a detector matches or the value is at least 16 bytes long (flags such as
// CLAUDE_CODE_USE_BEDROCK=1 and regions are not secrets). A key of any agent is one in the sessions of all of them: each
// can print what is in the environment of its commands.
func CredentialEnvSecrets(env []string) []string {
	var out []string
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !IsCredentialVar(k) && !contract.HoldsAgentCredential(k) && !contract.HoldsAgentCredential(strings.ToUpper(k)) {
			continue
		}
		if DetectSecret(v) != "" || len(v) >= minEnvSecretLen {
			out = append(out, v)
		}
	}
	return out
}

// Profile returns the profile the tokenizer was built from.
func (t *Tokenizer) Profile() contract.PathProfile { return t.profile }

// urlPath is p, which begins with a slash, as it stands in a file:// address (state.md §15.2). A PC has inAddress.
func urlPath(p string) string {
	var b strings.Builder
	for i := range len(p) {
		if c := p[i]; c <= ' ' || c > '~' || strings.IndexByte("\"#%<>?\\`{}", c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// knownToken returns the length of the token at s[0:] that this device would detokenize, or 0. inURL: it stands right
// after file://.
func (t *Tokenizer) knownToken(s string, inURL bool) (int, string) {
	if !strings.HasPrefix(s, tokenPrefix) {
		return 0, ""
	}
	end := strings.Index(s[len(tokenPrefix):], "@@")
	if end < 0 {
		return 0, ""
	}
	tok := s[:len(tokenPrefix)+end+2]
	switch {
	case tok == contract.PathTokenEscape:
		return len(tok), tokenPrefix
	case strings.HasPrefix(tok, secretTokenPre):
		if v, ok := t.secrets[tok]; ok {
			return len(tok), v
		}
	default:
		if p, ok := t.paths[tok]; ok {
			if inURL {
				p = urlPath(p)
			}
			return len(tok), p
		}
	}
	return 0, ""
}

// escape replaces every "@@LF_" with "@@LF_ESC@@" (state.md §15.2 step 1), also where it starts a
// token this device does not know: text never chooses where another device restores its secrets
// or paths. Stored bytes this device did not change are carried as they are (the transcript mirror).
func (t *Tokenizer) escape(s string) string {
	return strings.ReplaceAll(s, tokenPrefix, contract.PathTokenEscape)
}

func isPathChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '.' || c == '_' || c == '~' || c == '+' || c == '@' || c == '%' || c == '-'
}

// replacePaths is step 2 of tokenize: left to right, longest prefix at a path boundary.
func (t *Tokenizer) replacePaths(s string) string {
	if t.win != nil {
		return t.win.now.Load().tokenize(s)
	}
	if len(t.prefixes) == 0 {
		return s
	}
	var b *strings.Builder
	last := 0
	for i := strings.IndexByte(s, '/'); i >= 0 && i < len(s); {
		matched := 0
		if i == 0 || !isPathChar(s[i-1]) {
			inURL := strings.HasSuffix(s[:i], fileURL)
			for _, p := range t.prefixes {
				from := p.path
				if inURL {
					from = p.url
				}
				n := len(from)
				if strings.HasPrefix(s[i:], from) && (i+n == len(s) || s[i+n] == '/' || !isPathChar(s[i+n])) {
					if b == nil {
						b = &strings.Builder{}
						b.Grow(len(s))
					}
					b.WriteString(s[last:i])
					b.WriteString(p.token)
					last, matched = i+n, n
					break
				}
			}
		}
		next := i + 1
		if matched > 0 {
			next = i + matched
		}
		j := strings.IndexByte(s[next:], '/')
		if j < 0 {
			break
		}
		i = next + j
	}
	if b == nil {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// loginToken has the form of the tokens in Claude Code's own login (sk-ant-oat01-, sk-ant-ort01-). No device knows
// the values: Lunafold never opens that file. A real one has more than twice as many characters as this asks for.
var loginToken = regexp.MustCompile(`sk-ant-o[ar]t[0-9]{2}-[A-Za-z0-9_-]{40,}`)

// replaceSecrets replaces the device's own secrets, and what has the form of a Claude login, which no device restores.
func (t *Tokenizer) replaceSecrets(s string) string {
	s = t.search.Replace(s)
	if !strings.Contains(s, "sk-ant-o") {
		return s
	}
	return loginToken.ReplaceAllStringFunc(s, SecretToken)
}

// TokenizeString is the state.md §15.2 tokenize: escape, then path prefixes.
func (t *Tokenizer) TokenizeString(s string) string { return t.replacePaths(t.escape(s)) }

// tokenizeSecretString also replaces secrets (the files of a session), but not in the path of a file or folder of a space:
// the names of those are in the store as they are, and by its folder an agent finds a session.
func (t *Tokenizer) tokenizeSecretString(s string) string {
	s = t.escape(s)
	if len(s) > 2 && len(s) < maxPathLen && (s[0] == '/' || s[1] == ':') {
		// The token takes the space out of a folder such as C:\Users\John Smith.
		if p := t.replacePaths(s); strings.HasPrefix(p, spaceTokenPre) && !strings.ContainsAny(p, " \t\r\n\"'`=?&;|<>$") {
			return p
		}
	}
	return t.replacePaths(t.replaceSecrets(s))
}

// AddFolder makes the folder of a session known as the person typed it (D-858), on a PC only. It comes before the first
// line of the session is read, and at the start for every session that is known: a table that grows reads older text anew.
func (t *Tokenizer) AddFolder(cwd string) {
	if t.win == nil {
		return
	}
	t.win.grows.Lock()
	defer t.win.grows.Unlock()
	t.win.now.Store(t.win.now.Load().withFolder(cwd, canonicalPath))
}

// DetokenizeString maps known tokens back to this device's configured paths and secrets; unknown
// tokens stay as they are. On a PC a path gets \, as in a session: it is an event's, a folder's or a link's.
func (t *Tokenizer) DetokenizeString(s string) string { return t.detokenize(s, "sessions/", true) }

func (t *Tokenizer) detokenize(s, logicalPath string, paths bool) string {
	i := strings.Index(s, tokenPrefix)
	if i < 0 {
		return s
	}
	style := windowsPathStyle(logicalPath, s)
	var b strings.Builder
	b.Grow(len(s) + 32)
	for i >= 0 {
		b.WriteString(s[:i])
		s = s[i:]
		if n, repl := t.knownToken(s, strings.HasSuffix(b.String(), fileURL)); n > 0 && (paths || t.paths[s[:n]] == "") {
			if t.win != nil && t.paths[s[:n]] != "" {
				var used int
				repl, used = t.win.now.Load().write(s[:n], b.String(), s[n:], style)
				n += used
			}
			b.WriteString(repl)
			s = s[n:]
		} else {
			b.WriteString(tokenPrefix)
			s = s[len(tokenPrefix):]
		}
		i = strings.Index(s, tokenPrefix)
	}
	b.WriteString(s)
	return b.String()
}

// fileMode is how a logical file is rewritten.
type fileMode int

const (
	modeBinary     fileMode = iota // untouched
	modeJSONL                      // line-wise JSON, path tokens
	modeJSON                       // one JSON value, path tokens
	modeText                       // string transform, path tokens
	modeSecretText                 // secretsOnly: escape and secrets, byte by byte
)

// secretsOnly reports whether a file gets secret tokens and no path tokens: a tool result, what the agent keeps for every
// session, its memory, plans and tasks, and the owner's own words to it (state.md §13.2, §15.1).
func secretsOnly(logicalPath string) bool {
	switch first, _, _ := strings.Cut(logicalPath, "/"); first {
	case "memory", "agent-memory", "plans", "tasks":
		return true
	}
	// Of the files of the config folder itself only the agent's instructions are Markdown.
	return path.Dir(logicalPath) == "config" && path.Ext(logicalPath) == ".md" || IsToolResult(logicalPath)
}

// IsToolResult reports whether logicalPath is under sessions/<sid>/dir/tool-results/.
func IsToolResult(logicalPath string) bool {
	segs := strings.SplitN(logicalPath, "/", 5)
	return len(segs) == 5 && segs[0] == "sessions" && segs[2] == "dir" && segs[3] == "tool-results"
}

func modeOf(logicalPath string, data []byte) fileMode {
	if secretsOnly(logicalPath) {
		return modeSecretText
	}
	switch path.Ext(logicalPath) {
	case ".jsonl":
		return modeJSONL
	case ".json":
		return modeJSON
	}
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		return modeText
	}
	return modeBinary
}

// TokenizeFile rewrites a logical file (state.md §15.3): JSONL line by line, JSON token by token,
// other text as one string; what a session or the agent wrote also gets the device's secret tokens.
func (t *Tokenizer) TokenizeFile(logicalPath string, data []byte) ([]byte, error) {
	fn := t.TokenizeString
	if strings.HasPrefix(logicalPath, "sessions/") {
		fn = t.tokenizeSecretString
	}
	return t.rewrite(logicalPath, data, fn, t.writer(logicalPath), func(s string) string { return t.replaceSecrets(t.escape(s)) })
}

// DetokenizeFile is the inverse of TokenizeFile on the same device.
func (t *Tokenizer) DetokenizeFile(logicalPath string, data []byte) ([]byte, error) {
	return t.rewrite(logicalPath, data, t.writer(logicalPath), nil, func(s string) string { return t.detokenize(s, logicalPath, false) })
}

// writer is how this device writes a text of the file.
func (t *Tokenizer) writer(logicalPath string) func(string) string {
	return func(s string) string { return t.detokenize(s, logicalPath, true) }
}

// jsonValue rewrites one JSON value. back is the way back of what is stored, nil for what is written here: a PC needs it for
// two keys that would become the same.
func (t *Tokenizer) jsonValue(data []byte, fn, back func(string) string) []byte {
	var out []byte
	switch {
	case t.win == nil:
		out, _ = transformJSON(data, fn)
	case back == nil:
		out, _ = transformJSON(rewindPaths(data, `\`), fn)
	default:
		out, _ = transformJSONKeys(rewindPaths(data, "/"), fn, back)
	}
	return out
}

func (t *Tokenizer) rewrite(logicalPath string, data []byte, fn, back, secretText func(string) string) ([]byte, error) {
	switch modeOf(logicalPath, data) {
	case modeJSONL:
		return eachLine(data, func(line []byte) []byte { return t.jsonValue(line, fn, back) }), nil
	case modeJSON:
		return t.jsonValue(data, fn, back), nil
	case modeText:
		if s := string(data); fn(s) != s {
			return []byte(fn(s)), nil
		}
		return data, nil
	case modeSecretText:
		s := string(data)
		if out := secretText(s); out != s {
			return []byte(out), nil
		}
		return data, nil
	case modeBinary:
		return data, nil
	}
	return nil, fmt.Errorf("agentstate: unknown file mode for %s", logicalPath)
}

// TokenizeLine rewrites one transcript line (without its newline) like TokenizeFile does for
// sessions/<sid>/transcript.jsonl.
func (t *Tokenizer) TokenizeLine(line []byte) []byte {
	return t.jsonValue(line, t.tokenizeSecretString, t.DetokenizeString)
}

// RedactOwnSecrets replaces exact occurrences of the device's secrets in event text (stream.md §8.7).
func (t *Tokenizer) RedactOwnSecrets(s string) string { return t.replaceSecrets(s) }

// OpenSecret is how many bytes at the end of s could be the beginning of one of the device's secrets, for text that comes in
// pieces (stream.md §8.6).
func (t *Tokenizer) OpenSecret(s string) int {
	for i := max(0, len(s)-t.longest+1); i < len(s); i++ {
		if j, _ := slices.BinarySearch(t.sorted, s[i:]); j < len(t.sorted) && strings.HasPrefix(t.sorted[j], s[i:]) {
			return len(s) - i
		}
	}
	return 0
}
