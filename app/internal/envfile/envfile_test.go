package envfile

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A key as openssl writes an encrypted one, with lines that look like assignments.
const pem = "-----BEGIN PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK_Info: AES-128-CBC,00\n\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj\nsecretLine=\nabcd==\n-----END PRIVATE KEY-----\n"

// Each text as the dotenv package reads it: its README ("Multiline Values", "Comments") and its LINE expression.
var reads = []struct {
	name, text string
	want       map[string]string
}{
	{"plain", "BASIC=basic\n", map[string]string{"BASIC": "basic"}},
	{"nothing", "", map[string]string{}},
	{"no line end", "A=1\nB=2", map[string]string{"A": "1", "B": "2"}},
	{"line ends of Windows", "A=1\r\nB='x\r\ny'\r\nC=3\r\n", map[string]string{"A": "1", "B": "x\ny", "C": "3"}},
	{"line ends of an old Mac", "A=1\rB=2\r", map[string]string{"A": "1", "B": "2"}},
	{"a byte order mark", "\ufeffA=1\nB=2\n", map[string]string{"A": "1", "B": "2"}},
	{"export", "export A=1\n  export\tB = 2\n", map[string]string{"A": "1", "B": "2"}},
	{"spaces", "  A =  a b  \n", map[string]string{"A": "a b"}},
	{"a colon", "A: 1\nB:2\nC : 3\n", map[string]string{"A": "1"}},
	{"dots and dashes", "a.b-c=1\n", map[string]string{"a.b-c": "1"}},
	{"empty", "A=\nB=''\nC=\"\"\nD= # none\n", map[string]string{"A": "", "B": "", "C": "", "D": ""}},
	{"comments", "# A=0\nSECRET_KEY=here # comment\nSECRET_HASH=\"with-a-#-hash\"\nCUT=a#b\n", map[string]string{"SECRET_KEY": "here", "SECRET_HASH": "with-a-#-hash", "CUT": "a"}},
	{"quotes", "A='a \"b\"'\nB=\"it's\"\nC=`\"it's\"`\n", map[string]string{"A": `a "b"`, "B": "it's", "C": `"it's"`}},
	{"JSON in quotes", "A=\"{\"a\": \"b\"}\"\nB='{\"a\": 1}'\nC=3\n", map[string]string{"A": `{"a": "b"}`, "B": `{"a": 1}`, "C": "3"}},
	{"several lines", "A=\"one\ntwo\" # more\nB=`x\ny=1`\n", map[string]string{"A": "one\ntwo", "B": "x\ny=1"}},
	{"written line ends", `A="one\ntwo"` + "\n" + `B='one\ntwo'` + "\n", map[string]string{"A": "one\ntwo", "B": `one\ntwo`}},
	{"a quote with a backslash", `A="say \"hi\""` + "\n" + `B="C:\dir\"` + "\nC=3\n", map[string]string{"A": `say \"hi\"`, "B": `C:\dir\`, "C": "3"}},
	{"several lines and a backslash before the last quote", "A=\"one\ntwo\\\"\nB=2\n", map[string]string{"A": "one\ntwo\\", "B": "2"}},
	{"twice", "A=1\nB=2\nA=3\n", map[string]string{"A": "3", "B": "2"}},
	{"an address", "URL=postgres://u:p@h:5432/db?a=b\n", map[string]string{"URL": "postgres://u:p@h:5432/db?a=b"}},
	{"no assignment", "hello\n[section]\nA\nB-1\n=x\n", map[string]string{}},
	{"a key in quotes", "K=\"" + strings.TrimSpace(pem) + "\"\nA=1\n", map[string]string{"K": strings.TrimSpace(pem), "A": "1"}},
	// Here the package reads the lines of the key for themselves; we take them as one.
	{"a key without quotes", "K=" + pem + "A=1\n", map[string]string{"K": "-----BEGIN PRIVATE KEY-----", "A": "1"}},
	{"a key alone", pem + "A=1\n", map[string]string{"A": "1"}},
}

func TestReadsAsTheToolsDo(t *testing.T) {
	for _, c := range reads {
		f, got := Parse([]byte(c.text)), map[string]string{}
		for n := range f.last() {
			got[n], _ = f.Get(n)
		}
		if !maps.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if string(f.bytes()) != c.text {
			t.Errorf("%s: written back as %q", c.name, f.bytes())
		}
	}
	if names := Parse([]byte("B=1\nA=2\nB=3\n")).Names(); !slices.Equal(names, []string{"B", "A"}) {
		t.Errorf("names %q: each once, in the file's order", names)
	}
	if _, ok := Parse([]byte("A=1\n")).Get("B"); ok {
		t.Error("a name that is not there has a value")
	}
}

// Whatever a file holds, no byte of it changes and nothing breaks (D-541).
func FuzzEveryByteStays(f *testing.F) {
	for _, c := range reads {
		f.Add([]byte(c.text), []byte("A=9\nNEW=1\n"))
	}
	f.Add([]byte("A=\"open\nB=2"), []byte("A='\n\r\n\r"))
	f.Add([]byte(Mark+"\n"+Mark+"\nA=1"), []byte(Mark))
	f.Add([]byte{0xff, '=', 0, '\n'}, []byte("\ufeff"))
	f.Fuzz(func(t *testing.T, file, next []byte) {
		if got := Parse(file).bytes(); string(got) != string(file) {
			t.Fatalf("%q written back as %q", file, got)
		}
		merged := Merge(next, OwnOf(file, next))
		// Not with quotes: a stray one in each file becomes a pair, for every tool that reads them joined.
		if again := Merge(next, OwnOf(merged, next, next)); string(again) != string(merged) && !strings.ContainsAny(string(file)+string(next), "\"'`") {
			t.Fatalf("file %q, next %q: merged %q, then %q", file, next, merged, again)
		}
		TakeBack(file, next)
	})
}

