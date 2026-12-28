package agentstate

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const contractsDir = "../../../contracts"

func readJSONFile(t *testing.T, p string, v any) {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

func TestEncVectors(t *testing.T) {
	var v contract.EncVectors
	readJSONFile(t, filepath.Join(contractsDir, "examples", "state", "EncVectors.json"), &v)
	if len(v.Vectors) < 6 {
		t.Fatalf("expected 6 vectors, got %d", len(v.Vectors))
	}
	for _, vec := range v.Vectors {
		if got := Enc(vec.Input); got != vec.Output {
			t.Errorf("%s: Enc = %q, want %q", vec.Name, got, vec.Output)
		}
		want := vec.LinuxFallback
		if want == "" {
			want = vec.Output
		}
		if got := EncLinuxFallback(vec.Input); got != want {
			t.Errorf("%s: EncLinuxFallback = %q, want %q", vec.Name, got, want)
		}
		if len(Enc(vec.Input)) > 208 {
			t.Errorf("%s: longer than 208", vec.Name)
		}
	}
}

func TestEncInputNFC(t *testing.T) {
	nfd := "/Users/sam/café"
	got := EncInput(nfd)
	if runtime.GOOS == "darwin" && got != "/Users/sam/café" {
		t.Fatalf("EncInput on darwin = %q", got)
	}
	if runtime.GOOS != "darwin" && got != nfd {
		t.Fatalf("EncInput changed input on %s", runtime.GOOS)
	}
}

func testProfile(t *testing.T) contract.PathProfile {
	t.Helper()
	return contract.PathProfile{
		Home:            "/Users/sam",
		Spaces:          map[string]string{"spc_a": "/Users/sam/Projects/app", "spc_b": "/Users/sam/Projects/app-two", "spc_c": "/Users/sam/My café"},
		TmpRoot:         "/private/tmp/claude-501",
		ClaudeConfigDir: "/Users/sam/.claude",
		UID:             501,
	}
}

func newTestTokenizer(t *testing.T, secrets ...string) *Tokenizer {
	t.Helper()
	tok, err := MacTokenizer(testProfile(t), secrets...)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestTokenizeStringRules(t *testing.T) {
	tok := newTestTokenizer(t)
	cases := []struct{ in, want string }{
		{"/Users/sam/Projects/app/src/main.go", "@@LF_SPACE:spc_a@@/src/main.go"},
		{"/Users/sam/Projects/app-two/x", "@@LF_SPACE:spc_b@@/x"},
		{"/Users/sam/Projects/apple", "@@LF_HOME@@/Projects/apple"},
		{"/Users/sam/.claude/projects/x.jsonl", "@@LF_CLAUDE_CONFIG@@/projects/x.jsonl"},
		{"cd /Users/sam && ls", "cd @@LF_HOME@@ && ls"},
		{"x/Users/sam", "x/Users/sam"},
		{"/Users/samuel/x", "/Users/samuel/x"},
		{"/Users/sam.bak", "/Users/sam.bak"},
		{"'/Users/sam'", "'@@LF_HOME@@'"},
		{"/private/tmp/claude-501/abc/scratchpad", "@@LF_TMP@@/abc/scratchpad"},
		{"a@@LF_HOME@@b", "a@@LF_ESC@@HOME@@b"},
		{"@@LF_SPACE:spc_other@@/x", "@@LF_ESC@@SPACE:spc_other@@/x"},
		{"@@LF_SECRET:0123abcd@@", "@@LF_ESC@@SECRET:0123abcd@@"},
		{"@@LF_ESC@@", "@@LF_ESC@@ESC@@"},
		{"no paths here", "no paths here"},
	}
	for _, c := range cases {
		if got := tok.TokenizeString(c.in); got != c.want {
			t.Errorf("TokenizeString(%q) = %q, want %q", c.in, got, c.want)
		}
		if got := tok.DetokenizeString(tok.TokenizeString(c.in)); got != c.in {
			t.Errorf("round trip of %q = %q", c.in, got)
		}
	}
	if runtime.GOOS == "darwin" {
		if got := tok.TokenizeString("/tmp/claude-501/x"); got != "@@LF_TMP@@/x" {
			t.Errorf("tmp variant = %q", got)
		}
		if got := tok.DetokenizeString("@@LF_TMP@@/x"); got != "/private/tmp/claude-501/x" {
			t.Errorf("detokenize uses configured path, got %q", got)
		}
	}
}

func TestTokenizerRejectsBadProfile(t *testing.T) {
	if _, err := NewTokenizer(contract.PathProfile{Home: "relative/home"}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("relative home: %v", err)
	}
	if _, err := NewTokenizer(contract.PathProfile{Home: "/"}); err == nil {
		t.Fatal("root home accepted")
	}
	if _, err := NewTokenizer(contract.PathProfile{Spaces: map[string]string{"a@b": "/x"}}); err == nil {
		t.Fatal("space id with @ accepted")
	}
}

func TestTokenizerRealpath(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	MakeSymlink(t, real, link)
	tok, err := NewTokenizer(contract.PathProfile{Home: link})
	if err != nil {
		t.Fatal(err)
	}
	realResolved, _ := filepath.EvalSymlinks(real)
	if got := tok.TokenizeString(realResolved + "/f"); got != "@@LF_HOME@@/f" {
		t.Fatalf("realpath not tokenized: %q", got)
	}
	if got := tok.DetokenizeString("@@LF_HOME@@/f"); got != filepath.Join(link, "f") {
		t.Fatalf("detokenize = %q, want configured path", got)
	}
}

// A value that is the name of a folder stays in the path of a file there, whatever the folder of the person is called.
func TestAValueInThePathOfASpace(t *testing.T) {
	const own = "other-project"
	for _, home := range []string{"/Users/sam", "/Users/John Smith"} {
		tok, err := MacTokenizer(contract.PathProfile{Home: home, Spaces: map[string]string{"spc_a": home + "/dev"}}, own)
		if err != nil {
			t.Fatal(err)
		}
		if got := tok.tokenizeSecretString(home + "/dev/" + own + "/main.go"); got != "@@LF_SPACE:spc_a@@/"+own+"/main.go" {
			t.Errorf("a path in a space: %q", got)
		}
		for _, s := range []string{"see " + home + "/dev/" + own, home + "/dev/app --realm=" + own, home + "/" + own, own} {
			if got := tok.tokenizeSecretString(s); strings.Contains(got, own) {
				t.Errorf("%q goes out as %q", s, got)
			}
		}
	}
}

// fragments mix paths, tokens, escapes and non-ASCII text for the property tests.
var fragments = []string{
	"file://", "/Users/sam/My%20caf%C3%A9", "/Users/sam/My café",
	"/Users/sam", "/Users/sam/Projects/app", "/Users/sam/Projects/app-two", "/Users/sam/.claude", "/private/tmp/claude-501",
	"/", "x", "-", ".", "@", "@@", "@@LF_", "@@LF_HOME@@", "@@LF_ESC@@", "@@LF_SPACE:spc_a@@", "@@LF_SPACE:zzz@@",
	"@@LF_SECRET:", "@@LF_TMP@@", "LF_", "ESC@@", "é", "😀", " ", "\"", "\\", "\n", "\t", "\x01", "sk-ant-oat01-FAKE",
	"/Users/samuel", "~", "%", "+", "_", "café", " ",
}

func randomString(r *rand.Rand) string {
	var b strings.Builder
	for n := r.Intn(12); n >= 0; n-- {
		b.WriteString(fragments[r.Intn(len(fragments))])
	}
	return b.String()
}

func TestTokenizeRoundTripProperty(t *testing.T) {
	secret := "sk-ant-oat01-FAKE-test-secret-value-0123456789"
	tok := newTestTokenizer(t, secret)
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		s := randomString(r)
		if got := tok.DetokenizeString(tok.TokenizeString(s)); got != s {
			t.Fatalf("string round trip failed:\n in  %q\n tok %q\n out %q", s, tok.TokenizeString(s), got)
		}
		if got := tok.DetokenizeString(tok.tokenizeSecretString(s)); got != s {
			t.Fatalf("secret round trip failed: %q -> %q", s, got)
		}
		if strings.Contains(s, secret) && strings.Contains(tok.tokenizeSecretString(s), secret) {
			t.Fatalf("secret left in %q", s)
		}
	}
}

// jsLine builds a JSONL record the way JSON.stringify writes it.
func jsLine(r *rand.Rand) []byte {
	var b []byte
	b = append(b, '{')
	n := 1 + r.Intn(4)
	for i := 0; i < n; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		b = encodeJSONString(b, randomString(r))
		b = append(b, ':')
		switch r.Intn(4) {
		case 0:
			b = append(b, `[1,-2.5e3,true,null]`...)
		case 1:
			b = append(b, '[')
			b = encodeJSONString(b, randomString(r))
			b = append(b, ']')
		default:
			b = encodeJSONString(b, randomString(r))
		}
	}
	return append(b, '}')
}

