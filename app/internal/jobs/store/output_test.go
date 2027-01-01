//go:build !windows

package store

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
)

// put is a store with one job that printed output in the folder app of a space, and its id. files stand in the space.
func put(t *testing.T, output string, files map[string]string, secrets ...string) (*Store, string) {
	t.Helper()
	space := filepath.Join(t.TempDir(), "space")
	if err := os.MkdirAll(filepath.Join(space, "app"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(space, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := New(filepath.Join(t.TempDir(), "jobs"), Options{Spaces: []string{space}, Secrets: secrets})
	return s, storetest.Put(t, s.jobs, contract.JobRecord{Command: "npm test", Cwd: filepath.Join(space, "app")}, output, storetest.Ended(time.Now(), 0))
}

func read(t *testing.T, s *Store, id string, r contract.JobRead) contract.JobOutput {
	t.Helper()
	out, err := s.Read(t.Context(), id, r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func from(at int64) contract.JobRead { return contract.JobRead{From: &at} }

func TestReadParts(t *testing.T) {
	var all strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&all, "line %d of the output\n", i)
	}
	text := all.String()
	s, id := put(t, text, nil)
	size := int64(len(text))

	last := read(t, s, id, contract.JobRead{})
	if last.To != size || last.Size != size || text[last.From:] != last.Text || len(last.Text) > contract.JobToolChars ||
		len(last.Text) < contract.JobToolChars*9/10 || !strings.HasPrefix(last.Text, "line ") {
		t.Errorf("the last part: %d to %d of %d, %d characters: %.60q", last.From, last.To, last.Size, len(last.Text), last.Text)
	}
	if out := read(t, s, id, from(last.From)); out.Text != last.Text || out.From != last.From {
		t.Errorf("the same from its first byte on: from %d, %d characters", out.From, len(out.Text))
	}
	if out := read(t, s, id, from(last.From+3)); out.From != last.From || out.Text != last.Text {
		t.Errorf("from the middle of a line: from %d", out.From)
	}
	if out := read(t, s, id, from(size)); out.From != size || out.To != size || out.Text != "" {
		t.Errorf("from the end on: %+v", out)
	}
	if out := read(t, s, id, contract.JobRead{Max: 100}); len(out.Text) > 100 || !strings.HasSuffix(text, out.Text) || out.Text == "" {
		t.Errorf("at most 100 characters: %q", out.Text)
	}
	at := int64(7)
	for _, n := range []int{-1, 1, 2, 3} { // too little for a line, and still an answer
		if out := read(t, s, id, contract.JobRead{From: &at, Max: n}); !strings.Contains(out.Text, "left out here.]\n") || len(out.Text) > 200 {
			t.Errorf("at most %d characters: %q", n, out.Text)
		}
	}

	// More than fits is its first half and its last one, and whoever follows the byte that it names reads all of it.
	var got strings.Builder
	for at := int64(0); at < size; {
		out := read(t, s, id, from(at))
		if out.From != at || out.To != size || len(out.Text) > contract.JobToolChars+100 {
			t.Fatalf("from %d: %d to %d, %d characters", at, out.From, out.To, len(out.Text))
		}
		head, tail, cut := strings.Cut(out.Text, "[Lunafold: bytes ")
		got.WriteString(head)
		if !cut {
			break
		}
		var a, b int64
		if _, err := fmt.Sscanf(tail, "%d to %d are left out here.]", &a, &b); err != nil || a != at+int64(len(head)) || !strings.HasSuffix(tail, "]\n"+text[b:]) {
			t.Fatalf("from %d: left out are %d to %d, %v", at, a, b, err)
		}
		at = a
	}
	if got.String() != text {
		t.Errorf("read piece by piece: %d characters of %d", got.Len(), len(text))
	}
}

func follow(at int64) contract.JobRead { return contract.JobRead{From: &at, Follow: true} }

// Whoever goes on at To has every byte, once: no part has a hole, none stands still, and none ends in a character.
func TestFollowParts(t *testing.T) {
	for name, text := range map[string]string{
		"lines":                    strings.Repeat("line of the output\n", 5000),
		"one line without an end":  strings.Repeat("漢字 🙂 ", 9000),
		"lines longer than a part": strings.Repeat(strings.Repeat("ä", 7000)+"\n", 5),
		"the end of a line apart":  strings.Repeat("a", contract.JobToolChars) + "\nb",
	} {
		s, id := put(t, text, nil)
		at, size := int64(0), int64(len(text))
		for at < size {
			out := read(t, s, id, follow(at))
			if out.From > at || out.To <= at || out.Size != size || out.To-at > contract.JobToolChars || out.Gone != nil || out.Text != text[out.From:out.To] {
				t.Fatalf("%s, from %d: %d to %d of %d, %d characters, gone %v", name, at, out.From, out.To, out.Size, len(out.Text), out.Gone)
			}
			at = out.To
		}
	}

	// A character that is there only in part: its rest comes, or the output is over.
	j := storetest.Start(t, filepath.Join(t.TempDir(), "jobs"), contract.JobRecord{Command: "npm test", Cwd: t.TempDir()})
	s := New(filepath.Dir(j.Folder()), Options{})
	j.Print("ab\xf0\x9f")
	if out := read(t, s, j.ID, follow(0)); out.To != 2 || out.Text != "ab" || out.Size != 4 {
		t.Errorf("half a character: %+v", out)
	}
	if out := read(t, s, j.ID, follow(2)); out.To != 2 || out.Size != 4 {
		t.Errorf("nothing but half a character: %+v", out)
	}
	j.Print("\x99\x82\xf0\x9f")
	if out := read(t, s, j.ID, follow(2)); out.From != 0 || out.To != 6 || out.Text != "ab🙂" {
		t.Errorf("its rest: %+v", out)
	}
	j.End(0)
	if out := read(t, s, j.ID, follow(6)); out.To != 8 {
		t.Errorf("at the end: %+v", out)
	}
}

// What the keeper keeps of the beginning can end inside a character. The rest of it is gone, so nobody waits for it.
func TestFollowOverAMissingMiddle(t *testing.T) {
	for cut := range 3 {
		first := strings.Repeat("a", cut) + strings.Repeat("漢", contract.JobOutputHeadBytes/3+1)
		s, id := put(t, first[:contract.JobOutputHeadBytes], nil)
		f, err := os.OpenFile(filepath.Join(s.jobs, id, "out.log"), os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.Truncate(9 << 20); err == nil {
			_, err = f.WriteString("newest\n")
		}
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
		at, size := int64(contract.JobOutputHeadBytes-300), int64(9<<20+7)
		for at < size {
			out := read(t, s, id, follow(at))
			if out.To <= at {
				t.Fatalf("cut %d, from %d nothing comes any more: %+v", cut, at, out)
			}
			if at = out.To; at == size && !strings.HasSuffix(out.Text, "newest\n") {
				t.Errorf("cut %d: %+v", cut, out)
			}
		}
	}
}

// What a keeper gave back to the disk is named, and nobody reads its zeros.
func TestReadAcrossTheMissingMiddle(t *testing.T) {
	s, id := put(t, "first\n", nil)
	f, err := os.OpenFile(filepath.Join(s.jobs, id, "out.log"), os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(4 << 30); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("of a line\nnot ok 7\nlast\n"); err != nil {
		t.Fatal(err)
	}
	out := read(t, s, id, from(0))
	if out.Gone == nil || out.Gone.From < 6 || out.Gone.To > 4<<30 || out.Gone.To < 3<<30 || out.From != 0 || out.To != out.Size {
		t.Fatalf("%+v", out)
	}
	if want := fmt.Sprintf("first\n[Lunafold: bytes %d to %d are left out here.]\nof a line\nnot ok 7\nlast\n", out.Gone.From, out.Gone.To); out.Text != want {
		t.Errorf("%q\nwant %q", out.Text, want)
	}
	if out := read(t, s, id, contract.JobRead{}); out.Gone != nil || !strings.HasSuffix(out.Text, "of a line\nnot ok 7\nlast\n") {
		t.Errorf("the last part: %+v", out)
	}
	if out := read(t, s, id, from(2<<30)); out.Text != "of a line\nnot ok 7\nlast\n" {
		t.Errorf("from the middle on: %+v", out)
	}
	// Whoever follows hears of the hole with the part behind it, and gets no part over it.
	head := read(t, s, id, follow(0))
	if head.Gone != nil || head.To < 6 || head.To >= head.Size || !strings.HasPrefix(head.Text, "first\n") {
		t.Errorf("the part in front of it: %+v", head)
	}
	if out := read(t, s, id, follow(head.To)); out.Gone == nil || out.Gone.From != head.To || out.Gone.To != out.From || out.To != out.Size || !strings.HasSuffix(out.Text, "of a line\nnot ok 7\nlast\n") {
		t.Errorf("the part behind it: %+v", out)
	}
	if out := read(t, s, id, contract.JobRead{Find: "ok"}); !strings.HasSuffix(out.Text, ": not ok 7\n") || strings.Count(out.Text, "\n") != 1 {
		t.Errorf("a text behind it: %q", out.Text)
	}
	if j := job(t, s, id); len(j.FailLines) != 2 || j.FailEnd != j.Bytes-5 {
		t.Errorf("a failure behind it: %+v", j)
	}
	// Whoever goes through all of it, for a text, a failure or a count, reads none of the zeros.
	if err := s.output(id, func(o *output, _ contract.Job) error {
		looked := int64(0)
		o.blocks(t.Context(), 0, func(from, to int64, _ []byte) { looked += to - from })
		if looked > 1<<20 {
			t.Errorf("somebody reads %d bytes of 4 GB of zeros", looked)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Who has read "10%\r" and asks from there on gets the line from its beginning, since its next state is written over it.
func TestReadBehindARewrite(t *testing.T) {
	s, id := put(t, "start\n10%\r20%\r30%\r\r\nnext\n", nil)
	for at, want := range map[int64]int64{0: 0, 5: 0, 6: 6, 8: 6, 10: 6, 14: 10, 18: 14, 21: 20} {
		if out := read(t, s, id, from(at)); out.From != want {
			t.Errorf("asked from %d: it begins at %d, want %d: %q", at, out.From, want, out.Text)
		}
	}
}

func TestFind(t *testing.T) {
	s, id := put(t, "a FAIL\nb\nc FAIL again\nd FAIL without an end", nil)
	if out := read(t, s, id, contract.JobRead{Find: "FAIL"}); out.Text != "0: a FAIL\n9: c FAIL again\n22: d FAIL without an end\n" || out.From != 0 || out.To != out.Size {
		t.Errorf("%+v", out)
	}
	if out := read(t, s, id, contract.JobRead{Find: "fail"}); out.Text != "" {
		t.Errorf("another text: %q", out.Text)
	}

	var all strings.Builder
	for i := range 100_000 { // more than one block
		fmt.Fprintf(&all, "test %d ok\n", i)
	}
	all.WriteString(strings.Repeat("x", 600<<10) + "needle" + strings.Repeat("y", 600<<10) + "\n")
	text := all.String()
	s, id = put(t, text, nil)
	out := read(t, s, id, contract.JobRead{Find: "ok"})
	if len(out.Text) > contract.JobToolChars+100 || !strings.HasPrefix(out.Text, "0: test 0 ok\n") || !strings.Contains(out.Text, ": test 99999 ok\n") ||
		!strings.Contains(out.Text, " more lines with it are left out here.]\n") {
		t.Errorf("too many lines: %d characters, %.200q", len(out.Text), out.Text)
	}
	for line := range strings.Lines(out.Text) {
		var at int
		if _, err := fmt.Sscanf(line, "%d: ", &at); err == nil && !strings.HasPrefix(text[at:], line[strings.Index(line, ": ")+2:]) {
			t.Fatalf("not at that byte: %q", line)
		}
	}
	if out := read(t, s, id, contract.JobRead{Find: "needle"}); !strings.Contains(out.Text, "xneedley") || len(out.Text) > contract.JobToolChars {
		t.Errorf("in a line of a megabyte: %d characters", len(out.Text))
	}
}

func TestControlCodes(t *testing.T) {
	bar := ""
	for i := range 101 {
		bar += fmt.Sprintf("\r%3d%%|%s", i, strings.Repeat("█", i/10))
	}
	s, id := put(t, "\x1b[32m✓\x1b[39m a\x1b[0m\r\n\x1b]0;a title\x07b\x07\n"+bar+"\nc\x1b[2K\x1b(B\x9b\xff\x00 d\te\n\x1b]0;no end\n", nil)
	want := "✓ a\nb\n100%|██████████\nc? d\te\n0;no end\n"
	if out := read(t, s, id, from(0)); out.Text != want {
		t.Errorf("%q\nwant %q", out.Text, want)
	}

	// A training: one line for each epoch, and before it a bar with thousands of steps. The last part has the epochs.
	var all strings.Builder
	for epoch := range 60 {
		for step := range 2000 {
			fmt.Fprintf(&all, "\repoch %d: step %d of 2000 [%s]", epoch, step, strings.Repeat("=", 60))
		}
		fmt.Fprintf(&all, "\repoch %d done, loss 0.%d\n", epoch, 99-epoch)
	}
	s, id = put(t, all.String(), nil)
	if out := read(t, s, id, contract.JobRead{}); !strings.HasPrefix(out.Text, "epoch 0 done, loss 0.99\nepoch 1 ") || !strings.HasSuffix(out.Text, "loss 0.40\n") {
		t.Errorf("the last part of a training: %.200q", out.Text)
	}
}

func privateKey(t *testing.T) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}))
}

// A search in the raw output would give a secret away letter by letter (jobs.md §6.2).
func TestMaskThenSearch(t *testing.T) {
	const own, token, password, name = "own-secret-of-the-daemon", "ghp_0123456789abcdefghijklmnopqrstuvwx", "hunter2-hunter2", "q8Zr!x9Lk2pW"
	key := privateKey(t)
	output := "start\nown=" + own + "\ntoken \x1b[31m" + token[:9] + "\x1b[39m" + token[9:] + "\nlogin with " + password + " failed\n" +
		key + "sent " + name + ", and postgres://app:" + password + "@db/shop\nFAILED: " + token + "\nend\n"
	s, id := put(t, output, map[string]string{
		".env":         "# the shop\nexport DB_PASSWORD='" + password + "'\n",
		"app/prod.env": "SMTP_SECRET=" + name + " # of the mail server\n",
	}, own)
	parts := []string{own, token, password, name}
	for line := range strings.Lines(key) {
		if !strings.HasPrefix(line, "-----") {
			parts = append(parts, strings.TrimSpace(line))
		}
	}
	reads := []contract.JobRead{{}, from(0), from(40), from(int64(len(output)) / 2), {Max: 100}, {Find: "e"}, {Find: "FAILED"}}
	for _, secret := range parts {
		for i := range len(secret) - 5 {
			reads = append(reads, contract.JobRead{Find: secret[i : i+6]})
		}
	}
	for _, r := range reads {
		out := read(t, s, id, r)
		for _, secret := range parts {
			for i := range len(secret) - 5 {
				if strings.Contains(out.Text, secret[i:i+6]) {
					t.Fatalf("%+v gives %q", r, out.Text)
				}
			}
		}
		if len(r.Find) == 6 && r.Find != "FAILED" && out.Text != "" {
			t.Fatalf("%q was found: %q", r.Find, out.Text)
		}
	}
	want := "start\nown=[redacted]\ntoken [redacted:github_token]\nlogin with [redacted] failed\n[redacted:private_key]" +
		strings.Repeat("\n", strings.Count(key, "\n")) + "sent [redacted], and postgres://[redacted:url_credentials]@db/shop\nFAILED: [redacted:github_token]\nend\n"
	if out := read(t, s, id, from(0)); out.Text != want {
		t.Errorf("%q\nwant %q", out.Text, want)
	}
	if out := read(t, s, id, contract.JobRead{Find: "FAILED"}); out.Text != fmt.Sprintf("%d: FAILED: [redacted:github_token]\n", strings.Index(output, "FAILED")) {
		t.Errorf("the line behind the key: %q", out.Text)
	}
	for _, command := range []string{"mysql -p" + password, "mysql -p" + password[:4] + "\x1b[31m" + password[4:]} {
		if got := s.Mask(contract.Job{JobRecord: contract.JobRecord{Cwd: job(t, s, id).Cwd}}, command); got != "mysql -p[redacted]" {
			t.Errorf("a command: %q", got)
		}
	}
}

// A program prints its output in blocks, and one can end in the middle of a secret. What is there of it is masked like all of
// it: until the next block comes, for ever when the program was killed there, and at both edges of what the keeper gave back to
// the disk.
func TestAPieceOfASecret(t *testing.T) {
	const value, other = "abcdefgh12345678", "geheimnis-für-heute"
	env := map[string]string{".env": "API_TOKEN=" + value + "\nOTHER_TOKEN=" + other + "\nSHOP_TOKEN=postgres://shop:" + value + "@db/shop\n"}
	for there, want := range map[string]string{
		value[:3]: value[:3], value[:4]: "[redacted]", value[:15]: "[redacted]", value: "[redacted]", value[:15] + "\n": value[:15] + "\n",
		"postgres://shop:" + value + "@d": "[redacted]", other[:len("geheimnis-f")+1]: "[redacted]", value + value[:7]: "[redacted][redacted]",
	} {
		if s, id := put(t, "the key is "+there, env); read(t, s, id, contract.JobRead{}).Text != "the key is "+want {
			t.Errorf("%q: %q", there, read(t, s, id, contract.JobRead{}).Text)
		}
	}

	s, id := put(t, "", env)
	j := storetest.Start(t, s.jobs, contract.JobRecord{Command: "npm test", Cwd: job(t, s, id).Cwd})
	j.Print("first line\nthe key is " + value[:9])
	first := read(t, s, j.ID, contract.JobRead{})
	j.Print(value[9:] + "\nlast line\n")
	if next := read(t, s, j.ID, from(first.To)); first.Text != "first line\nthe key is [redacted]" || next.Text != "the key is [redacted]\nlast line\n" {
		t.Errorf("while it is printed: %q, then %q", first.Text, next.Text)
	}

	// Of one line without an end, and of one with a missing middle, no read shows four letters of it, wherever it begins or ends.
	const line, hole = 40_000, 1 << 30
	s, long := put(t, strings.Repeat("w ", line/2)+value[:9], env)
	before := strings.Repeat("x", 64<<10-len("\nthe key is ")-9) + "\nthe key is " + value[:9]
	cut := storetest.Put(t, s.jobs, contract.JobRecord{Command: "npm test", Cwd: job(t, s, long).Cwd}, before, storetest.Ended(time.Now(), 0))
	f, err := os.OpenFile(filepath.Join(s.jobs, cut, "out.log"), os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(hole); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(value[9:] + " behind it\nlast\n"); err != nil {
		t.Fatal(err)
	}
	out := read(t, s, cut, from(int64(len(before)-1)))
	if out.Gone == nil {
		t.Fatalf("nothing is missing: %.200q", out.Text)
	}
	if want := fmt.Sprintf("the key is [redacted]\n[Lunafold: bytes %d to %d are left out here.]\n[redacted] behind it\nlast\n", out.Gone.From, out.Gone.To); out.Text != want {
		t.Errorf("%q\nwant %q", out.Text, want)
	}
	for id, edges := range map[string][]int{long: {line + 9}, cut: {len(before), hole}} {
		reads := []contract.JobRead{{Find: "w"}, {Find: "key"}, {Find: "behind"}}
		for i := range len(value) - 3 {
			reads = append(reads, contract.JobRead{Find: value[i : i+4]})
		}
		for _, max := range []int{0, 1, 7, 20, 60} {
			reads = append(reads, contract.JobRead{Max: max})
			for _, edge := range edges {
				for at := edge - 12; at < edge+12; at++ {
					reads = append(reads, contract.JobRead{From: ptr(int64(at)), Max: max})
				}
			}
		}
		for _, r := range reads {
			out := read(t, s, id, r)
			for i := range len(value) - 3 {
				if strings.Contains(out.Text, value[i:i+4]) {
					t.Fatalf("%+v gives %.200q", r, out.Text)
				}
			}
		}
	}
}

// A key is known by its first line, and a token by its first letters. A read that begins or ends inside of one still masks it.
func TestKeyReadFromItsMiddle(t *testing.T) {
	key := privateKey(t)
	lines := strings.SplitAfter(strings.TrimSuffix(key, "\n"), "\n")
	inKey := func(text string) string {
		for _, l := range lines[1 : len(lines)-1] {
			for i := 0; i+8 <= len(l)-1; i++ {
				if strings.Contains(text, l[i:i+8]) {
					return l[i : i+8]
				}
			}
		}
		return ""
	}
	before, after := strings.Repeat("a line before the key\n", 1000), strings.Repeat("a line behind the key\n", 1000)
	s, id := put(t, before+key+after, nil)
	for at := len(before) - 10; at < len(before)+len(key)+10; at += 3 {
		if out := read(t, s, id, from(int64(at))); inKey(out.Text) != "" || !strings.Contains(out.Text, "a line behind the key\n") {
			t.Fatalf("from byte %d of the key: %.300q", at-len(before), out.Text)
		}
	}
	s, id = put(t, before+key+strings.Repeat("behind\n", 20), nil)
	for n := 100; n < 2*len(key); n += 7 { // the last part begins inside of the key, and the first half ends there
		if out := read(t, s, id, contract.JobRead{Max: n}); inKey(out.Text) != "" {
			t.Fatalf("the last %d characters: %q", n, out.Text)
		}
		at := int64(len(before) - 50)
		if out := read(t, s, id, contract.JobRead{From: &at, Max: n}); inKey(out.Text) != "" {
			t.Fatalf("%d characters from before the key on: %q", n, out.Text)
		}
	}

	// In one long line the parts begin and end anywhere.
	const token = "ghp_0123456789abcdefghijklmnopqrstuvwx"
	text := strings.Repeat("word ", 5000) + token + strings.Repeat(" word", 5000)
	s, id = put(t, text, nil)
	for at := 25000 - 5; at < 25000+len(token)+5; at++ {
		if out := read(t, s, id, from(int64(at))); strings.Contains(out.Text, "abcdef") || strings.Contains(out.Text, "stuvwx") || strings.Contains(out.Text, "ghp_") {
			t.Fatalf("from byte %d of the token: %.100q", at-25000, out.Text)
		}
	}

	// A key without an end, as of a program that was stopped, and a line that only speaks of one.
	cut := before + strings.Join(lines[:3], "")
	s, id = put(t, cut, nil)
	if out := read(t, s, id, contract.JobRead{}); inKey(out.Text) != "" {
		t.Errorf("a key without an end: %.300q", out.Text)
	}
	s, id = put(t, "no -----BEGIN PRIVATE KEY----- in key.pem\nFAILED\n"+after, nil)
	if j := job(t, s, id); len(j.FailLines) != 2 || j.FailLines[0] != 2 {
		t.Errorf("behind a line that speaks of a key: %+v", j)
	}
	if out := read(t, s, id, contract.JobRead{Find: "FAILED"}); out.Text != "42: FAILED\n" {
		t.Errorf("behind a line that speaks of a key: %q", out.Text)
	}
}

// A line that rewrites itself is read as its last state. A key in it stays hidden from whatever byte the reading begins, also
// behind an earlier state that ends in a letter.
func TestKeyBehindARewrite(t *testing.T) {
	for _, key := range []string{"ghp_" + strings.Repeat("aB3dE6gH9", 4), "AKIAABCDEFGHIJKLMNOP"} {
		text := "first line\nLoading\r" + key + "\n\x1b[2K\rstep 7 of 7\r" + key[:9] + "\x1b[31m" + key[9:] + "\x1b[0m\r\nlast line\n"
		s, id := put(t, text, nil)
		for at := range len(text) {
			if out := read(t, s, id, from(int64(at))); strings.Contains(out.Text, key[5:11]) || strings.Contains(out.Text, key[len(key)-6:]) {
				t.Fatalf("from byte %d of %q: %q", at, text, out.Text)
			}
		}
		if out := read(t, s, id, contract.JobRead{Find: key[:6]}); out.Text != "" {
			t.Errorf("the key was found: %q", out.Text)
		}
	}
}

// A value of an environment file goes as a whole, also when the detectors know a piece of it.
func TestSecretWithAKnownFormInside(t *testing.T) {
	url := "postgres://shop:pw-of-the-shop@db/shop?sslpassword=Other-Secret-77"
	s, id := put(t, "connects to "+url+" now\n", map[string]string{".env": "DATABASE_URL=" + url + "\n"})
	if out := read(t, s, id, contract.JobRead{}); out.Text != "connects to [redacted] now\n" {
		t.Errorf("%q", out.Text)
	}
}

// Environment files have more names for secrets than the detectors know, and names that only look like them.
func TestSecretNames(t *testing.T) {
	const value = "b8Xk2mQ9vT4w"
	for name, secret := range map[string]bool{
		"SMTP_PASS": true, "MYSQL_PWD": true, "APP_KEY": true, "ENCRYPTION_KEY": true, "SENTRY_DSN": true, "DB_PASS1": true, "PASS": true,
		"WALLET_MNEMONIC": true, "SSH_PASSPHRASE": true, "APP_CREDS": true,
		"PWD": false, "CACHE_KEY": false, "NEXT_PUBLIC_KEY": false, "PRIMARY_KEY": false, "COMPASS": false, "KEYBOARD": false, "REGION": false,
	} {
		if got := len(EnvSecrets([]string{name + "=" + value})) == 1; got != secret {
			t.Errorf("%s: a secret %v", name, got)
		}
	}
}

// A command can make an output that says it is as long as a disk and takes no room on it. It holds up nobody's list.
func TestAnOutputThatSaysTooMuch(t *testing.T) {
	s, id := put(t, "1 failed\n", nil)
	out, err := os.OpenFile(filepath.Join(s.jobs, id, "out.log"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if _, err := out.WriteAt([]byte("2 failed\n"), 1<<30); err != nil { // two holes, and a keeper makes only one
		t.Fatal(err)
	}
	if err := out.Truncate(4 << 40); err != nil {
		t.Skip("a disk without files of this length:", err)
	}
	began := time.Now()
	if j := job(t, s, id); len(j.FailLines) != 2 || j.FailLines[0] != 1 {
		t.Errorf("%+v", j)
	}
	if got := read(t, s, id, from(0)); !strings.HasPrefix(got.Text, "1 failed\n") {
		t.Errorf("%.100q", got.Text)
	}
	t.Logf("a list and a reading in %v", time.Since(began).Round(time.Millisecond))
}

// With every value masked a failure read `Expected: "[redacted]/orders"`: only what is secret is replaced.
func TestPlainValuesStay(t *testing.T) {
	output := `FAIL src/orders/create.test.ts
    Expected: "http://localhost:3000/orders"
    Received: "http://localhost:3001/orders"
      at Object.toBe (/work/shop/app/src/orders/create.test.ts:41:23)
    database "shop_test" does not exist, user postgres at localhost:5432 (development), key SPACE/keys/mail.json
`
	files := map[string]string{
		".env": `NODE_ENV=development
APP_NAME=shop_test
DATABASE_URL=postgres://postgres:postgres@localhost:5432/shop_test
DB_HOST=localhost
DB_PASSWORD=postgres
API_URL=http://localhost:3000
AUTH_URL=http://localhost:3001/orders
AUTH_TRUST_HOST=true
SESSION_COOKIE=./app/src/orders
MAIL_CREDENTIALS=SPACE/keys/mail.json
TOKEN=short
`, "other.txt": "SECRET=development\n"}
	s, id := put(t, output, files)
	if err := os.WriteFile(filepath.Join(s.o.Spaces[0], "secret.env"), []byte("KEY_TOKEN=Expected:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(s.o.Spaces[0], "keys")
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(s.o.Spaces[0], ".env"), filepath.Join(s.jobs, id, "out.log")} {
		b, err := os.ReadFile(name)
		if err == nil {
			err = os.WriteFile(name, []byte(strings.ReplaceAll(string(b), "SPACE", s.o.Spaces[0])), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(keys, "mail.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(strings.ReplaceAll(output, "SPACE", s.o.Spaces[0]), "Expected:", "[redacted]", 1) // a word that somebody made his secret
	if out := read(t, s, id, contract.JobRead{}); out.Text != want {
		t.Errorf("%s\nwant\n%s", out.Text, want)
	}
}

// A job outside of every space that the store was told of: its project's environment files count.
func TestSecretsOfAProjectOutsideTheSpaces(t *testing.T) {
	base := t.TempDir()
	app := filepath.Join(base, "shop", "packages", "api")
	if err := errors.Join(os.MkdirAll(app, 0o700), os.Mkdir(filepath.Join(base, "shop", ".git"), 0o700),
		os.WriteFile(filepath.Join(base, "shop", ".env"), []byte("API_TOKEN=secret-of-the-shop\n"), 0o600),
		os.WriteFile(filepath.Join(base, ".env"), []byte("API_TOKEN=secret-of-another\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	s := New(filepath.Join(base, "jobs"), Options{Spaces: []string{filepath.Join(base, "elsewhere")}})
	id := storetest.Put(t, s.jobs, contract.JobRecord{Command: "npm test", Cwd: app}, "secret-of-the-shop secret-of-another\n", storetest.Ended(time.Now(), 0))
	if out := read(t, s, id, contract.JobRead{}); out.Text != "[redacted] secret-of-another\n" {
		t.Errorf("%q", out.Text)
	}
	// Around a folder that is gone the values are known still. One that no program can have been in has none: else a record that
	// somebody wrote with 48,000 levels would cost a look at each of them.
	for dir, want := range map[string]int{filepath.Join(resolved(app), "gone", "too"): 2, filepath.Join(resolved(app), strings.Repeat("a/", 48_000)): 0} {
		if got := fileSecrets(dir, []string{base}); len(got) != want {
			t.Errorf("%d values around %.200s, want %d", len(got), dir, want)
		}
	}
	for _, c := range []struct{ dir, space, want string }{
		{app, "", filepath.Join(base, "shop")},
		{app, base, filepath.Join(base, "shop")},
		{app, filepath.Join(base, "shop"), filepath.Join(base, "shop")},
		{app, filepath.Join(base, "shop", "packages"), app}, // the folder with .git is above the space
		{base, "", base},
	} {
		if got := Project(c.dir, c.space); got != c.want {
			t.Errorf("the project of %s in %s is %s, want %s", c.dir, c.space, got, c.want)
		}
	}
}

// `cd packages/api && npm test` works in another folder than the one it was started in: the secrets of both count.
func TestSecretsWhereTheCommandGoes(t *testing.T) {
	s, _ := put(t, "", map[string]string{".env": "API_TOKEN=secret-of-the-space\n"})
	space := s.o.Spaces[0]
	api := filepath.Join(space, "app", "the api")
	if err := errors.Join(os.Mkdir(api, 0o700), os.WriteFile(filepath.Join(space, "app", ".env"), []byte("API_TOKEN=secret-of-the-app\n"), 0o600),
		os.WriteFile(filepath.Join(api, ".env"), []byte("API_TOKEN=secret-of-the-api\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	const text = "secret-of-the-api secret-of-the-app secret-of-the-space\n"
	for command, want := range map[string]string{
		"npm test":                        "secret-of-the-api [redacted] [redacted]\n",
		`cd "the api" && npm test`:        "[redacted] [redacted] [redacted]\n",
		"cd '" + api + "' && npm test -s": "[redacted] [redacted] [redacted]\n",
		"cd /none && npm test":            "secret-of-the-api [redacted] [redacted]\n",
		"cd":                              "secret-of-the-api [redacted] [redacted]\n",
	} {
		rec := contract.JobRecord{Command: command, Cwd: filepath.Join(space, "app")}
		if out := read(t, s, storetest.Put(t, s.jobs, rec, text, storetest.Ended(time.Now(), 0)), contract.JobRead{}); out.Text != want {
			t.Errorf("%s: %q, want %q", command, out.Text, want)
		}
	}
}

// Whatever stands in the place of an environment file: nobody follows it out of the space, and nobody waits for it.
func TestOpensOnlyPlainEnvironmentFiles(t *testing.T) {
	s, id := put(t, "secret-in-a-link secret-in-the-app secret-of-the-first-checkout\n", map[string]string{"app/.env": "API_TOKEN=secret-in-the-app\n"})
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(elsewhere, []byte("API_TOKEN=secret-in-a-link\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app, first := filepath.Join(s.o.Spaces[0], "app"), filepath.Join(s.o.Spaces[0], "first")
	if err := errors.Join(os.Symlink(elsewhere, filepath.Join(app, ".env.link")), os.Symlink(filepath.Join(app, "none"), filepath.Join(app, ".env.gone")),
		os.Mkdir(first, 0o700), os.WriteFile(filepath.Join(first, ".env"), []byte("API_TOKEN=secret-of-the-first-checkout\n"), 0o600),
		os.Symlink("../first/.env", filepath.Join(app, ".env.local")), os.Symlink(".env.pipe", filepath.Join(app, ".env.to-the-pipe"))); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(app, ".env.pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(app, ".env.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	waits := time.AfterFunc(20*time.Second, func() { panic("somebody waits for a named pipe") })
	defer waits.Stop()
	if out := read(t, s, id, contract.JobRead{}); out.Text != "secret-in-a-link [redacted] [redacted]\n" {
		t.Errorf("%q", out.Text)
	}
}