// No line of a key is a name that the router would get (D-541), however the key was pasted.
func TestNoLineOfAKeyIsAName(t *testing.T) {
	body := "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj\nsecretLine=\nabcd==\n"
	wrap76 := strings.Repeat("eyJ0eXBlIjoi", 6) + "abcd\n"
	const key64 = "Cl3ZUQk4N30iA2CawdgWPxLcERHaQiMzLLzuLfCEcmQ=" // as `openssl rand -base64 32` writes one
	for name, text := range map[string]string{
		"bare":                    "A=1\n" + pem + "B=2\n",
		"bare, after its name":    "A=1\nKEY=\n" + pem + "B=2\n",
		"as a value":              "A=1\nKEY=" + pem + "B=2\n",
		"in quotes":               "A=1\nKEY=\"" + pem + "\"\nB=2\n",
		"an open quote":           "A=1\nKEY=\"" + pem + "B=2\n",
		"an open quote, later on": "A=1\nKEY='" + pem + "B='2'\n",
		"cut off":                 "A=1\nKEY=-----BEGIN PRIVATE KEY-----\n" + body,
		"bare and cut off":        "A=1\n-----BEGIN PRIVATE KEY-----\n" + body,
		"line ends of Windows":    strings.ReplaceAll("A=1\nKEY="+pem+"B=2\n", "\n", "\r\n"),
		"wrapped base64":          "A=1\nKEY=" + wrap76 + wrap76 + "secretLine=\nB=2\n",
		"wrapped base64, two":     "A=1\nKEY=" + wrap76 + "abcd==\nB=2\n",
		"base64 below its name":   "A=1\nKEY=\n" + key64 + "\nB=2\n",
		"base64 below a comment":  "A=1\n# the key\n" + key64,
		"base64 in a list":        "A=1\nKEY=(\n" + key64 + "\n)\nB=2\n",
		"base32 below its name":   "A=1\nKEY=\nMFRGGZDFMZTWQ2LKMFRGGZDF====\nB=2\n",
		"base32 in small letters": "A=1\nKEY=\nmfrggzdfmztwq2lkmfrggzdf=\nB=2\n",
	} {
		names := Parse([]byte(text)).Names()
		for _, n := range names {
			if n != "A" && n != "B" && n != "KEY" {
				t.Errorf("%s: %q is listed as a name", name, n)
			}
		}
		if !slices.Contains(names, "A") {
			t.Errorf("%s: names %q", name, names)
		}
	}
	// A name without a value is not listed, since the end of a secret reads like one, and nothing is lost by it.
	long := "SECRET=" + strings.Repeat("0a", 32) + "\nSENTRY_DSN=\nEMPTY=\"\"\nPAD==\n"
	if names := Parse([]byte(long)).Names(); !slices.Equal(names, []string{"SECRET"}) {
		t.Errorf("names %q", names)
	}
}