func TestTokenizeFileRoundTripProperty(t *testing.T) {
	tok := newTestTokenizer(t, "lfd_FAKEDEVICETOKEN0123456789")
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 2000; i++ {
		var data []byte
		for l := r.Intn(5); l >= 0; l-- {
			data = append(data, jsLine(r)...)
			data = append(data, '\n')
		}
		if r.Intn(3) == 0 {
			data = append(data, `{"partial": "/Users/sam/x`...)
		}
		for _, lp := range []string{"sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/transcript.jsonl", "config/settings.json", "history/history.jsonl"} {
			tk, err := tok.TokenizeFile(lp, data)
			if err != nil {
				t.Fatal(err)
			}
			back, err := tok.DetokenizeFile(lp, tk)
			if err != nil {
				t.Fatal(err)
			}
			if string(back) != string(data) {
				t.Fatalf("%s round trip:\n in  %q\n tok %q\n out %q", lp, data, tk, back)
			}
		}
	}
}

func TestTokenizeFileLossless(t *testing.T) {
	tok := newTestTokenizer(t)
	lines := []string{
		`{"cwd":"/Users/sam/Projects/app","n":1}`,
		`{ "spaced" : "/Users/sam/x" , "num": 1.50e+2 }`,
		`not json /Users/sam`,
		"{\"bad\":\"\xff/Users/sam\"}",
		`{"key/Users/sam":{"/Users/sam/Projects/app/a.go":{"v":1}}}`,
		`{"esc":"\/Users\/sam\/x","u":"é"}`,
		`{"lone":"\ud800 /Users/sam"}`,
		``,
		`{"unchanged":"text","arr":[1,2,{"x":null}]}`,
	}
	data := []byte(strings.Join(lines, "\n") + "\n")
	out, err := tok.TokenizeFile("sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/transcript.jsonl", data)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	want := []string{
		`{"cwd":"@@LF_SPACE:spc_a@@","n":1}`,
		`{ "spaced" : "@@LF_HOME@@/x" , "num": 1.50e+2 }`,
		`not json /Users/sam`,
		"{\"bad\":\"\xff/Users/sam\"}",
		`{"key/Users/sam":{"@@LF_SPACE:spc_a@@/a.go":{"v":1}}}`,
		`{"esc":"@@LF_HOME@@/x","u":"é"}`,
		`{"lone":"\ud800 @@LF_HOME@@"}`,
		``,
		`{"unchanged":"text","arr":[1,2,{"x":null}]}`,
	}
	if len(got) != len(want) {
		t.Fatalf("line count %d, want %d: %q", len(got), len(want), out)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %q want %q", i, got[i], want[i])
		}
	}
}

