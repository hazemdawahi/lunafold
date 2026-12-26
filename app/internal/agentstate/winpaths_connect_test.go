package agentstate

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// realPC is the Tokenizer of alice's PC as NewTokenizer makes it there, with secrets, on every system that runs the test.
func realPC(t *testing.T, secrets ...string) *Tokenizer {
	t.Helper()
	pc := newPC(t, loadPathVectors(t).Profiles["alice"])
	tok, err := NewTokenizer(contract.PathProfile{}, secrets...)
	if err != nil {
		t.Fatal(err)
	}
	tok.profile, tok.paths, tok.win = pc.profile, pc.paths, &pcPaths{}
	tok.win.now.Store(pc.win)
	return tok
}

// The real Tokenizer with the table of a PC goes the whole way, files and single lines.
func TestWindowsTokenizer(t *testing.T) {
	const secret = "s3cret-value"
	tok := realPC(t, secret)
	tok.win.now.Store(tok.win.now.Load().withFolder(`C:\Users\alice\dev\myapp`, func(string) string { return `C:\Users\alice\dev\MyApp` }))
	for _, c := range []struct{ file, local, stored, again string }{
		{"sessions/s/transcript.jsonl", `{"cwd":"c:\\Users\\alice\\dev\\myapp","n":1.0}` + "\n" + `{"type":"file-history-snapshot","snapshot":{"trackedFileBackups":{"src\\a.go":{}}}}` + "\n",
			`{"cwd":"@@LF_SPACE:spc_A@@/MyApp","n":1.0}` + "\n" + `{"type":"file-history-snapshot","snapshot":{"trackedFileBackups":{"src/a.go":{}}}}` + "\n",
			`{"cwd":"C:\\Users\\alice\\dev\\MyApp","n":1.0}` + "\n" + `{"type":"file-history-snapshot","snapshot":{"trackedFileBackups":{"src\\a.go":{}}}}` + "\n"},
		{"config/claude.json", `{"projects":{"c:/Users/alice/dev/shop":{"a":1},"C:/Users/alice/dev/shop":{"a":2}}}`,
			`{"projects":{"c:/Users/alice/dev/shop":{"a":1},"@@LF_SPACE:spc_A@@/shop":{"a":2}}}`, `{"projects":{"c:/Users/alice/dev/shop":{"a":1},"C:/Users/alice/dev/shop":{"a":2}}}`},
		{"config/settings.json", `{"a":"C:\\Users\\alice\\dev\\x.sh","b":"PowerShell(C:\\Users\\alice\\dev\\x.ps1)"}`,
			`{"a":"@@LF_SPACE:spc_A@@/x.sh","b":"PowerShell(@@LF_SPACE:spc_A@@/x.ps1)"}`, `{"a":"C:/Users/alice/dev/x.sh","b":"PowerShell(C:\\Users\\alice\\dev\\x.ps1)"}`},
	} {
		stored, err := tok.TokenizeFile(c.file, []byte(c.local))
		if err != nil || string(stored) != c.stored {
			t.Errorf("%s is stored as\n%s\nnot\n%s\n%v", c.file, stored, c.stored, err)
		}
		local, err := tok.DetokenizeFile(c.file, stored)
		if err != nil || string(local) != c.again {
			t.Errorf("%s is written as\n%s\nnot\n%s\n%v", c.file, local, c.again, err)
		}
		if again, _ := tok.TokenizeFile(c.file, local); string(again) != c.stored {
			t.Errorf("%s is stored again as\n%s", c.file, again)
		}
	}
	// A folder keeps a name that is also a value; anywhere else the value goes.
	for line, want := range map[string]string{
		`{"cwd":"c:\\Users\\alice\\dev\\myapp"}`:                  `{"cwd":"@@LF_SPACE:spc_A@@/MyApp"}`,
		`{"cwd":"C:\\Users\\alice\\dev\\` + secret + `"}`:         `{"cwd":"@@LF_SPACE:spc_A@@/` + secret + `"}`,
		`{"text":"C:\\Users\\alice\\dev holds ` + secret + `."}`:  `{"text":"@@LF_SPACE:spc_A@@ holds ` + SecretToken(secret) + `."}`,
		`{"command":"type D:\\else\\a.txt | findstr /i \\\"x\""}`: `{"command":"type D:\\else\\a.txt | findstr /i \\\"x\""}`,
	} {
		if got := string(tok.TokenizeLine([]byte(line))); got != want {
			t.Errorf("the line %s is stored as\n%s\nnot\n%s", line, got, want)
		}
	}
	if got := tok.DetokenizeString("@@LF_SPACE:spc_A@@/MyApp"); got != `C:\Users\alice\dev\MyApp` {
		t.Error(got)
	}
	// a folder that no session said before
	tok.AddFolder(`C:\Users\alice\dev\new one`)
	if got := tok.TokenizeString(`cd C:\Users\alice\dev\new one\src`); got != "cd @@LF_SPACE:spc_A@@/new one/src" {
		t.Error(got)
	}
}