func TestListed(t *testing.T) {
	if got := Listed([]string{"B", "a.b", "A", "B", "x-y", "1A", strings.Repeat("A", contract.ValueNameMaxChars+1)}); !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("listed %q", got)
	}
	if got := Listed(nil); got == nil || len(got) != 0 {
		t.Errorf("nothing is listed as %#v, want an empty list", got)
	}
	var many []string
	for i := range contract.ValueNamesMax + 5 {
		many = append(many, fmt.Sprintf("N%05d", i))
	}
	if got := Listed(many); len(got) != contract.ValueNamesMax || got[0] != "N00000" {
		t.Errorf("listed %d names from %q", len(got), got[0])
	}
}

func own(kv ...string) Own {
	o := Own{}
	for i := 0; i < len(kv); i += 2 {
		o[kv[i]] = &kv[i+1]
	}
	return o
}

func texts(o Own) map[string]string {
	out := map[string]string{}
	for k, v := range o {
		if out[k] = "(taken out)"; v != nil {
			out[k] = *v
		}
	}
	return out
}

// Whose is a value (values.md §6.2)? given: the texts that may stand on the disk.
func TestOwnOf(t *testing.T) {
	gone := func(name string) Own { return Own{name: nil} }
	for _, c := range []struct {
		name, file, next string
		given            []string
		want             Own
	}{
		{"as the next text has it", "A=1\n", "A=1\n", nil, Own{}},
		{"as the given text has it", "A=1\n", "A=2\n", []string{"A=1\n"}, Own{}},
		{"as the text whose write was cut has it", "A=2\n", "A=3\n", []string{"A=1\n", "A=2\n"}, Own{}},
		{"with another line end only", "A=1\r\n", "A=2\n", []string{"A=1"}, Own{}},
		{"none has it so", "A=mine\n", "A=2\n", []string{"A=1\n"}, own("A", "A=mine")},
		{"copied there by hand, before anything was given", "A=1\nB=mine\nC=\n", "A=1\nB=2\nC=3\n", nil, own("B", "B=mine")},
		{"emptied there", "A=\n", "A=2\n", []string{"A=1\n"}, own("A", "A=")},
		{"empty there and never given", "A=\n", "A=2\n", []string{"B=1\n"}, gone("B")},
		{"empty there, and nobody has it", "A=\nB=1\n", "B=1\n", []string{"B=1\n"}, own("A", "A=")},
		{"a name that no text has", "A=1\nZ=9\n", "A=1\n", []string{"A=1\n"}, own("Z", "Z=9")},
		{"taken out there", "B=1\n", "A=1\nB=1\n", []string{"A=1\nB=1\n"}, gone("A")},
		{"taken out there, and gone from the next text", "B=1\n", "B=1\n", []string{"A=1\nB=1\n"}, gone("A")},
		{"missing, and only the cut text has it", "A=1\n", "A=1\nB=2\n", []string{"A=1\n", "A=1\nB=2\n"}, Own{}},
		{"missing, and only the text before has it", "A=1\n", "A=1\n", []string{"A=1\nB=2\n", "A=1\n"}, Own{}},
		{"missing, and nothing was given", "", "A=1\n", nil, Own{}},
		{"written in another way", "A = 1\n", "A=2\n", []string{"A=1\n"}, Own{}},
		{"written in another way, with quotes, export and a comment", "export A=\"1\" # x\n", "A=2\n", []string{"A=1\n"}, Own{}},
		{"written in another way, as the next text has it", "A='2'\n", "A=2\n", []string{"A=1\n"}, Own{}},
		{"another value in quotes", "A=\"1 \"\n", "A=2\n", []string{"A=1\n"}, own("A", "A=\"1 \"")},
		{"the last one counts", "A=1\nA=mine\n", "A=1\n", []string{"A=1\n"}, own("A", "A=mine")},
		{"the last one is the given one", "A=old\nA=1\n", "A=2\n", []string{"A=1\n"}, Own{}},
		{"made there", Mark + "\nA=RANDOM\nB=1\n", "A=1\nB=1\n", []string{"A=1\nB=1\n"}, own("A", Mark+"\nA=RANDOM")},
		{"several lines", "A=\"x\ny\"\n", "A=\"x\nz\"\n", []string{"A=\"x\nz\"\n"}, own("A", "A=\"x\ny\"")},
	} {
		var given [][]byte
		for _, g := range c.given {
			given = append(given, []byte(g))
		}
		if got := OwnOf([]byte(c.file), []byte(c.next), given...); !reflect.DeepEqual(texts(got), texts(c.want)) {
			t.Errorf("%s: own %q, want %q", c.name, texts(got), texts(c.want))
		}
	}
}