func TestJSEncoder(t *testing.T) {
	in := "a\"b\\c\b\t\n\f\r\x01\x1f\u007f é😀"
	got := string(encodeJSONString(nil, in))
	want := `"a\"b\\c\b\t\n\f\r\u0001\u001f` + "\u007f é😀" + `"`
	if got != want {
		t.Fatalf("encode = %q, want %q", got, want)
	}
	lone := string(appendWTF8(nil, 0xDABC))
	if got := string(encodeJSONString(nil, lone)); got != `"\udabc"` {
		t.Fatalf("lone surrogate = %q", got)
	}
	if got := decodeJSONString([]byte(`"😀\ud800xA"`), true); got != "😀"+lone[:0]+string(appendWTF8(nil, 0xD800))+"xA" {
		t.Fatalf("decode = %q", got)
	}
	if utf16.IsSurrogate(0xD800) == false {
		t.Fatal("sanity")
	}
}

func TestScanJSONRejects(t *testing.T) {
	for _, s := range []string{`{`, `{"a"}`, `{"a":}`, `[1,]`, `01`, `1.`, `"\x"`, "\"a\x01\"", `{"a":1}x`, `tru`, `-`, `1e`, ``} {
		if _, ok := scanJSON([]byte(s)); ok {
			t.Errorf("scanJSON accepted %q", s)
		}
	}
	for _, s := range []string{`{}`, `[]`, ` {"a":[{},[],"x",-0.5E-3,true,false,null]} `, `"x"`, `0`, "{\"a\":1}\r"} {
		if _, ok := scanJSON([]byte(s)); !ok {
			t.Errorf("scanJSON rejected %q", s)
		}
	}
	deep := strings.Repeat("[", 100000) + strings.Repeat("]", 100000)
	if _, ok := scanJSON([]byte(deep)); !ok {
		t.Error("deep nesting rejected")
	}
}