// A session begins on a PC, goes on at a server and on a Mac, and comes back. Each device adds its lines to the file that it
// wrote, and stores the whole file. What was stored before stays as it is, so nothing is lost or there twice, and the PC only
// adds what is new to its own file.
func TestASessionFromAPCAndBack(t *testing.T) {
	const file = "sessions/5f0c/transcript.jsonl"
	pc, server, mac := realPC(t), posixTokenizer(serverProfile), posixTokenizer(macProfile)
	drive := regexp.MustCompile(`[A-Za-z]:\\\\|\\\\Users`)
	stored, there := "", ""
	write := func(tok *Tokenizer, text string) string {
		t.Helper()
		out, err := tok.DetokenizeFile(file, []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	// turn is one device's turn: it has the file `there`, adds lines, and stores all of it.
	turn := func(tok *Tokenizer, lines ...string) {
		t.Helper()
		for _, l := range lines {
			there += l + "\n"
		}
		out, err := tok.TokenizeFile(file, []byte(there))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(out), stored) {
			t.Fatalf("what was stored has changed:\n%s\nbefore:\n%s", out, stored)
		}
		if got, want := strings.Count(string(out), "\n"), strings.Count(stored, "\n")+len(lines); got != want {
			t.Fatalf("%d lines are stored, want %d", got, want)
		}
		stored = string(out)
	}
	fromPC := []string{
		`{"uuid":"1","cwd":"C:\\Users\\alice\\dev\\shop","n":1.0,"text":"caf\u00e9 <b> \ud83d\ude00"}`,
		`{"uuid":"2","cwd":"C:\\Users\\alice\\dev\\shop","input":{"file_path":"C:\\Users\\alice\\dev\\shop\\src\\app.ts","old":"a\\nb\tc"}}`,
		`{"uuid":"3","cwd":"C:\\Users\\alice\\dev\\shop","input":{"command":"Get-Content \"C:\\Users\\alice\\dev\\shop\\Design Notes\\a.md\" | findstr /i x"}}`,
		`{"uuid":"4", "type":"file-history-snapshot","snapshot":{"trackedFileBackups":{"src\\app.ts":{"backupFileName":"0a@v1"}}}}`,
	}
	turn(pc, fromPC...)
	onPC := there
	if drive.MatchString(stored) {
		t.Errorf("a path of the PC is stored:\n%s", stored)
	}

	there = write(server, stored)
	if drive.MatchString(there) || strings.Contains(there, "Users") || strings.Count(there, "/work/dev/shop") != 5 {
		t.Errorf("the server's agent reads:\n%s", there)
	}
	turn(server, `{"uuid":"5","cwd":"/work/dev/shop","input":{"file_path":"/work/dev/shop/src/util.ts","pattern":"a\\.b"}}`)

	there = write(mac, stored)
	if strings.Contains(there, "/work/") || strings.Count(there, "/Users/alice/dev/shop") != 7 {
		t.Errorf("the Mac's agent reads:\n%s", there)
	}
	turn(mac, `{"uuid":"6","cwd":"/Users/alice/dev/shop","input":{"command":"grep -rn x \"/Users/alice/dev/shop/Design Notes\""}}`)

	// The PC's own lines are the first of what is stored, so it writes only the new ones behind them.
	own, err := pc.TokenizeFile(file, []byte(onPC))
	if err != nil || !strings.HasPrefix(stored, string(own)) {
		t.Fatalf("the PC does not know its own lines: %v\n%s", err, own)
	}
	added := write(pc, strings.TrimPrefix(stored, string(own)))
	want := `{"uuid":"5","cwd":"C:\\Users\\alice\\dev\\shop","input":{"file_path":"C:\\Users\\alice\\dev\\shop\\src\\util.ts","pattern":"a\\.b"}}` + "\n" +
		`{"uuid":"6","cwd":"C:\\Users\\alice\\dev\\shop","input":{"command":"grep -rn x \"C:\\Users\\alice\\dev\\shop\\Design Notes\""}}` + "\n"
	if added != want {
		t.Errorf("the PC adds:\n%s\nwant:\n%s", added, want)
	}
	there = onPC + added
	turn(pc, `{"uuid":"7","cwd":"C:\\Users\\alice\\dev\\shop"}`)
	for _, id := range "1234567" {
		if n := strings.Count(stored, `"uuid":"`+string(id)+`"`); n != 1 {
			t.Errorf("line %c is stored %d times", id, n)
		}
	}
}

// A permission rule of a PC names the same files on a Mac, or nothing there, and comes back as a rule for the same files:
// it never allows more.
func TestARuleOfAPCNeverAllowsMore(t *testing.T) {
	pc, mac := realPC(t), posixTokenizer(macProfile)
	const file = "config/settings.json"
	for _, c := range []struct{ rule, onMac, back string }{ // as they stand in the JSON text
		{`Read(C:/Users/alice/dev/shop/**)`, `Read(/Users/alice/dev/shop/**)`, `Read(C:/Users/alice/dev/shop/**)`},
		{`Bash(C:\\Users\\alice\\dev\\x.sh *)`, `Bash(/Users/alice/dev/x.sh *)`, `Bash(C:/Users/alice/dev/x.sh *)`},
		{`PowerShell(C:\\Users\\alice\\dev\\x.ps1)`, `PowerShell(/Users/alice/dev/x.ps1)`, `PowerShell(C:\\Users\\alice\\dev\\x.ps1)`},
		{`Read(D:\\private\\**)`, `Read(D:\\private\\**)`, `Read(D:\\private\\**)`},
		{`Read(C:/Users/alice2/**)`, `Read(C:/Users/alice2/**)`, `Read(C:/Users/alice2/**)`},
		{`Bash(git *)`, `Bash(git *)`, `Bash(git *)`},
	} {
		in := `{"permissions":{"allow":["` + c.rule + `"]}}`
		stored, err := pc.TokenizeFile(file, []byte(in))
		if err != nil {
			t.Fatal(err)
		}
		there, err := mac.DetokenizeFile(file, stored)
		if err != nil || string(there) != strings.Replace(in, c.rule, c.onMac, 1) {
			t.Errorf("%s is on the Mac\n%s, %v", c.rule, there, err)
		}
		again, err := mac.TokenizeFile(file, there)
		if err != nil || string(again) != string(stored) {
			t.Errorf("%s comes from the Mac as\n%s\nnot\n%s, %v", c.rule, again, stored, err)
		}
		if back, err := pc.DetokenizeFile(file, again); err != nil || string(back) != strings.Replace(in, c.rule, c.back, 1) {
			t.Errorf("%s comes back as\n%s, %v", c.rule, back, err)
		}
	}
}
