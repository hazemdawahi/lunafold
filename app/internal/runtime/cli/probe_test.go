package cli

import (
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// Each probe puts one file there that does not go up, and tells what the status says after a while.
func TestProbe(t *testing.T) {
	for _, p := range []struct {
		name, on, file, hub string
		folds               bool
		before, make        func(w *reasonWorld)
	}{
		{name: "a new file that a program holds", on: "windows", file: "shop/mail.pst",
			make: func(w *reasonWorld) { w.put("shop/mail.pst", "all my mail"); holdFile(w.t, w.at("shop/mail.pst")) }},
		{name: "a changed file that a program holds", on: "windows", file: "shop/report.txt", hub: "never",
			before: func(w *reasonWorld) { w.put("shop/report.txt", "old") },
			make:   func(w *reasonWorld) { w.put("shop/report.txt", "newer text"); holdFile(w.t, w.at("shop/report.txt")) }},
		{name: "two names that other systems take for one, in a folder without the right to write", on: "linux", folds: true, file: "read.md",
			make: func(w *reasonWorld) {
				w.put("docs/Read.md", "one")
				w.put("docs/read.md", "the other")
				w.mode("docs", 0o555)
			}},
		{name: "a rule file that nobody may read", on: "linux", file: "shop/new.txt",
			before: func(w *reasonWorld) { w.put("shop/.gitignore", "build/\n") },
			make:   func(w *reasonWorld) { w.mode("shop/.gitignore", 0); w.put("shop/new.txt", "new") }},
		{name: "a new folder with a rule file that nobody may read", on: "linux", file: "fresh/new.txt",
			make: func(w *reasonWorld) {
				w.put("fresh/.gitignore", "build/\n")
				w.mode("fresh/.gitignore", 0)
				w.put("fresh/new.txt", "new")
			}},
		{name: "a name in an old encoding", on: "linux", file: "caf\xe9.txt",
			make: func(w *reasonWorld) { w.put("shop/caf\xe9.txt", "text") }},
		{name: "an env file that is no text", file: "shop/.env", make: func(w *reasonWorld) { w.put("shop/.env", "A=1\x00\x01\xff") }},
		{name: "an env file that nobody may read", on: "linux", file: "shop/.env",
			make: func(w *reasonWorld) { w.put("shop/.env", "A=1\n"); w.mode("shop/.env", 0) }},
		{name: "a backup of an editor", file: "shop/plan.md~", make: func(w *reasonWorld) { w.put("shop/plan.md~", "text") }},
	} {
		t.Run(p.name, func(t *testing.T) {
			if p.on != "" && p.on != runtime.GOOS {
				t.Skip("not here")
			}
			t.Parallel()
			w := newReasonWorld(t, runtime.GOOS == "linux" && !p.folds)
			w.put("shop/a.txt", "a")
			if p.before != nil {
				p.before(w)
			}
			for _, rel := range w.wrote {
				within(t, reasonLimit, rel+" goes up", func() bool { return w.hubHas(rel) })
			}
			w.inSync("before")
			if code, out, errOut := w.run("sync", "pause"); code != exitOK {
				t.Fatalf("pause: %d %s %s", code, out, errOut)
			}
			p.make(w)
			if code, out, errOut := w.run("sync", "resume"); code != exitOK {
				t.Fatalf("resume: %d %s %s", code, out, errOut)
			}
			w.rescan()
			text, named := w.says(40*time.Second, func(_, rest string) bool { return strings.Contains(rest, p.file) })
			if named {
				time.Sleep(3 * time.Second)
				first, rest := w.status()
				text = first + "\n" + rest
			}
			up := p.hub == "" && w.hubHas(p.file)
			t.Logf("RESULT named=%v up=%v\n%s", named, up, text)
			if !named && !up {
				t.Errorf("SILENT: %s", p.name)
			}
		})
	}
}

// The command that the status shows for a file with the name of a key, typed as it stands there.
func TestProbeLetSync(t *testing.T) {
	for _, file := range []string{"shop/key.pem", "shop/my talk.key", "shop/.aws/credentials"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			w := newReasonWorld(t, runtime.GOOS == "linux")
			w.put("shop/a.txt", "a")
			w.inSync("before")
			w.put(file, "FAKE")
			shown := regexp.MustCompile(`lunafold spaces allow-secret (\S+) '([^']+)'`)
			text, ok := w.says(reasonLimit, func(_, rest string) bool { return shown.MatchString(rest) })
			t.Logf("RESULT %s", text)
			if !ok {
				t.Fatal("no command")
			}
			m := shown.FindStringSubmatch(text)
			code, out, errOut := w.run("spaces", "allow-secret", m[1], m[2], "--yes")
			t.Logf("RESULT allow-secret %q %q: %d\n%s%s", m[1], m[2], code, out, errOut)
			for end := time.Now().Add(30 * time.Second); !w.hubHas(file) && time.Now().Before(end); {
				time.Sleep(200 * time.Millisecond)
			}
			text, _ = w.says(5*time.Second, func(_, rest string) bool { return rest == "" })
			t.Logf("RESULT up=%v\n%s", w.hubHas(file), text)
			if !w.hubHas(file) {
				t.Error("the command that the status shows does not let the file go")
			}
		})
	}
	_ = os.Getuid
}

// What the status says of a result of a job that cannot be put there.
func TestProbeResultWords(t *testing.T) {
	for _, rule := range []string{contract.ResultLinkHere, contract.ResultFileHere, "half", "newer_elsewhere"} {
		line, held := statustext.Warning(contract.Warning{Code: contract.WarnUnsafePath, Message: "the message", Details: map[string]any{"spaceId": "s", "path": "p/outputs/a.bin", "rule": rule}}, func(p string) string { return p })
		t.Logf("RESULT %s: %v %s", rule, held, line)
	}
}