func TestSecretTokensOnlyInTranscriptsAndToolResults(t *testing.T) {
	secret := "lfd_FAKE0123456789abcdef"
	tok := newTestTokenizer(t, secret, "short")
	line := `{"text":"token lfd_FAKE0123456789abcdef in /Users/sam"}` + "\n"
	tr, _ := tok.TokenizeFile("sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/transcript.jsonl", []byte(line))
	if strings.Contains(string(tr), secret) || !strings.Contains(string(tr), SecretToken(secret)) {
		t.Fatalf("transcript secret not tokenized: %s", tr)
	}
	sub, _ := tok.TokenizeFile("sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/dir/subagents/agent-1.jsonl", []byte(line))
	if strings.Contains(string(sub), secret) {
		t.Fatalf("subagent transcript secret not tokenized: %s", sub)
	}
	res, _ := tok.TokenizeFile("sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/dir/tool-results/r1.txt", []byte("out lfd_FAKE0123456789abcdef /Users/sam @@LF_HOME@@"))
	if string(res) != "out "+SecretToken(secret)+" /Users/sam @@LF_ESC@@HOME@@" {
		t.Fatalf("tool result = %q", res)
	}
	back, _ := tok.DetokenizeFile("sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/dir/tool-results/r1.txt", res)
	if string(back) != "out lfd_FAKE0123456789abcdef /Users/sam @@LF_HOME@@" {
		t.Fatalf("tool result back = %q", back)
	}
	cfg, _ := tok.TokenizeFile("config/settings.json", []byte(`{"x":"lfd_FAKE0123456789abcdef"}`))
	if !strings.Contains(string(cfg), secret) {
		t.Fatalf("config file got a secret token: %s", cfg)
	}
	bin := []byte{0, 1, 2, '/', 'U'}
	if out, _ := tok.TokenizeFile("sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/dir/tool-results/img.png", bin); string(out) != string(bin) {
		t.Fatal("binary tool result changed")
	}
	other := newTestTokenizer(t)
	if got := other.DetokenizeString(SecretToken(secret)); got != SecretToken(secret) {
		t.Fatalf("foreign device restored a secret it does not hold: %q", got)
	}
	if got := tok.TokenizeString("short"); got != "short" {
		t.Fatal("short secret used")
	}
}

// state.md §15.1: what has the form of a Claude login leaves a device only as a secret token, in a transcript, a tool
// result and an event, although no device knows the value; none puts it back. Text that only starts like one stays.
func TestClaudeLoginFormBecomesASecretToken(t *testing.T) {
	access := "sk-ant-oat01-" + strings.Repeat("FAKEaccess_-", 8)
	refresh := "sk-ant-ort01-" + strings.Repeat("FAKErefresh0", 8)
	short := "sk-ant-oat01-FAKE-too-short"
	tok := newTestTokenizer(t)
	said := `cat: {"accessToken":"` + access + `","refreshToken":"` + refresh + `"} and ` + short
	want := `cat: {"accessToken":"` + SecretToken(access) + `","refreshToken":"` + SecretToken(refresh) + `"} and ` + short
	line, err := json.Marshal(map[string]string{"text": said})
	if err != nil {
		t.Fatal(err)
	}
	const session = "sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/"
	for _, name := range []string{"transcript.jsonl", "dir/subagents/agent-1.jsonl"} {
		out, _ := tok.TokenizeFile(session+name, append(line, '\n'))
		var got map[string]string
		if err := json.Unmarshal(out, &got); err != nil || got["text"] != want {
			t.Fatalf("%s = %s (%v)", name, out, err)
		}
		if back, _ := tok.DetokenizeFile(session+name, out); string(back) != string(out) {
			t.Fatalf("%s: a device put a login back: %s", name, back)
		}
	}
	if out, _ := tok.TokenizeFile(session+"dir/tool-results/r1.txt", []byte(said)); string(out) != want {
		t.Fatalf("tool result = %s", out)
	}
	if got := tok.RedactOwnSecrets(said); got != want {
		t.Fatalf("event text = %s", got)
	}
	if got := string(tok.TokenizeLine(line)); strings.Contains(got, access) || strings.Contains(got, refresh) {
		t.Fatalf("transcript line = %s", got)
	}
}

func TestCredentialEnvSecrets(t *testing.T) {
	env := []string{"CLAUDE_CODE_USE_BEDROCK=1", "AWS_REGION=us-east-1", "ANTHROPIC_API_KEY=sk-ant-api03-FAKE",
		"AWS_SECRET_ACCESS_KEY=FAKEFAKEFAKEFAKEFAKEFAKE", "PATH=/usr/bin", "GITHUB_TOKEN=ghp_FAKE",
		"GEMINI_API_KEY=fake-gemini-key-01", "CODEX_API_KEY=short"}
	got := CredentialEnvSecrets(env)
	if strings.Join(got, ",") != "sk-ant-api03-FAKE,FAKEFAKEFAKEFAKEFAKEFAKE,fake-gemini-key-01" {
		t.Fatalf("CredentialEnvSecrets = %v", got)
	}
}

