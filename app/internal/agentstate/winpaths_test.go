package agentstate

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// pathVectors is testdata/windows/paths.json.
type pathVectors struct {
	Profiles map[string]contract.PathProfile `json:"profiles"`
	Rows     []struct {
		Name, Profile, File, Device, Stored, Written, Guess string
	} `json:"rows"`
}

func loadPathVectors(t testing.TB) pathVectors {
	t.Helper()
	var v pathVectors
	data, err := os.ReadFile("testdata/windows/paths.json")
	if err == nil {
		err = json.Unmarshal(data, &v)
	}
	if err != nil || len(v.Rows) == 0 {
		t.Fatal("testdata/windows/paths.json: ", err)
	}
	return v
}

// pcTokenizer is a Tokenizer of a PC, put together as NewTokenizer will do it there.
type pcTokenizer struct {
	*Tokenizer
	win *windowsPaths
}

func newPC(t testing.TB, profile contract.PathProfile) pcTokenizer {
	t.Helper()
	win, paths, err := newWindowsPaths(profile, func(p string) []string {
		if strings.EqualFold(p, `C:\Users\John Smith`) { // the short name on a real disk
			return []string{`C:\Users\JOHNSM~1`, `C:\Users\John Smith`}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return pcTokenizer{&Tokenizer{profile: profile, paths: paths, search: strings.NewReplacer()}, win}
}

func (pc pcTokenizer) tokenizePC(s string) string { return pc.win.tokenize(pc.escape(s)) }

// writePC is Tokenizer.detokenize with write in it.
func (pc pcTokenizer) writePC(s string, style pathStyle) string {
	var b strings.Builder
	for {
		i := strings.Index(s, tokenPrefix)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		s = s[i:]
		n, text := pc.knownToken(s, false)
		switch {
		case n == 0:
			n, text = len(tokenPrefix), tokenPrefix
		case pc.paths[s[:n]] != "":
			var used int
			text, used = pc.win.write(s[:n], b.String(), s[n:], style)
			n += used
		}
		b.WriteString(text)
		s = s[n:]
	}
}

// storeLine and writeLine do with a line of a transcript what TokenizeLine and DetokenizeFile will do on a PC.
func (pc pcTokenizer) storeLine(t testing.TB, line string) string {
	t.Helper()
	out, ok := transformJSONKeys(rewindPaths([]byte(line), "/"), pc.tokenizePC, pc.typed)
	if !ok {
		t.Fatalf("no JSON: %s", line)
	}
	return string(out)
}

func (pc pcTokenizer) writeLine(t testing.TB, line string) string {
	t.Helper()
	out, ok := transformJSON(rewindPaths([]byte(line), `\`), pc.typed)
	if !ok {
		t.Fatalf("no JSON: %s", line)
	}
	return string(out)
}

func (pc pcTokenizer) typed(s string) string { return pc.writePC(s, withBackslash) }

// posixTokenizer is the Tokenizer of a Mac or a server, on every system that runs the test.
func posixTokenizer(profile contract.PathProfile) *Tokenizer {
	tok := &Tokenizer{profile: profile, paths: map[string]string{}, search: strings.NewReplacer()}
	add := func(token, p string) {
		tok.paths[token] = p
		tok.prefixes = append(tok.prefixes, prefixEntry{path: p, url: urlPath(p), token: token})
	}
	for id, p := range profile.Spaces {
		add(contract.PathTokenSpace(id), p)
	}
	add(contract.PathTokenClaudeConfig, profile.ClaudeConfigDir)
	add(contract.PathTokenTmp, profile.TmpRoot)
	add(contract.PathTokenHome, profile.Home)
	sort.Slice(tok.prefixes, func(i, j int) bool { return len(tok.prefixes[i].path) > len(tok.prefixes[j].path) })
	return tok
}

var (
	serverProfile = contract.PathProfile{Home: "/home/luna", Spaces: map[string]string{"spc_A": "/work/dev"},
		TmpRoot: "/tmp/claude-1000", ClaudeConfigDir: "/home/luna/.claude", UID: 1000}
	macProfile = contract.PathProfile{Home: "/Users/alice", Spaces: map[string]string{"spc_A": "/Users/alice/dev"},
		TmpRoot: "/private/tmp/claude-501", ClaudeConfigDir: "/Users/alice/.claude", UID: 501}
)

func TestWindowsPathVectors(t *testing.T) {
	v := loadPathVectors(t)
	server, mac := posixTokenizer(serverProfile), posixTokenizer(macProfile)
	for _, r := range v.Rows {
		pc := newPC(t, v.Profiles[r.Profile])
		style := windowsPathStyle(r.File, r.Stored)
		if got := pc.tokenizePC(r.Device); got != r.Stored {
			t.Errorf("%s: stored\n got %q\nwant %q", r.Name, got, r.Stored)
			continue
		}
		if got := pc.writePC(r.Stored, style); got != r.Written {
			t.Errorf("%s: written\n got %q\nwant %q", r.Name, got, r.Written)
		}
		if got := pc.tokenizePC(r.Written); got != r.Stored {
			t.Errorf("%s: stored again\n got %q\nwant %q", r.Name, got, r.Stored)
		}
		if strings.HasPrefix(r.Stored, "@@@") {
			continue // a Mac and a server find no folder right behind an @, a letter or a digit (state.md §15.2)
		}
		for name, other := range map[string]*Tokenizer{"server": server, "mac": mac} {
			if got := other.TokenizeString(other.DetokenizeString(r.Stored)); got != r.Stored {
				t.Errorf("%s: through the %s\n got %q\nwant %q", r.Name, name, got, r.Stored)
			}
		}
	}
}

// A conversation that begins on a PC, goes on on a server, then on a Mac, and comes back.
func TestWindowsSessionGoesRound(t *testing.T) {
	pc := newPC(t, loadPathVectors(t).Profiles["alice"])
	server, mac := posixTokenizer(serverProfile), posixTokenizer(macProfile)
	const file = "sessions/5f0c/transcript.jsonl"
	store := func(line string) string { return pc.storeLine(t, line) }
	write := func(line string) string { return pc.writeLine(t, line) }
	on := func(tok *Tokenizer, line string) string {
		out, err := tok.DetokenizeFile(file, []byte(line))
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	eq := func(row int, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("row %d:\n got %s\nwant %s", row, got, want)
		}
	}
	// 1. The PC. A guess in every line: no transcript of a real Claude Code on Windows is recorded.
	onPC := []string{
		`{"cwd":"c:\\Users\\alice\\dev\\shop\\web","n":1.0}`,
		`{"file_path":"c:\\Users\\alice\\dev\\shop\\web\\src\\app.ts"}`,
		`{"command":"Get-Content \"C:\\Users\\alice\\dev\\shop\\web\\Design Notes\\a.md\""}`,
	}
	// 2. What is stored, and which workspace the session is in.
	stored := []string{
		`{"cwd":"@@LF_SPACE:spc_A@@/shop/web","n":1.0}`,
		`{"file_path":"@@LF_SPACE:spc_A@@/shop/web/src/app.ts"}`,
		`{"command":"Get-Content \"@@LF_SPACE:spc_A@@/shop/web/Design Notes/a.md\""}`,
	}
	for i := range onPC {
		eq(2, store(onPC[i]), stored[i])
	}
	id, rel, ok := windowsSpaceOf(pc.profile.Spaces, `c:\Users\alice\dev\shop\web`, nil)
	if id != "spc_A" || rel != "shop/web" || !ok {
		t.Errorf("row 2: space %q %q %v", id, rel, ok)
	}
	// 3. The lid closes: what is stored stays as it is, nothing here to compare.
	// 4. The server.
	eq(4, on(server, stored[0]), `{"cwd":"/work/dev/shop/web","n":1.0}`)
	eq(4, on(server, stored[1]), `{"file_path":"/work/dev/shop/web/src/app.ts"}`)
	eq(4, on(server, stored[2]), `{"command":"Get-Content \"/work/dev/shop/web/Design Notes/a.md\""}`)
	eq(4, Enc("/work/dev/shop/web"), "-work-dev-shop-web")
	// 5. Its turn there adds a line.
	added := string(server.TokenizeLine([]byte(`{"file_path":"/work/dev/shop/web/src/util.ts"}`)))
	eq(5, added, `{"file_path":"@@LF_SPACE:spc_A@@/shop/web/src/util.ts"}`)
	// 6. The Mac gets every line in its own form.
	eq(6, on(mac, stored[2]), `{"command":"Get-Content \"/Users/alice/dev/shop/web/Design Notes/a.md\""}`)
	eq(6, on(mac, added), `{"file_path":"/Users/alice/dev/shop/web/src/util.ts"}`)
	eq(6, Enc("/Users/alice/dev/shop/web"), "-Users-alice-dev-shop-web")
	for _, line := range append(stored, added) {
		eq(6, string(mac.TokenizeLine([]byte(on(mac, line)))), line)
	}
	// 7. The PC gets the new line. Its own lines are not written again; if they were, they would name the same files.
	eq(7, write(added), `{"file_path":"C:\\Users\\alice\\dev\\shop\\web\\src\\util.ts"}`)
	eq(7, write(stored[0]), `{"cwd":"C:\\Users\\alice\\dev\\shop\\web","n":1.0}`)
	eq(7, write(stored[2]), onPC[2])
	for _, line := range append(stored, added) {
		eq(7, store(write(line)), line)
	}
}

func TestWindowsProfileIsChecked(t *testing.T) {
	for name, p := range map[string]contract.PathProfile{
		"a Mac's home":   {Home: "/Users/alice"},
		"a relative one": {Home: `Users\alice`},
		"no root":        {Home: `C:Users\alice`},
		"a share":        {Home: `\\server\home\alice`},
		"a drive":        {Home: `H:\`},
		"a space id":     {Spaces: map[string]string{"a@b": `C:\x`}},
	} {
		if _, _, err := newWindowsPaths(p, nil); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, paths, err := newWindowsPaths(contract.PathProfile{Home: `\\?\c:/Users//alice/x/..\`}, nil)
	if err != nil || len(paths) != 1 || paths[contract.PathTokenHome] != `C:\Users\alice` {
		t.Errorf("%q, %v", paths, err)
	}
	for _, tc := range [][2]string{{"sessions/a/dir/x.json", ""}, {"history/history.jsonl", ""}, {"config/settings.json", "PowerShell(ls x)"},
		{"config/settings.json", "cmd /c x"}, {"config/settings.json", "CMD.exe /c x"}} {
		if windowsPathStyle(tc[0], tc[1]) != withBackslash {
			t.Errorf("%q gets /", tc)
		}
	}
	for _, tc := range [][2]string{{"config/settings.json", ""}, {"config/claude.json", "x"}, {"config/sessions/x", ""}, {"config/settings.json", "Bash(cmd /c x)"},
		{"config/settings.json", "cmdlet x"}, {"config/settings.json", "bash -c 'cmd /c x'"}} {
		if windowsPathStyle(tc[0], tc[1]) != withSlash {
			t.Errorf("%q gets \\", tc)
		}
	}
}

func TestWindowsSpaceOf(t *testing.T) {
	spaces := map[string]string{"spc_A": `C:\Users\alice\dev`, "spc_B": `C:\Users\alice\dev\inner`, "spc_D": `D:\`, "spc_E": ""}
	disk := func(p string) string { // the disk has dev\Shop, and dev\link leads to D:\far
		c, _ := cleanWindows(p)
		if strings.EqualFold(c, `C:\Users\alice\dev\Shop`) {
			return `C:\Users\alice\dev\Shop`
		}
		return p
	}
	for _, c := range []struct {
		cwd, id, rel string
	}{
		{`c:\users\ALICE\dev\SHOP`, "spc_A", "Shop"},
		{`C:/Users/alice/dev/`, "spc_A", ""},
		{`\\?\C:\Users\alice\dev\a b\Übung`, "spc_A", "a b/Übung"},
		{`C:\Users\alice\dev\u` + "\u0308", "spc_A", "ü"},
		{`C:\Users\alice\dev\Inner\x`, "spc_B", "x"},
		{`d:\x\y`, "spc_D", "x/y"},
		{`C:\Users\alice\dev2`, "", ""},
		{`C:\Users\alice`, "", ""},
		{`/Users/alice/dev`, "", ""},
		{`\\server\dev`, "", ""},
		{`dev`, "", ""},
	} {
		id, rel, ok := windowsSpaceOf(spaces, c.cwd, disk)
		if id != c.id || rel != c.rel || ok != (c.id != "") {
			t.Errorf("%s: %q %q %v, want %q %q", c.cwd, id, rel, ok, c.id, c.rel)
		}
	}
}

func TestKeysThatBecomeTheSame(t *testing.T) {
	pc := newPC(t, loadPathVectors(t).Profiles["alice"])
	write := func(s string) string { return pc.writePC(s, withSlash) }
	const in = `{"projects" : {"c:/Users/alice/dev/x" :{"a":1},"C:/Users/alice/dev/x":{"a":2,"p":"C:/Users/alice/dev/x"},` +
		`"C:/Users/alice/dev/y":{}}, "l":[{"C:/Users/alice/dev/x":[]},{"C:/Users/alice/dev/x":{}}]}`
	const want = `{"projects" : {"c:/Users/alice/dev/x" :{"a":1},"@@LF_SPACE:spc_A@@/x":{"a":2,"p":"@@LF_SPACE:spc_A@@/x"},` +
		`"@@LF_SPACE:spc_A@@/y":{}}, "l":[{"@@LF_SPACE:spc_A@@/x":[]},{"@@LF_SPACE:spc_A@@/x":{}}]}`
	out, ok := transformJSONKeys([]byte(in), pc.tokenizePC, write)
	if !ok || string(out) != want {
		t.Errorf("\n got %s\nwant %s", out, want)
	}
	if back, _ := transformJSON(out, write); string(back) != in {
		t.Errorf("the way back:\n got %s\nwant %s", back, in)
	}
	// None is as the PC writes it: the first changes, and the way back gives two again.
	out, _ = transformJSONKeys([]byte(`{"c:/Users/alice/dev/x":1,"c:\\Users\\alice\\dev\\x":2}`), pc.tokenizePC, write)
	if string(out) != `{"@@LF_SPACE:spc_A@@/x":1,"c:\\Users\\alice\\dev\\x":2}` {
		t.Errorf("two other forms: %s", out)
	}
	for _, same := range []string{`{"a":1, "a":2}`, `[]`, `"x"`, `{"a`, "\xff"} {
		if out, _ := transformJSONKeys([]byte(same), pc.tokenizePC, write); string(out) != same {
			t.Errorf("%q became %q", same, out)
		}
	}
}

// Windows opens a folder by any letters, and a program there keeps the ones that were typed. A server has only the disk's:
// it starts the agent in the folder that the session is registered with, so every text must name that one.
func TestWindowsFolderAsTyped(t *testing.T) {
	pc := newPC(t, loadPathVectors(t).Profiles["alice"])
	const dev, token = `C:\Users\alice\dev`, "@@LF_SPACE:spc_A@@"
	disk := func(p string) string {
		p, _ = cleanWindows(p)
		for _, link := range [][2]string{{dev + `\now`, dev + `\MyApp`}, {dev + `\out`, `D:\far`}, {`C:\w`, dev}} {
			if rest, in := cutWindowsFolder(p, link[0]); in {
				p = link[1] + rest
			}
		}
		for _, name := range []string{dev + `\MyApp\Web`, dev + `\My New App`, `C:\Users\alice\Docs`} {
			n := 0
			for n < min(len(p), len(name)) && strings.EqualFold(p[:n+1], name[:n+1]) {
				n++
			}
			p = name[:n] + p[n:]
		}
		return p
	}
	server := posixTokenizer(serverProfile)
	for _, tc := range []struct{ cwd, device, stored, written string }{
		{dev + `\myapp`, dev + `\MYAPP\src\App.ts`, token + "/MyApp/src/App.ts", dev + `\MyApp\src\App.ts`},
		{`c:/users/alice/dev/myapp/web`, `cat /c/users/alice/dev/myapp/web/a.ts`, "cat " + token + "/MyApp/Web/a.ts", `cat ` + dev + `\MyApp\Web\a.ts`},
		{`c:/users/alice/dev/myapp/web`, dev + `\myapp\package.json`, token + "/MyApp/package.json", dev + `\MyApp\package.json`},
		{dev + `\myapp`, dev + `\myapp2\a`, token + "/myapp2/a", dev + `\myapp2\a`},
		{dev + `\now`, dev + `\now\a.ts`, token + "/MyApp/a.ts", dev + `\MyApp\a.ts`},
		{dev + `\out`, `D:\far\a.ts ` + dev + `\out\b.ts`, token + "/out/a.ts " + token + "/out/b.ts", dev + `\out\a.ts ` + dev + `\out\b.ts`},
		{`C:\w`, `C:\w\shop\a.ts`, token + "/shop/a.ts", dev + `\shop\a.ts`},
		{dev + `\my new app`, `Wrote ` + dev + `\my new app\src\main.ts to disk`, "Wrote " + token + "/My New App/src/main.ts to disk",
			`Wrote ` + dev + `\My New App\src\main.ts to disk`},
		{dev + `\my new app`, `Read(//c/Users/alice/dev/my new app/**)`, "Read(/" + token + "/My New App/**)", `Read(//c/Users/alice/dev/My New App/**)`},
		{dev + `\my new app`, `file:///C:/Users/alice/dev/my%20new%20app/a.mjs:3`, "file://" + token + "/My%20New%20App/a.mjs:3",
			`file:///C:/Users/alice/dev/My%20New%20App/a.mjs:3`},
		{`C:\Users\alice\docs`, `C:\Users\alice\DOCS\a.md`, "@@LF_HOME@@/Docs/a.md", `C:\Users\alice\Docs\a.md`},
	} {
		with := pcTokenizer{pc.Tokenizer, pc.win.withFolder(tc.cwd, disk)}
		stored := with.tokenizePC(tc.device)
		if written := with.typed(stored); stored != tc.stored || written != tc.written {
			t.Errorf("in %s:\n stored %q\n   want %q\nwritten %q\n   want %q", tc.cwd, stored, tc.stored, written, tc.written)
		} else if again := with.tokenizePC(written); again != stored {
			t.Errorf("in %s: stored again %q", tc.cwd, again)
		}
		if _, rel, ok := windowsSpaceOf(pc.profile.Spaces, tc.cwd, disk); ok {
			if got, want := server.DetokenizeString(with.tokenizePC(tc.cwd)), strings.TrimSuffix("/work/dev/"+rel, "/"); got != want {
				t.Errorf("%s: the server starts in %q, and the conversation says %q", tc.cwd, want, got)
			}
		}
	}

	if pc.win.withFolder(`C:\other`, disk) != pc.win || pc.win.withFolder(`/work`, disk) != pc.win {
		t.Error("a folder that is nowhere changed the table")
	}
	// The newest letters win, and no folder of a session takes the place of one from the profile.
	first := pc.win.withFolder(dev+`\myapp`, disk)
	renamed := first.withFolder(dev+`\myapp`, func(string) string { return dev + `\MYapp` })
	if got := renamed.tokenize(dev + `\myapp\x`); got != token+"/MYapp/x" || len(renamed.folders) != len(first.folders) {
		t.Errorf("a new name: %q, %d folders", got, len(renamed.folders))
	}
	inHome, _, err := newWindowsPaths(contract.PathProfile{Home: `C:\Users\alice`, ClaudeConfigDir: `C:\Users\alice\.claude`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := inHome.withFolder(`C:\Users\alice\.claude`, disk).tokenize(`C:\Users\alice\.claude\x`); got != "@@LF_CLAUDE_CONFIG@@/x" {
		t.Errorf("the config folder: %q", got)
	}
}

// The files of a rewind are named from the session's folder, with the separator of the machine that wrote the record.
func TestRewindPaths(t *testing.T) {
	pc := newPC(t, loadPathVectors(t).Profiles["alice"])
	server := posixTokenizer(serverProfile)
	for _, tc := range []struct{ onPC, stored, onServer string }{
		{`{"type":"file-history-snapshot","messageId":"a\\b","snapshot":{"trackedFileBackups":{"src\\app.ts":{"backupFileName":"0a@v1"},"README.md":null,"C:\\Users\\alice\\dev\\b\\c.ts":{}}}}`,
			`{"type":"file-history-snapshot","messageId":"a\\b","snapshot":{"trackedFileBackups":{"src/app.ts":{"backupFileName":"0a@v1"},"README.md":null,"@@LF_SPACE:spc_A@@/b/c.ts":{}}}}`,
			`{"type":"file-history-snapshot","messageId":"a\\b","snapshot":{"trackedFileBackups":{"src/app.ts":{"backupFileName":"0a@v1"},"README.md":null,"/work/dev/b/c.ts":{}}}}`},
		{`{"type":"file-history-delta","trackingPath":"..\\web\\a.ts","backup":{"realParentDir":"C:\\Users\\alice\\dev\\web"}}`,
			`{"type":"file-history-delta","trackingPath":"../web/a.ts","backup":{"realParentDir":"@@LF_SPACE:spc_A@@/web"}}`,
			`{"type":"file-history-delta","trackingPath":"../web/a.ts","backup":{"realParentDir":"/work/dev/web"}}`},
	} {
		stored := pc.storeLine(t, tc.onPC)
		if stored != tc.stored {
			t.Errorf("stored\n got %s\nwant %s", stored, tc.stored)
		}
		if got, err := server.DetokenizeFile("sessions/s/transcript.jsonl", []byte(stored)); err != nil || string(got) != tc.onServer {
			t.Errorf("the server: %v\n got %s\nwant %s", err, got, tc.onServer)
		}
		if got := pc.writeLine(t, stored); got != tc.onPC {
			t.Errorf("back on the PC\n got %s\nwant %s", got, tc.onPC)
		}
	}
	for _, same := range []string{
		`{"type":"user","message":{"content":"the \"file-history-snapshot\" of a\\b"},"trackingPath":"a\\b"}`,
		`{"type":"file-history-snapshot","snapshot":{"trackedFileBackups":{"a\\b":{},"a/b":{}}}}`,
		`{"type":"file-history-delta","trackingPath":"a\\b"`,
	} {
		if got := string(rewindPaths([]byte(same), "/")); got != same {
			t.Errorf("%s became %s", same, got)
		}
	}
}

// checkPaths holds what is true for every text.
func checkPaths(t *testing.T, pc pcTokenizer, s string, style pathStyle) {
	t.Helper()
	escaped := pc.escape(s)
	x := pc.tokenizePC(s)
	folders := "" // s with nothing but its known folders replaced
	last, found := 0, false
	for i := 0; i < len(escaped); i++ {
		if n, stored, _ := pc.win.match(escaped, i); n > 0 {
			folders += escaped[last:i] + stored
			last, i, found = i+n, i+n-1, true
		}
	}
	folders += escaped[last:]
	if !found && x != escaped {
		t.Fatalf("%q has no known folder and became %q", s, x)
	}
	if strings.ReplaceAll(x, `\`, "/") != strings.ReplaceAll(folders, `\`, "/") {
		t.Fatalf("%q: more than the folders and their \\ changed: %q", s, x)
	}
	for i := range len(x) {
		// right behind a token there can be one that began behind the letter which the token took the place of
		if n, _, _ := pc.win.match(x, i); n > 0 && !strings.HasSuffix(x[:i], "@@") {
			t.Fatalf("%q: a known folder is left in %q", s, x)
		}
	}
	written := pc.writePC(x, style)
	if !found && written != s {
		t.Fatalf("%q came back as %q", s, written)
	}
	if again := pc.tokenizePC(written); again != x {
		t.Fatalf("%q\n stored %q\nwritten %q\n  again %q", s, x, written, again)
	}
}

var pcPieces = []string{
	`C:\Users\alice`, `c:\users\ALICE`, `C:/Users/alice`, `/c/Users/alice`, `\\?\C:\Users\alice`, `C:\Users\alice\dev`, `c:/Users/alice/dev`,
	`/c/Users/alice/dev`, `C:\Users\alice\.claude`, `C:\Users\alice\AppData\Local\Temp\claude`, `C:\Users\alice2`, `C:\\Users\\alice`,
	`\`, `\`, `/`, `/`, `\\`, "//", " ", " ", `"`, "'", "`", "*", "?", ":", "|", "<", ";", ",", "(", ")", ".", "a", "b c", "ü", "-", "@", "~1",
	"\n", "\t", "\x00", "@@LF_", "@@LF_HOME@@", "@@", "C:", "c", `\\?\`, `a\b`, "a/b", "/c/", "file://", "https://x.y/z",
	`\(`, `\[id\]`, `\.`, `\ `, ".ts", " --all", "D:", "/r:", "file:///C:/Users/alice", "file:///c%3A/users/alice/dev", "%20", `\my new app`, "/My New App",
}

func randomPieces(r *rand.Rand, pieces []string) string {
	var b strings.Builder
	for range 1 + r.Intn(9) {
		b.WriteString(pieces[r.Intn(len(pieces))])
	}
	return b.String()
}

func TestWindowsPathsProperty(t *testing.T) {
	pc := newPC(t, loadPathVectors(t).Profiles["alice"])
	inApp := pcTokenizer{pc.Tokenizer, pc.win.withFolder(`C:\Users\alice\dev\my new app`, func(string) string { return `C:\Users\alice\dev\My New App` })}
	r := rand.New(rand.NewSource(858))
	for range 30_000 {
		s, style := randomPieces(r, pcPieces), pathStyle(r.Intn(2))
		checkPaths(t, pc, s, style)
		checkPaths(t, inApp, s, style)
	}
}

// What a Mac stored comes back from a PC as it was, also the \ that a shell or a permission rule needs there.
func TestWindowsKeepsWhatAMacStored(t *testing.T) {
	pc := newPC(t, loadPathVectors(t).Profiles["alice"])
	mac := posixTokenizer(macProfile)
	r := rand.New(rand.NewSource(858))
	pieces := []string{"/Users/alice", "/Users/alice/dev", "/Users/alice/.claude", "/private/tmp/claude-501", "/Users/alice2", "/", "/", " ", " ",
		`"`, "'", "`", "*", "?", ":", "|", ";", "(", ")", ".", "a", "b c", "a/b", "ü", "\n", "@@LF_", "@@LF_HOME@@", "file://", "//", "C:",
		`\`, `\(`, `\[id\]`, `\.`, `\ `, `\\`, `a\b`, ".ts", " --all"}
	drive := regexp.MustCompile(`(^|[^\w.~+@%/\\-])[A-Za-z]:@@LF_`)
	for range 30_000 {
		x := mac.TokenizeString(randomPieces(r, pieces))
		if drive.MatchString(x) && strings.Contains(x, `\`) {
			continue // right behind a drive no form of a path has a \ that is not its separator
		}
		style := pathStyle(r.Intn(2))
		if again := pc.tokenizePC(pc.writePC(x, style)); again != x {
			t.Fatalf(" stored %q\nwritten %q\n  again %q", x, pc.writePC(x, style), again)
		}
	}
}

func FuzzWindowsPaths(f *testing.F) {
	v := loadPathVectors(f)
	for _, r := range v.Rows {
		f.Add(r.Device)
	}
	pcs := []pcTokenizer{newPC(f, v.Profiles["alice"]), newPC(f, v.Profiles["John Smith"]), newPC(f, v.Profiles["Jürgen"])}
	f.Fuzz(func(t *testing.T, s string) {
		for _, pc := range pcs {
			checkPaths(t, pc, s, withBackslash)
			checkPaths(t, pc, s, withSlash)
		}
	})
}

func FuzzWindowsJSON(f *testing.F) {
	v := loadPathVectors(f)
	for _, r := range v.Rows {
		s, err := json.Marshal(r.Device)
		if err != nil {
			f.Fatal(err)
		}
		f.Add([]byte(`{"a":` + string(s) + `,` + string(s) + `:[` + string(s) + `],"b":{}}`))
	}
	pc := newPC(f, v.Profiles["alice"])
	f.Fuzz(func(t *testing.T, data []byte) {
		stored, ok := transformJSONKeys(data, pc.tokenizePC, pc.typed)
		if !ok {
			if !bytes.Equal(stored, data) {
				t.Fatal("no JSON, and changed")
			}
			return
		}
		written, ok := transformJSON(stored, pc.typed)
		if !ok || !json.Valid(written) {
			t.Fatalf("%q became %q", data, written)
		}
		if again, _ := transformJSONKeys(written, pc.tokenizePC, pc.typed); !bytes.Equal(again, stored) {
			t.Fatalf("%q\n stored %q\nwritten %q\n  again %q", data, stored, written, again)
		}
	})
}