func TestMerge(t *testing.T) {
	next := "# the shop\nA=1\n\nB=2 # two\nA=11\nC=3"
	for _, c := range []struct {
		name string
		own  Own
		want string
	}{
		{"nothing of its own", Own{}, next},
		{"in its place, with its mark", own("B", Mark+"\nB=mine"), "# the shop\nA=1\n\n" + Mark + "\nB=mine\nA=11\nC=3"},
		{"the assignment that counts", own("A", "A=mine"), "# the shop\nA=1\n\nB=2 # two\nA=mine\nC=3"},
		{"taken out, every one of them", Own{"A": nil}, "# the shop\n\nB=2 # two\nC=3"},
		{"names the text does not have", own("Z", "Z=1", "Y", "Y=2"), next + "\nY=2\nZ=1\n"},
		{"taken out and not in the text", Own{"Z": nil}, next},
	} {
		if got := string(Merge([]byte(next), c.own)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := string(Merge([]byte("A=1\r\nB=2"), own("Z", "Z=1"))); got != "A=1\r\nB=2\r\nZ=1\r\n" {
		t.Errorf("line ends of Windows: %q", got)
	}
	if got := string(Merge([]byte(Mark+"\nA=1\nB=2\n"), own("A", "A=mine"))); got != "A=mine\nB=2\n" {
		t.Errorf("a mark that came with the text: %q", got)
	}
}

// A machine's own values live through every text that comes, and a merge that is done again changes nothing.
func TestOwnValuesSurvive(t *testing.T) {
	given := "A=1\nDB_PASSWORD=from-the-computer\nGONE=1\nLAST=1\n"
	made, names, err := Make([]byte(given), []string{"DB_PASSWORD"}, true)
	if err != nil || !slices.Equal(names, []string{"DB_PASSWORD"}) {
		t.Fatalf("made %q %v", names, err)
	}
	password, _ := Parse(made).Get("DB_PASSWORD")
	file := strings.Replace(string(made), "GONE=1\n", "", 1) + "ONLY_HERE=yes\n"
	for i := range 10 {
		next := fmt.Sprintf("# text %d\nNEW_%d=1\nDB_PASSWORD=from-the-computer-%d\nA=%d\nGONE=%d\n", i, i, i, i, i)
		merged := Merge([]byte(next), OwnOf([]byte(file), []byte(next), []byte(given)))
		if again := Merge([]byte(next), OwnOf(merged, []byte(next), []byte(next))); string(again) != string(merged) {
			t.Fatalf("text %d: a second merge changed %q to %q", i, merged, again)
		}
		file, given = string(merged), next
		f := Parse(merged)
		if v, _ := f.Get("DB_PASSWORD"); v != password || !strings.Contains(file, Mark+"\nDB_PASSWORD="+password+"\n") {
			t.Fatalf("text %d: the machine's password is gone: %q", i, file)
		}
		if v, _ := f.Get("A"); v != fmt.Sprint(i) {
			t.Fatalf("text %d: A does not follow the computer: %q", i, file)
		}
		if v, _ := f.Get("ONLY_HERE"); v != "yes" || slices.Contains(f.Names(), "GONE") || slices.Contains(f.Names(), "LAST") {
			t.Fatalf("text %d: %q", i, file)
		}
		again, names, err := Make(merged, []string{"DB_PASSWORD"}, true)
		if err != nil || len(names) != 0 || string(again) != file {
			t.Fatalf("text %d: made again %q %v", i, names, err)
		}
	}
}

func TestTakeBack(t *testing.T) {
	given := "# Stripe: sk_old\nA=1\n\nB=2\n" + pem
	for _, c := range []struct {
		name, file, rest string
		empty            bool
	}{
		{"as given", given, "\n", true},
		{"with values of its own", "# Stripe: sk_old\nA=1\n\nB=mine\n" + pem + "Z=9\n", "\nB=mine\nZ=9\n", false},
		{"its own mark stays with its value", "A=1\n" + Mark + "\nB=RANDOM\n", Mark + "\nB=RANDOM\n", false},
		{"only a comment of its own", "A=1\n# mine\n", "# mine\n", true},
		{"a key of its own", "A=1\n-----BEGIN X-----\nabc\n-----END X-----\n", "-----BEGIN X-----\nabc\n-----END X-----\n", false},
		{"from a text whose write was cut", "A=1\nB=3\n", "", true},
		{"written in another way", "export A=\"1\" # x\nB = 2\nC=mine\n", "C=mine\n", false},
		{"nothing there", "", "", true},
	} {
		rest, empty := TakeBack([]byte(c.file), []byte(given), []byte("B=3\n"))
		if string(rest) != c.rest || empty != c.empty {
			t.Errorf("%s: rest %q empty %v, want %q %v", c.name, rest, empty, c.rest, c.empty)
		}
	}
}

func TestMake(t *testing.T) {
	file := "A=\nB=set\nC= # to fill\nexport D=\"\"\nE='x\ny' # e\nF=#none\n"
	names := []string{"A", "B", "C", "D", "E", "F", "NEW", "A"}

	out, made, err := Make([]byte(file), names, false)
	if err != nil || !slices.Equal(made, []string{"A", "C", "D", "F", "NEW"}) || strings.Contains(string(out), Mark) {
		t.Fatalf("on a computer: made %q %v", made, err)
	}
	f, seen := Parse(out), map[string]bool{}
	for _, n := range made {
		v, _ := f.Get(n)
		if len(v) < 26 || seen[v] { // 26 characters of base32 hold 130 bits
			t.Errorf("%s got %d characters, or a value twice", n, len(v))
		}
		seen[v] = true
	}
	if b, _ := f.Get("B"); b != "set" || !strings.Contains(string(out), " # to fill\n") || !strings.Contains(string(out), "export D=") || !strings.Contains(string(out), " #none\n") {
		t.Errorf("on a computer: %q", out)
	}
	if again, made, _ := Make(out, names, false); len(made) != 0 || string(again) != string(out) {
		t.Errorf("on a computer, again: made %q", made)
	}

	out, made, err = Make([]byte(file), names, true)
	if err != nil || !slices.Equal(made, names[:7]) || strings.Count(string(out), Mark+"\n") != 7 || strings.Contains(string(out), "x\ny") {
		t.Fatalf("on a machine: made %q %v, %q", made, err, out)
	}
	if again, made, _ := Make(out, names, true); len(made) != 0 || string(again) != string(out) {
		t.Errorf("on a machine, again: made %q", made)
	}

	// A file whose quote never ends must not grow at every start.
	open, _, _ := Make([]byte("A=\"open\nB=2"), []string{"NEW"}, true)
	if again, made, _ := Make(open, []string{"NEW"}, true); len(made) != 0 || string(again) != string(open) {
		t.Errorf("behind an open quote: made %q again", made)
	}
	if out, _, _ := Make([]byte("B=2"), []string{"B"}, true); !strings.HasPrefix(string(out), Mark+"\nB=") {
		t.Errorf("a file of one line without a line end: %q", out)
	}
	if out, made, err := Make(nil, []string{"OK", "DB_PASSWORD=hunter2"}, true); err == nil || out != nil || made != nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("a value given for a name: %q %v", made, err)
	}
}
