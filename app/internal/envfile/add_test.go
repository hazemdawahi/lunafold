package envfile

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

const from = "# From MacBook-Pro (Lunafold)"

// values.md §10.5: only names that are missing are added, below one line that says from where, and no byte changes.
func TestAdd(t *testing.T) {
	for name, tc := range map[string]struct {
		file, text, want string
		differ           []string
		open             bool
	}{
		"nothing here":            {"", "A=1\nB=2\n", from + "\nA=1\nB=2\n", nil, false},
		"all here":                {"B=2\nA=1", "A=1\nB=2\n", "B=2\nA=1", nil, false},
		"one is missing":          {"# mine\nA=1\n", "# theirs\nA=1\n\nB=2 # why\n", "# mine\nA=1\n" + from + "\nB=2 # why\n", nil, false},
		"in the text's order":     {"M=1\n", "Z=1\nM=1\nA=1\n", "M=1\n" + from + "\nZ=1\nA=1\n", nil, false},
		"no end of line":          {"A=1", "B=2", "A=1\n" + from + "\nB=2\n", nil, false},
		"another value stays":     {"A=mine\n", "A=theirs\nB=2\n", "A=mine\n" + from + "\nB=2\n", []string{"A"}, false},
		"only another value":      {"A=mine\n", "A=theirs\n", "A=mine\n", []string{"A"}, false},
		"empty here is there":     {"A=\n", "A=1\n", "A=\n", []string{"A"}, false},
		"empty in the text":       {"A=1\n", "A=\nB=\n", "A=1\n" + from + "\nB=\n", []string{"A"}, false},
		"written in another way":  {"export A='1' # x\n", "A=1\n", "export A='1' # x\n", nil, false},
		"export and quotes":       {"A=1\n", "export B=\"x y\" # c\n", "A=1\n" + from + "\nexport B=\"x y\" # c\n", nil, false},
		"on several lines":        {"A=1\n", "K=\"one\ntwo\"\nB=2\n", "A=1\n" + from + "\nK=\"one\ntwo\"\nB=2\n", nil, false},
		"a key without quotes":    {"A=1\n", "K=-----BEGIN KEY-----\nabc=\n-----END KEY-----\nB=2\n", "A=1\n" + from + "\nK=-----BEGIN KEY-----\nabc=\n-----END KEY-----\nB=2\n", nil, false},
		"the last one counts":     {"A=1\nA=2\n", "A=2\nB=1\nB=2\n", "A=1\nA=2\n" + from + "\nB=2\n", nil, false},
		"Windows lines here":      {"A=1\r\n", "B=2\nC=3\n", "A=1\r\n" + from + "\r\nB=2\r\nC=3\r\n", nil, false},
		"Windows lines there":     {"A=1\n", "B=2\r\nC=3\r\n", "A=1\n" + from + "\nB=2\nC=3\n", nil, false},
		"a mark at the start":     {bom, bom + "B=2\n", bom + from + "\nB=2\n", nil, false},
		"in a comment is not":     {"# B=2\n", "B=2\n", "# B=2\n" + from + "\nB=2\n", nil, false},
		"the end of a secret":     {"abc==\n", "abc=\n", "abc==\n", nil, false},
		"an open quote here":      {"A=\"mine\n", "B=2\n", "A=\"mine\n", nil, true},
		"an open quote there":     {"A=1\n", "B=\"2\nC=3\n", "A=1\n", nil, true},
		"an open key here":        {"A=-----BEGIN KEY-----\nabc\n", "B=2\n", "A=-----BEGIN KEY-----\nabc\n", nil, true},
		"a quote in the middle":   {"A=it's\n", "B=2\n", "A=it's\n" + from + "\nB=2\n", nil, false},
		"would end a quote above": {"A=\"x\\\"\n", "B=\" # c\"\n", "A=\"x\\\"\n", nil, true},
	} {
		out, differ, err := Add([]byte(tc.file), []byte(tc.text), from, nil)
		if string(out) != tc.want || !slices.Equal(differ, tc.differ) || errors.Is(err, ErrOpen) != tc.open || err != nil && !tc.open {
			t.Errorf("%s: %q %q %v, want %q %q", name, out, differ, err, tc.want, tc.differ)
		}
		if there := name == "an open quote there"; errors.Is(err, ErrOpenText) != there {
			t.Errorf("%s: %v does not say whose quote it is", name, err)
		}
	}
	out, differ, err := Add([]byte("A=1\n"), []byte("A=2\nB=2\nC=3\n"), from, func(name string) bool { return name != "C" })
	if want := "A=1\n" + from + "\nC=3\n"; string(out) != want || !slices.Equal(differ, []string{"A"}) || err != nil {
		t.Errorf("a name that stays out: %q %q %v, want %q", out, differ, err, want)
	}
}

// Whatever the two files are: what is here stays byte by byte and says the same, each missing name says what the text says,
// and a second time adds nothing.
func FuzzAdd(f *testing.F) {
	for _, s := range []string{"", "A=1", "A=\"x\\\"\n", "B=\" # c\"\n", "export A='1\n2'\r\nB=\r\n", "K=-----BEGIN X\na=\n-----END X\n", bom + "A: 1\n",
		"A=`x`y\rB=2", "abc==\n", "A=\"{\"a\": \"b\"}\"\n", Mark + "\nA=1\n"} {
		f.Add([]byte(s), []byte("A=2\nB=\"3\n4\" # x\n"))
		f.Add([]byte("A=2\nB='3'\n"), []byte(s))
	}
	f.Fuzz(func(t *testing.T, file, text []byte) {
		was := bytes.Clone(file)
		out, differ, err := Add(file, text, from, nil)
		if !bytes.HasPrefix(out, was) || !bytes.Equal(file, was) {
			t.Fatalf("%q became %q", was, out)
		}
		if err != nil {
			if !bytes.Equal(out, was) || differ != nil {
				t.Fatalf("%v, and %q %q", err, out, differ)
			}
			return
		}
		here, comes, now := assigned(file), assigned(text), assigned(out)
		for name, p := range now {
			want, there := here[name]
			if !there {
				want = comes[name]
			}
			if p.same() != want.same() {
				t.Fatalf("%s is %q, want %q, in %q", name, p.same(), want.same(), out)
			}
			if c, both := comes[name]; slices.Contains(differ, name) && (!there || !both || c.same() == p.same()) {
				t.Fatalf("%s does not differ", name)
			}
		}
		if len(now) != len(here)+len(comes)-both(here, comes) {
			t.Fatalf("names are missing in %q", out)
		}
		if len(out) > len(was) && strings.Count(string(out[len(was):]), from) < 1 {
			t.Fatalf("nothing says where it came from: %q", out)
		}
		if again, _, err := Add(out, text, from, nil); err != nil || !bytes.Equal(again, out) {
			t.Fatalf("again: %q %v, was %q", again, err, out)
		}
	})
}

func both(a, b map[string]piece) (n int) {
	for name := range a {
		if _, is := b[name]; is {
			n++
		}
	}
	return n
}