// state.md §13.2, §15.1: the agent's memory, plans and tasks and every tool result, whatever bytes it has, lose this device's
// secrets and nothing else; a session's other files lose the paths too. All come back as they were.
func TestEveryFileOfTheAgentLosesTheSecrets(t *testing.T) {
	const session = "sessions/0b8c3f86-21a7-4a1f-9d52-6c1a0b5f6c11/dir/"
	secret := "s3cret-value-0123"
	tok := newTestTokenizer(t, secret)
	text := `{"at":"/Users/sam/dev","key":"` + secret + `","is":"@@LF_HOME@@"}`
	kept := `{"at":"/Users/sam/dev","key":"` + SecretToken(secret) + `","is":"@@LF_ESC@@HOME@@"}`
	both := `{"at":"@@LF_HOME@@/dev","key":"` + SecretToken(secret) + `","is":"@@LF_ESC@@HOME@@"}`
	for lp, want := range map[string]string{
		"memory/spc_1/_root/MEMORY.md": kept, "agent-memory/reviewer/a.md": kept, "plans/calm-river.md": kept, "tasks/l1/1.json": kept,
		session + "tool-results/r1.txt": kept, session + "tool-results/environ": "\x00\xff" + kept + "\x00",
		session + "subagents/agent-1.meta.json": both, session + "workflows/wf_1.json": both, "config/settings.json": strings.Replace(both, SecretToken(secret), secret, 1),
	} {
		in := strings.Replace(want, kept, text, 1)
		if in == want {
			in = text
		}
		out, err := tok.TokenizeFile(lp, []byte(in))
		if err != nil || string(out) != want {
			t.Errorf("%s: %q, %v; want %q", lp, out, err, want)
		}
		if back, err := tok.DetokenizeFile(lp, out); err != nil || string(back) != in {
			t.Errorf("%s comes back as %q, %v", lp, back, err)
		}
	}
	// A file from before this rule went up as it stood: what looks like a path token in it is the agent's own text.
	if back, _ := tok.DetokenizeFile("memory/spc_1/_root/MEMORY.md", []byte("the token is @@LF_HOME@@")); string(back) != "the token is @@LF_HOME@@" {
		t.Errorf("an older memory comes back as %q", back)
	}
}

// values.md §6.7: one search for all secrets takes the longest one where several begin, and OpenSecret tells how much of an
// end could be the beginning of one.
func TestManySecrets(t *testing.T) {
	secrets := []string{"s3cret-key", "s3cret-key-long", "s3cret-key-longest", "abcabcabd", "short"}
	for i := range 2000 {
		secrets = append(secrets, "value-"+strconv.Itoa(i)+"-of-many")
	}
	tok := newTestTokenizer(t, secrets...)
	for in, secret := range map[string]string{"s3cret-key": "s3cret-key", "s3cret-key-long": "s3cret-key-long", "s3cret-key-longest": "s3cret-key-longest",
		"value-1-of-many": "value-1-of-many", "value-1999-of-many": "value-1999-of-many", "abcabcabcabd": "abcabcabd"} {
		want := strings.TrimSuffix(in, secret) + SecretToken(secret)
		if got := tok.RedactOwnSecrets("(" + in + ")"); got != "("+want+")" {
			t.Errorf("%s became %s, want %s", in, got, want)
		}
	}
	if in := "short s3cret-ke value-2000-of-many"; tok.RedactOwnSecrets(in) != in {
		t.Errorf("replaced what is no secret: %s", tok.RedactOwnSecrets(in))
	}
	for in, want := range map[string]string{"": "", "nothing": "", "it is s": "s", "it is s3cret-key-lon": "s3cret-key-lon", "abcabcab": "abcabcab",
		"abcabcabc": "abcabc", "s3cret-key-longest": "", "value-19": "value-19", "sho": ""} {
		if got := tok.OpenSecret(in); got != len(want) {
			t.Errorf("%q: %d bytes are open, want %q", in, got, want)
		}
	}
	if none := newTestTokenizer(t); none.OpenSecret("s3cret") != 0 || none.RedactOwnSecrets("s3cret-key") != "s3cret-key" {
		t.Error("a device without secrets replaces something")
	}
}
