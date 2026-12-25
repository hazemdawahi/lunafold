package setupmerge

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestMergeJSON(t *testing.T) {
	for _, c := range []struct {
		name, base, mine, theirs, want string
		clashes                        string // the places, with a space between them
	}{
		{"nothing changed", `{"a":1}`, `{"a":1}`, `{"a":1}`, `{"a":1}`, ""},
		{"changed here", `{"a":1,"b":1}`, `{"a":2,"b":1}`, `{"a":1,"b":1}`, `{"a":2,"b":1}`, ""},
		{"changed there", `{"a":1,"b":1}`, `{"a":1,"b":1}`, `{"a":2,"b":1}`, `{"a":2,"b":1}`, ""},
		{"two values", `{"a":1,"b":1}`, `{"a":2,"b":1}`, `{"a":1,"b":2}`, `{"a":2,"b":2}`, ""},
		{"the same change", `{"a":1}`, `{"a":2}`, `{"a":2.0}`, `{"a":2.0}`, ""},
		{"two changes", `{"a":{"b":1}}`, `{"a":{"b":2}}`, `{"a":{"b":3}}`, `{"a":{"b":3}}`, "/a/b"},
		{"deleted here", `{"a":1,"b":1}`, `{"b":1}`, `{"a":1,"b":1}`, `{"b":1}`, ""},
		{"deleted there", `{"a":1,"b":1}`, `{"a":1,"b":1}`, `{"b":1}`, `{"b":1}`, ""},
		{"deleted here, changed there", `{"a":1}`, `{}`, `{"a":2}`, `{"a":2}`, ""},
		{"changed here, deleted there", `{"a":1}`, `{"a":2}`, `{}`, `{"a":2}`, ""},
		{"deleted here, one of its values changed there", `{"a":{"b":1,"c":1}}`, `{}`, `{"a":{"b":2,"c":1}}`, `{"a":{"b":2}}`, ""},
		{"an array is one value", `{"a":[1]}`, `{"a":[1,2]}`, `{"a":[1,3]}`, `{"a":[1,3]}`, "/a"},
		{"another kind here", `{"a":1}`, `{"a":{"b":1}}`, `{"a":1}`, `{"a":{"b":1}}`, ""},
		{"another kind here, changed there", `{"a":1}`, `{"a":{"b":1}}`, `{"a":2}`, `{"a":2}`, "/a"},
		{"new keys at the end", `{"b":1}`, `{"z":1,"b":1,"a":1}`, `{"c":1,"b":1}`, `{"c":1,"b":1,"z":1,"a":1}`, ""},
		{"null is a value", `{"a":null}`, `{}`, `{"a":null,"b":1}`, `{"b":1}`, ""},
		{"no base: joined, or a clash", ``, `{"a":1,"b":1}`, `{"b":2,"c":1}`, `{"b":2,"c":1,"a":1}`, "/b"},
		{"no base, nothing there", ``, `{"a":1}`, ``, "{\"a\":1}\n", ""},
		{"a strange key", `{}`, `{"d/~.\"é":{"":1}}`, `{"d/~.\"é":{"":2}}`, `{"d/~.\"é":{"":2}}`, `/d~1~0."é/`},

		{"set: both added", `{"allow":["a"]}`, `{"allow":["x","a"]}`, `{"allow":["y","a"]}`, `{"allow":["y","a","x"]}`, ""},
		{"set: both removed", `{"allow":["a","b","c"]}`, `{"allow":["b","c"]}`, `{"allow":["a","b"]}`, `{"allow":["b"]}`, ""},
		{"set: another order", `{"allow":["a","b"]}`, `{"allow":["b","a"]}`, `{"allow":["a","b"]}`, `{"allow":["a","b"]}`, ""},
		{"set: twice the same", `{"allow":[{"a":1,"b":2}]}`, `{"allow":[{"a":1,"b":2},{"b":2,"a":1}]}`, `{"allow":[{"a":1,"b":2}]}`, `{"allow":[{"a":1,"b":2}]}`, ""},
		{"set: twice the same, removed", `{"allow":["a","a","b"]}`, `{"allow":["b"]}`, `{"allow":["a","a","b"]}`, `{"allow":["b"]}`, ""},
		{"set: no base", ``, `{"allow":["a","b"]}`, `{"allow":["b","c"]}`, `{"allow":["b","c","a"]}`, ""},
		{"named: changed here", `{"hooks":{"h":[{"on":"p","do":1}]}}`, `{"hooks":{"h":[{"on":"p","do":2}]}}`, `{"hooks":{"h":[{"on":"q"},{"on":"p","do":1}]}}`, `{"hooks":{"h":[{"on":"q"},{"on":"p","do":2}]}}`, ""},
		{"named: two changes", `{"hooks":{"h":[{"on":"p","do":1}]}}`, `{"hooks":{"h":[{"on":"p","do":2}]}}`, `{"hooks":{"h":[{"on":"p","do":3}]}}`, `{"hooks":{"h":[{"on":"p","do":3}]}}`, "/hooks/h/p"},
		{"named: both added one", `{"hooks":{"h":[{"on":"q"}]}}`, `{"hooks":{"h":[{"on":"q"},{"on":"p","do":2}]}}`, `{"hooks":{"h":[{"on":"p","do":3},{"on":"q"}]}}`, `{"hooks":{"h":[{"on":"p","do":3},{"on":"q"},{"on":"p","do":2}]}}`, ""},
		{"named: both added the same", `{"hooks":{"h":[]}}`, `{"hooks":{"h":[{"on":"p","do":2}]}}`, `{"hooks":{"h":[{"do":2,"on":"p"}]}}`, `{"hooks":{"h":[{"do":2,"on":"p"}]}}`, ""},
		{"named: no base", ``, `{"hooks":{"h":[{"on":"p","do":2}]}}`, `{"hooks":{"h":[{"on":"p","do":3}]}}`, `{"hooks":{"h":[{"on":"p","do":3},{"on":"p","do":2}]}}`, ""},
		{"named: a name that is there twice names nothing", `{"hooks":{"h":[{"on":"p","do":1}]}}`, `{"hooks":{"h":[{"on":"p","do":1},{"on":"p","do":2}]}}`, `{"hooks":{"h":[{"on":"p","do":3}]}}`, `{"hooks":{"h":[{"on":"p","do":3},{"on":"p","do":2}]}}`, ""},

		{"unit: one value", `{"servers":{"s":{"run":"a","args":[1]}}}`, `{"servers":{"s":{"run":"b","args":[1]}}}`, `{"servers":{"s":{"run":"a","args":[2]}}}`, `{"servers":{"s":{"run":"a","args":[2]}}}`, "/servers/s"},
		{"unit: what is in it by key", `{"servers":{"s":{"run":"a","env":{"K":"1","L":"1"}}}}`, `{"servers":{"s":{"run":"b","env":{"K":"2","L":"1"}}}}`, `{"servers":{"s":{"run":"a","env":{"K":"1"}}}}`, `{"servers":{"s":{"run":"b","env":{"K":"2"}}}}`, ""},
		{"unit: deleted here", `{"servers":{"s":{"run":"a","env":{"K":"1"}}}}`, `{}`, `{"servers":{"s":{"run":"a","env":{"K":"1"}}}}`, `{}`, ""},
		{"unit: deleted here, changed inside there: all of it stays", `{"servers":{"s":{"run":"a","env":{"K":"1"}}}}`, `{}`, `{"servers":{"s":{"run":"a","env":{"K":"2"}}}}`, `{"servers":{"s":{"run":"a","env":{"K":"2"}}}}`, ""},
		{"unit: the newer one, without a clash", `{"plugins":{"p":{"version":"1"}}}`, `{"plugins":{"p":{"version":"3"}}}`, `{"plugins":{"p":{"version":"2"}}}`, `{"plugins":{"p":{"version":"3"}}}`, ""},
		{"unit: theirs is newer", `{"plugins":{"p":{"version":"1"}}}`, `{"plugins":{"p":{"version":"2"}}}`, `{"plugins":{"p":{"version":"3"}}}`, `{"plugins":{"p":{"version":"3"}}}`, ""},
		{"unit: the newer one, in a list", `{"plugins":{"p":[{"version":"1"}]}}`, `{"plugins":{"p":[{"version":"3"}]}}`, `{"plugins":{"p":[{"version":"2"}]}}`, `{"plugins":{"p":[{"version":"3"}]}}`, ""},

		{"the last one deleted here: what held it stays", `{"servers":{"s":{"run":"a"}},"allow":["x"]}`, `{"servers":{},"allow":[]}`, `{"servers":{"s":{"run":"a"}},"allow":["x"]}`, `{"servers":{},"allow":[]}`, ""},
		{"the last one deleted here, with what held it", `{"a":1,"servers":{"s":{"run":"a"}},"allow":["x"]}`, `{"a":1}`, `{"a":1,"servers":{"s":{"run":"a"}},"allow":["x"]}`, `{"a":1}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := []byte(c.base)
			got, clashes := merge(t, Base{base, base}, []byte(c.mine), []byte(c.theirs), testSpec())
			var places []string
			for _, c := range clashes {
				if c.From != 0 || c.To != 0 {
					t.Errorf("lines in a JSON file: %v", c)
				}
				places = append(places, c.Path)
			}
			if string(got) != c.want || strings.Join(places, " ") != c.clashes {
				t.Errorf("got  %s, clashes %q\nwant %s, clashes %q", got, places, c.want, c.clashes)
			}
			checkMerge(t, base, []byte(c.mine), []byte(c.theirs), testSpec())
		})
	}
}

// The same in another writing is no change: the result is theirs, byte for byte.
func TestSameByMeaning(t *testing.T) {
	theirs := []byte("{\r\n  \"n\": 1.0,\r\n  \"s\": \"A/é\",\r\n  \"allow\": [\"x\", \"y\"],\r\n  \"o\": {\"a\": 100, \"b\": -0.0}\r\n}")
	mine := []byte(`{"o":{"b":0,"a":1E+2},"allow":["y","x","y"],"s":"\u0041\/\u00e9","n":10e-1,"empty":{"a":{}},"hooks":{"h":[]}}`)
	got, clashes := merge(t, Base{}, mine, theirs, testSpec())
	if !bytes.Equal(got, theirs) || clashes != nil {
		t.Errorf("got %q, %v", got, clashes)
	}
	for _, c := range [][2]string{
		{`9007199254740993`, `9007199254740992`}, {`0.1`, `0.10000000000000001`}, {`1e400`, `1e401`}, {`-1`, `1`},
		{`"1"`, `1`}, {`null`, `0`}, {`[1,2]`, `[2,1]`}, {`[{}]`, `[{"a":{}}]`}, {`"\ud83d"`, `"\ud83e"`}, {`"\ud83d"`, `"\ufffd"`},
		{`1e99999999999999999999`, `1e99999999999999999998`}, {`["a","b"]`, `["ab"]`}, {`"a\r\nb"`, `"a\nb"`},
	} {
		if says(t, []byte(`{"a":`+c[0]+`}`), []byte(`{"a":`+c[1]+`}`), testSpec()) {
			t.Errorf("%s says the same as %s", c[0], c[1])
		}
	}
}

func TestWriteBackKeepsTheStyle(t *testing.T) {
	for _, c := range []struct{ name, file, merged, want string }{
		{"two spaces, one line in it", "{\n  \"b\": 1,\n  \"list\": [1, 2],\n  \"o\": {\"x\": 1}\n}\n", `{"new":{"k":[1,{}]},"o":{"x":1,"y":{"z":2}},"b":2,"list":[1,2]}`,
			"{\n  \"b\": 2,\n  \"list\": [1, 2],\n  \"o\": {\"x\": 1, \"y\": {\"z\": 2}},\n  \"new\": {\n    \"k\": [\n      1,\n      {}\n    ]\n  }\n}\n"},
		{"a tab, CRLF, no last newline", "{\r\n\t\"a\": {\r\n\t\t\"b\": 1\r\n\t}\r\n}", "{\n  \"a\": {\n    \"b\": 1,\n    \"c\": {\n      \"d\": 1\n    }\n  }\n}\n",
			"{\r\n\t\"a\": {\r\n\t\t\"b\": 1,\r\n\t\t\"c\": {\r\n\t\t\t\"d\": 1\r\n\t\t}\r\n\t}\r\n}"},
		{"no space at all", `{"a":1,"allow":["x"]}`, "{\n  \"allow\": [\"x\", \"y\"],\n  \"o\": {\"p\": [1, 2]}\n}\n", `{"allow":["x","y"],"o":{"p":[1,2]}}`},
		{"a new last key after one that goes", "{\n    \"a\": 1,\n    \"b\": 2\n}\n", `{"a":1,"c":3}`, "{\n    \"a\": 1,\n    \"c\": 3\n}\n"},
		{"the first key goes", "{\n    \"a\": 1,\n    \"b\": 2\n}\n", `{"b":2}`, "{\n    \"b\": 2\n}\n"},
		{"the same values", "{ \"a\" : 1.0 , \"b\" : { } }", `{"a":1}`, "{ \"a\" : 1.0 , \"b\" : { } }"},
		{"all values go", "{\n  \"a\": 1\n}\n", `{}`, "{}\n"},
		{"the last ones go: what held them stays", `{"servers": {"s": {"run": "x"}}, "allow": ["z"]}`, `{"servers":{},"allow":[]}`, `{"servers": {}, "allow": []}`},
		{"the last ones go, and what held them", `{"a": 1, "servers": {"s": {"run": "x"}}, "allow": ["z"]}`, `{"a":1}`, `{"a": 1}`},
		{"an empty object", "{}\n", `{"a": {"b":[1,2]}}`, "{\"a\": {\"b\": [1, 2]}}\n"},
		{"an empty file", "", "{\n    \"a\": [1]\n}\n", "{\n    \"a\": [1]\n}\n"},
		{"the set keeps my order", `{"allow": ["c", "a", "b"]}`, `{"allow":["a","b","c","d"]}`, `{"allow": ["c", "a", "b", "d"]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := must[[]byte](t)(WriteBack([]byte(c.file), []byte(c.merged), testSpec()))
			if string(got) != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
			checkWritten(t, []byte(c.file), []byte(c.merged), testSpec())
		})
	}
}

func TestSharedLeavesOutWhatStays(t *testing.T) {
	for _, c := range []struct{ name, file, base, want string }{
		{"a value", `{"a":1,"line":"own x"}`, ``, `{"a":1}`},
		{"the base has one at its place", `{"a":1,"line":"own x"}`, `{"line":"shared"}`, `{"a":1,"line":"shared"}`},
		{"the base has one that stays by now", `{"a":1,"line":"own x"}`, `{"a":1,"line":"own x"}`, `{"a":1,"line":"own x"}`},
		{"a value gone is a delete", `{"a":1}`, `{"a":1,"line":"shared"}`, `{"a":1}`},
		{"an element", `{"allow":["own x","y"]}`, `{"allow":["z"]}`, `{"allow":["y"]}`},
		{"a named element", `{"hooks":{"h":[{"on":"p","do":"own"},{"on":"q"}]}}`, `{"hooks":{"h":[{"on":"p","do":"x"}]}}`, `{"hooks":{"h":[{"on":"q"},{"on":"p","do":"x"}]}}`},
		{"one with a shared element of its name hides nothing", `{"hooks":{"h":[{"on":"p","do":"own"},{"on":"p"}]}}`, `{"hooks":{"h":[{"on":"p","do":"x"}]}}`, `{"hooks":{"h":[{"on":"p"}]}}`},
		{"one without a name hides nothing", `{"a":1,"hooks":{"h":[{"on":"","do":"own"}]}}`, `{"hooks":{"h":[{"on":"p"}]}}`, `{"a":1,"hooks":{"h":[]}}`},
		{"one value in a unit", `{"servers":{"s":{"run":"x","env":{"K":"own"}}}}`, ``, `{"servers":{"s":{"run":"x","env":{}}}}`},
		{"a whole unit", `{"a":1,"servers":{"s":{"run":"own","env":{"K":"x"}}}}`, ``, `{"a":1,"servers":{}}`},
		{"an empty file", ``, `{"a":1}`, `{"a":1}`},
		{"a file made again", "{}\n", `{"a":1,"b":1,"c":1}`, `{"a":1,"b":1,"c":1}`},
		{"a file made again, with only what stays", `{"line":"own"}`, `{"a":1,"servers":{"s":{"run":"x"}}}`, `{"a":1,"servers":{"s":{"run":"x"}}}`},
		{"a file made again, with a new value", `{"new":2}`, `{"a":1,"allow":["x"]}`, `{"new":2,"a":1,"allow":["x"]}`},
		{"the same in another writing", "{\r\n\"a\": 1.0,\r\n\"line\": \"own\"}", `{"a":1}`, `{"a":1}`},
		{"line ends", "{\r\n  \"a\": 2\r\n}\r\n", `{"a":1}`, "{\n  \"a\": 2\n}\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := must[[]byte](t)(Shared([]byte(c.file), Base{Disk: []byte(c.base)}, testSpec()))
			if string(got) != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

// What was shared, and counts as a secret by now, goes out of the form, so that it goes out of what is stored too.
func TestSharedLeavesOutASecretOfTheBase(t *testing.T) {
	s := testSpec()
	s.Secret = s.Own
	for _, c := range []struct{ name, file, want string }{
		{"a value", `{"a":1,"line":"own x"}`, `{"a":1}`},
		{"all there was", `{"line":"own","servers":{"s":{"run":"own"},"t":{"run":"own"},"u":{"run":"own"}}}`, `{"servers":{}}`},
		{"in a unit", `{"servers":{"s":{"run":"x","env":{"K":"own","L":"1"}}}}`, `{"servers":{"s":{"run":"x","env":{"L":"1"}}}}`},
		{"an element", `{"allow":["own x","y"]}`, `{"allow":["y"]}`},
		{"a named element", `{"hooks":{"h":[{"on":"p","do":"own"},{"on":"q"}]}}`, `{"hooks":{"h":[{"on":"q"}]}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := Base{Disk: []byte(c.file), Stored: []byte(c.file)}
			form := must[[]byte](t)(Shared([]byte(c.file), base, s))
			if string(form) != c.want {
				t.Errorf("the form is %s, want %s", form, c.want)
			}
			if merged, clashes := merge(t, base, form, base.Stored, s); !says(t, merged, []byte(c.want), s) || clashes != nil {
				t.Errorf("stored %s, clashes %v", merged, clashes)
			}
			if next := must[[]byte](t)(WriteBack([]byte(c.file), form, s)); string(next) != c.file {
				t.Errorf("the file became %s", next)
			}
		})
	}
}

func TestWriteBackKeepsWhatStays(t *testing.T) {
	for _, c := range []struct{ name, file, merged, want string }{
		{"a value hides the shared one", `{"line":"own"}`, `{"line":"x","a":1}`, `{"line":"own","a":1}`},
		{"the shared one comes when it is gone", `{"a":1}`, `{"line":"x","a":1}`, `{"a":1,"line":"x"}`},
		{"a stored one that would stay here is not written", `{"line":"x"}`, `{"line":"own","b":"own","c":{"d":"own"}}`, `{"line":"x"}`},
		{"a hook group hides the one of its name", `{"hooks":{"h":[{"on":"p","do":"own"}]}}`, `{"hooks":{"h":[{"on":"p","do":"x"},{"on":"q"}]}}`, `{"hooks":{"h":[{"on":"p","do":"own"},{"on":"q"}]}}`},
		{"one without a name hides none", `{"hooks":{"h":[{"do":"own"}]}}`, `{"hooks":{"h":[{"on":"p"}]}}`, `{"hooks":{"h":[{"do":"own"},{"on":"p"}]}}`},
		{"in a unit", `{"servers":{"s":{"run":"x","env":{"K":"own","L":"1"}}}}`, `{"servers":{"s":{"run":"y","env":{"K":"2","M":"1"}}}}`, `{"servers":{"s":{"run":"y","env":{"K":"own","M":"1"}}}}`},
		{"a unit deleted elsewhere, with a value that stays", `{"servers":{"s":{"run":"x","env":{"K":"own"}},"t":{"run":"y"}}}`, `{}`, `{"servers":{"s":{"run":"x","env":{"K":"own"}}}}`},
		{"an object deleted elsewhere", `{"o":{"a":"own","b":1}}`, `{}`, `{"o":{"a":"own"}}`},
		{"an object that is another value elsewhere", `{"o":{"a":"own","b":1}}`, `{"o":5}`, `{"o":{"a":"own","b":1}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := must[[]byte](t)(WriteBack([]byte(c.file), []byte(c.merged), testSpec()))
			if string(got) != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
			checkWritten(t, []byte(c.file), []byte(c.merged), testSpec())
		})
	}
}

// The two parts of the base, step by step.
func TestTwoParts(t *testing.T) {
	s := testSpec()
	step := func(file, hub string, b Base) (next, merged string, after Base) {
		t.Helper()
		mine := must[[]byte](t)(Shared([]byte(file), b, s))
		m, clashes := merge(t, b, mine, []byte(hub), s)
		if len(clashes) > 0 {
			t.Fatalf("clashes %v", clashes)
		}
		w := must[[]byte](t)(WriteBack([]byte(file), m, s))
		return string(w), string(m), Base{Disk: must[[]byte](t)(Shared(w, Base{}, s)), Stored: m}
	}
	want := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: got %s, want %s", what, got, want)
		}
	}

	t.Run("the file changed between the commit and the write", func(t *testing.T) {
		_, hub, b := step(`{"a":1}`, `{"a":1}`, Base{})
		// Another computer stored b. The merge with c is stored, and then c changes here and d comes, before it is written.
		mine := must[[]byte](t)(Shared([]byte(`{"a":1,"c":1}`), b, s))
		_, hub, _ = step(`{"a":1,"c":1}`, `{"a":1,"b":1}`, b)
		want("stored", hub, `{"a":1,"b":1,"c":1}`)
		file, hub, _ := step(`{"a":1,"c":2,"d":1}`, hub, Base{Disk: mine, Stored: mine})
		want("stored then", hub, `{"a":1,"b":1,"c":2,"d":1}`)
		want("written then", file, `{"a":1,"c":2,"d":1,"b":1}`)
	})
	t.Run("a value that stays becomes one that does not", func(t *testing.T) {
		_, hub, b := step(`{"line":"own"}`, `{"line":"x"}`, Base{})
		want("stored", hub, `{"line":"x"}`)
		// x was never on this disk, so taking y would lose it without a word.
		mine := must[[]byte](t)(Shared([]byte(`{"line":"y"}`), b, s))
		merged, clashes := merge(t, b, mine, []byte(hub), s)
		want("stored then", string(merged), `{"line":"x"}`)
		if len(clashes) != 1 || clashes[0].Path != "/line" {
			t.Fatalf("clashes %v", clashes)
		}
	})
	t.Run("a shared value becomes one that stays, and back", func(t *testing.T) {
		_, hub, b := step(`{"line":"x"}`, `{"line":"x"}`, Base{})
		file, hub, b := step(`{"line":"own","a":1}`, hub, b)
		want("stored", hub, `{"line":"x","a":1}`)
		want("written", file, `{"line":"own","a":1}`)
		file, hub, b = step(`{"line":"own","a":1}`, `{"line":"y","a":1}`, b)
		want("written", file, `{"line":"own","a":1}`)
		file, hub, _ = step(`{"a":1}`, hub, b)
		want("stored in the end", hub, `{"line":"y","a":1}`)
		want("written in the end", file, `{"a":1,"line":"y"}`)
	})
	t.Run("a unit with a hidden value is deleted", func(t *testing.T) {
		hub := `{"a":1,"servers":{"s":{"run":"x","env":{"K":"theirs"}}}}`
		_, hub, b := step(`{"a":1,"servers":{"s":{"run":"x","env":{"K":"own"}}}}`, hub, Base{})
		want("stored", hub, `{"a":1,"servers":{"s":{"run":"x","env":{"K":"theirs"}}}}`)
		_, hub, _ = step(`{"a":1}`, hub, b)
		want("stored then", hub, `{"a":1}`)
	})
	t.Run("a reset file deletes nothing", func(t *testing.T) {
		hub := `{"a":1,"servers":{"s":{"run":"x"}}}`
		_, hub, b := step(hub, hub, Base{})
		file, after, _ := step(`{}`, hub, b)
		want("stored", after, hub)
		if !says(t, []byte(file), []byte(hub), s) {
			t.Fatalf("not filled again: %s", file)
		}
	})
}

// A program made the file again, or a person took values out of it.
func TestRefill(t *testing.T) {
	const three = `{"servers":{"s":{"run":"x"},"t":{"run":"y"}},"allow":["z"]}`
	s := testSpec()
	s.Routine = func(path []string) bool { return path[0] == "schema" }
	for _, c := range []struct{ name, file, base, want, places string }{
		{"missing", ``, three, three + "\n", "/servers/s /servers/t /allow/*"},
		{"nothing of it is left", `{"new":1,"line":"own"}`, three, `{"new":1,"line":"own","servers":{"s":{"run":"x"},"t":{"run":"y"}},"allow":["z"]}`, "/servers/s /servers/t /allow/*"},
		{"nothing is left, and empty objects", `{"servers":{},"allow":[]}`, three, `{"servers":{"s":{"run":"x"},"t":{"run":"y"}},"allow":["z"]}`, "/servers/s /servers/t /allow/*"},
		{"one is left", `{"allow":["z"]}`, three, `{"allow":["z"]}`, ""},
		{"only what every new file has is left", `{"schema":1}`, `{"schema":1,"servers":{"s":{"run":"x"}}}`, `{"schema":1,"servers":{"s":{"run":"x"}}}`, "/servers/s"},
		{"one has changed", `{"servers":{"s":{"run":"z"}}}`, three, `{"servers":{"s":{"run":"z"},"t":{"run":"y"}},"allow":["z"]}`, "/servers/t /allow/*"},
		{"the last two were taken out", `{"servers":{},"allow":[],"schema":1}`, `{"servers":{"s":{"run":"x"}},"allow":["z"],"schema":1}`, `{"servers":{},"allow":[],"schema":1}`, ""},
		{"one is gone with what held it", `{}`, `{"servers":{"s":{"run":"x"}}}`, `{"servers":{"s":{"run":"x"}}}`, "/servers/s"},
		{"the last setting was taken out", `{}`, `{"a":1}`, `{}`, ""},
		{"no base", `{"a":1}`, ``, `{"a":1}`, ""},
		{"nothing at all", ``, ``, ``, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := Base{Disk: []byte(c.base), Stored: []byte(c.base)}
			got, places, err := Refill([]byte(c.file), base, s)
			if err != nil || strings.TrimSpace(string(got)) != strings.TrimSpace(c.want) || strings.Join(places, " ") != c.places {
				t.Fatalf("got  %s, places %q, %v\nwant %s, places %q", got, places, err, c.want, c.places)
			}
			// It deletes nothing elsewhere, written or not, and once is enough.
			hub := []byte(strings.Replace(cmp.Or(c.base, `{"a":1}`), "{", `{"theirs":1,`, 1))
			for _, file := range [][]byte{[]byte(c.file), got} {
				merged, _ := merge(t, base, must[[]byte](t)(Shared(file, base, s)), hub, s)
				if c.places != "" && (!bytes.Contains(merged, []byte("theirs")) || missing(mustParse(t, base.Disk, s), mustParse(t, merged, s), nil) != nil) {
					t.Errorf("stored %s", merged)
				}
			}
			if again, places, _ := Refill(got, base, s); !bytes.Equal(again, got) || c.places != "" && places != nil {
				t.Errorf("again %s, places %q", again, places)
			}
			// A person who did mean it.
			meant := must[[]byte](t)(Shared([]byte(c.file), Base{}, s))
			if merged, clashes := merge(t, base, meant, base.Disk, s); !says(t, merged, meant, s) || clashes != nil {
				t.Errorf("he meant %s, and it became %s, clashes %v", meant, merged, clashes)
			}
		})
	}
	if got, places, err := Refill(nil, Base{Disk: []byte("a\n")}, Spec{Text: true}); got != nil || places != nil || err != nil {
		t.Errorf("a text: %q %q %v", got, places, err)
	}
	if _, _, err := Refill([]byte(`[`), Base{}, s); err == nil {
		t.Error("no error for a file that is no JSON")
	}
}

// A file that somebody edited still has most of what it had, and one that a program made again has not.
func TestEdited(t *testing.T) {
	const four = `{"schema":1,"model":"m","servers":{"s":{"run":"x"}},"allow":["y","z"]}`
	s := testSpec()
	s.Routine = func(path []string) bool { return path[0] == "schema" }
	text := Spec{Text: true}
	for _, c := range []struct {
		name, file, base string
		spec             Spec
		want             bool
	}{
		{"as it was", four, four, s, true},
		{"one is gone and one is new", `{"schema":1,"model":"m","servers":{"s":{"run":"x"}},"allow":["z","new"]}`, four, s, true},
		{"half of it is there", `{"schema":1,"model":"m","allow":["z"]}`, four, s, false},
		{"made again with one value as it was", `{"schema":1,"model":"m","servers":{"n":{"run":"n"}}}`, four, s, false},
		{"empty", `{}`, four, s, false},
		{"no JSON", `{"model":`, four, s, false},
		{"there was none", four, ``, s, false},
		{"most lines", "zero\r\none\r\ntwo\r\n", "one\ntwo\n\nthree\n", text, true},
		{"one line of three", "one\nnew\n", "one\ntwo\nthree\n", text, false},
		{"another text", "new\n", "one\n", text, false},
	} {
		if got := Edited([]byte(c.file), Base{Disk: []byte(c.base)}, c.spec); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestMergeText(t *testing.T) {
	for _, c := range []struct {
		name, base, mine, theirs, want string
		clashes                        []Clash
	}{
		{"one side each", "a\nb\nc\nd\n", "a\nB\nc\nd\n", "a\nb\nc\nD\n", "a\nB\nc\nD\n", nil},
		{"lines side by side", "a\nb\n", "A\nb\n", "a\nB\n", "A\nB\n", nil},
		{"both added at the end", "a\n", "a\nmine\n", "a\ntheirs\n", "a\ntheirs\nmine\n", nil},
		{"both added a paragraph", "a\n", "a\n\nmine\n", "a\n\ntheirs\n", "a\n\ntheirs\nmine\n", nil},
		{"both added the same", "a\n", "a\nx\ny\n", "a\nz\nx\n", "a\nz\nx\ny\n", nil},
		{"both changed a line", "a\nb\nc\n", "a\nmine\nc\n", "a\ntheirs\nc\n", "a\ntheirs\nc\n", []Clash{{"", 2, 2}}},
		{"both changed it, and one is the same", "a\nb\nc\nd\n", "a\nx\nmine\nd\n", "a\nx\ntheirs\nd\n", "a\nx\ntheirs\nd\n", []Clash{{"", 3, 3}}},
		{"deleted here, changed there", "a\nb\nc\n", "a\nc\n", "a\nB\nc\n", "a\nB\nc\n", []Clash{{"", 1, 1}}},
		{"changed here, deleted there", "a\nb\nc\n", "a\nB\nc\n", "a\nc\n", "a\nc\n", []Clash{{"", 2, 2}}},
		{"both deleted", "a\nb\nc\n", "a\nc\n", "a\nc\n", "a\nc\n", nil},
		{"emptied here", "a\n", "", "a\n", "", nil},
		{"emptied here, changed there", "a\n", "", "b\n", "b\n", []Clash{{"", 1, 1}}},
		{"no last newline", "a", "a\nmine", "theirs\na", "theirs\na\nmine", nil},
		{"line ends are theirs", "a\nb\n", "a\nb\nc\n", "x\r\na\r\nb\r\n", "x\r\na\r\nb\r\nc\r\n", nil},
		{"only line ends", "a\nb\n", "a\r\nb\r\n", "a\nb", "a\nb", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			base, mine, theirs := []byte(c.base), []byte(c.mine), []byte(c.theirs)
			got, clashes := merge(t, Base{base, base}, mine, theirs, Spec{Text: true})
			if string(got) != c.want || !reflect.DeepEqual(clashes, c.clashes) {
				t.Errorf("got  %q %v\nwant %q %v", got, clashes, c.want, c.clashes)
			}
			checkTexts(t, base, mine, theirs)
		})
	}
	t.Run("no base", func(t *testing.T) {
		got, clashes := merge(t, Base{}, []byte("only mine\na\nmine\nb\n"), []byte("a\ntheirs\nb\nonly theirs\n"), Spec{Text: true})
		if string(got) != "only mine\na\ntheirs\nmine\nb\nonly theirs\n" || clashes != nil {
			t.Errorf("got %q %v", got, clashes)
		}
		mine, theirs := []byte("# Mine\n\n```sh\nmake\n```\n\nbe brief\n"), []byte("# Theirs\n\n```sh\nnpm test\n```\n\nuse tabs\n")
		got, clashes = merge(t, Base{}, mine, theirs, Spec{Text: true})
		if string(got) != string(theirs)+string(mine) || clashes != nil {
			t.Errorf("written apart: got %q %v", got, clashes)
		}
		if again, clashes := merge(t, Base{}, mine, got, Spec{Text: true}); !bytes.Equal(again, got) || clashes != nil {
			t.Errorf("met again: got %q %v", again, clashes)
		}
	})
}

func TestTextStyle(t *testing.T) {
	s := Spec{Text: true}
	for _, c := range [][3]string{
		{"a\r\nb\r\n", "a\nc\n", "a\r\nc\r\n"}, {"a", "a\nb\n", "a\nb"}, {"a\n", "a\r\n", "a\n"}, {"x", "a\n\n", "a\n\n"},
		{"a\n", "", ""}, {"", "a\r\nb", "a\r\nb"},
	} {
		if got := must[[]byte](t)(WriteBack([]byte(c[0]), []byte(c[1]), s)); string(got) != c[2] {
			t.Errorf("WriteBack(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	form := must[[]byte](t)(Shared([]byte("a\r\nb"), Base{}, s))
	if string(form) != "a\nb" {
		t.Errorf("form %q", form)
	}
	if form = must[[]byte](t)(Shared(nil, Base{Disk: []byte("a\n")}, s)); form == nil || len(form) > 0 {
		t.Errorf("an emptied text is a change: %q", form)
	}
}

func TestLargeTextIsOneValue(t *testing.T) {
	s := Spec{Text: true}
	line := strings.Repeat("x", 99) + "\n"
	for name, big := range map[string][]byte{
		"bytes": bytes.Repeat([]byte(line), contract.SetupTextMergeMaxBytes/len(line)+1),
		"lines": bytes.Repeat([]byte("x\n"), contract.SetupTextMergeMaxLines+1),
	} {
		mine, theirs := append([]byte("mine\n"), big...), append(bytes.Clone(big), "theirs\n"...)
		got, clashes := merge(t, Base{big, big}, mine, theirs, s)
		if !bytes.Equal(got, theirs) || !reflect.DeepEqual(clashes, []Clash{{}}) {
			t.Errorf("%s: %d bytes, clashes %v", name, len(got), clashes)
		}
		if got, clashes = merge(t, Base{big, big}, mine, big, s); !bytes.Equal(got, mine) || clashes != nil {
			t.Errorf("%s, changed here only: %d bytes, clashes %v", name, len(got), clashes)
		}
		small := big[2*len(line):]
		if name == "bytes" {
			got, clashes = merge(t, Base{small, small}, append([]byte("mine\n"), small...), append(bytes.Clone(small), "theirs\n"...), s)
			if len(clashes) > 0 || !bytes.HasPrefix(got, []byte("mine\n")) || !bytes.HasSuffix(got, []byte("theirs\n")) {
				t.Errorf("one that is just small enough: clashes %v", clashes)
			}
		}
	}
}

// Never a guess, and no error or clash tells a value.
func TestRefused(t *testing.T) {
	good := []byte(`{"a":1}`)
	for name, bad := range map[string]string{
		"a key twice":               `{"a":"secret","a":"secret"}`,
		"a key twice, escaped":      `{"a":"secret","\u0061":"secret"}`,
		"a key twice deep below":    `{"a":[{"b":{"secret":1,"secret":1}}]}`,
		"a key twice among many":    `{` + manyKeys(20) + `,"secret 3":1}`,
		"no JSON":                   `secret`,
		"a comment":                 "{\n// secret\n}",
		"a comma too many":          `{"a":"secret",}`,
		"cut off":                   `{"a":"secret`,
		"two values":                `{"a":"secret"} {"b":1}`,
		"an array":                  `["secret"]`,
		"a text":                    `"secret"`,
		"invalid UTF-8":             "{\"a\":\"secret\xff\"}",
		"invalid UTF-8 after it":    "{}\xff",
		"a control mark in a value": "{\"a\":\"secret\n\"}",
	} {
		t.Run(name, func(t *testing.T) {
			b, s := []byte(bad), testSpec()
			check := func(what string, got []byte, err error) {
				t.Helper()
				if err == nil || got != nil || strings.Contains(err.Error(), "secret") {
					t.Errorf("%s: %q, %v", what, got, err)
				}
			}
			got, err := Shared(b, Base{}, s)
			check("Shared", got, err)
			got, err = Shared(good, Base{Disk: b}, s)
			check("Shared, the base", got, err)
			got, err = WriteBack(b, good, s)
			check("WriteBack, the file", got, err)
			got, err = WriteBack(good, b, s)
			check("WriteBack, the merged version", got, err)
			for i := range 4 {
				in := [4][]byte{good, good, good, good}
				in[i] = b
				got, clashes, err := Merge(Base{in[0], in[1]}, in[2], in[3], s)
				check("Merge", got, err)
				if clashes != nil {
					t.Errorf("clashes %v", clashes)
				}
			}
		})
	}
	s := Spec{Text: true}
	if _, _, err := Merge(Base{}, []byte("a\xff"), []byte("b"), s); err == nil {
		t.Error("a text that is not UTF-8 was merged")
	}
	if _, err := Shared([]byte("a\xff"), Base{}, s); err == nil {
		t.Error("a text that is not UTF-8 was shared")
	}
	if _, err := WriteBack([]byte("a"), []byte("a\xff"), s); err == nil {
		t.Error("a text that is not UTF-8 was written")
	}
}

func TestHalfACharacterPairIsKept(t *testing.T) {
	file := `{"a":"cut \ud83d","\ud83e":1}`
	got := must[[]byte](t)(WriteBack([]byte(file), []byte(`{"a":"cut \ud83d","\ud83e":1,"b":2}`), testSpec()))
	if string(got) != `{"a":"cut \ud83d","\ud83e":1,"b":2}` {
		t.Errorf("got %s", got)
	}
}

func manyKeys(n int) string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf(`"secret %d":%d`, i, i)
	}
	return strings.Join(keys, ",")
}

func TestOwnIsAskedFromTheTopDown(t *testing.T) {
	s := testSpec()
	asked := map[string]any{}
	s.Own = func(path []string, v any) bool {
		asked[pointer(path)] = v
		return pointer(path) == "/stays"
	}
	must[[]byte](t)(Shared([]byte(`{"stays":{"below":1},"a":{"b":[{"c":1}]},"allow":[1.50,null,true],"e":"\u0041"}`), Base{}, s))
	want := map[string]any{
		"/stays": map[string]any{"below": json.Number("1")},
		"/a":     map[string]any{"b": []any{map[string]any{"c": json.Number("1")}}},
		"/a/b":   []any{map[string]any{"c": json.Number("1")}},
		"/allow": []any{json.Number("1.50"), nil, true}, "/allow/*": true, "/e": "A",
	}
	if !reflect.DeepEqual(asked, want) {
		t.Errorf("asked %v\nwant  %v", asked, want)
	}
}

func TestManyKeysAndDeep(t *testing.T) {
	many := func(change int, value string) []byte {
		var b strings.Builder
		b.WriteString("{")
		for i := range 10000 {
			v := strconv.Itoa(i)
			if i == change {
				v = value
			}
			fmt.Fprintf(&b, "%s\n  \"key %d\": %s", map[bool]string{true: ",", false: ""}[i > 0], i, v)
		}
		return []byte(b.String() + "\n}\n")
	}
	checkMerge(t, many(-1, ""), many(3, `"x"`), many(9999, `"y"`), testSpec())
	deep := func(levels int, value string) []byte {
		return []byte(strings.Repeat(`{"a":`, levels) + value + strings.Repeat(`}`, levels))
	}
	checkMerge(t, deep(200, "1"), deep(200, "2"), deep(200, "3"), testSpec())
	checkWritten(t, deep(200, `"own"`), deep(200, "3"), testSpec())
	_, clashes := merge(t, Base{}, deep(200, "2"), deep(200, "3"), testSpec())
	if len(clashes) != 1 || clashes[0].Path != strings.Repeat("/a", 200) {
		t.Errorf("clashes %v", clashes)
	}
	start := time.Now()
	checkWritten(t, deep(5000, "1"), deep(5000, "2"), testSpec())
	arrays := []byte(`{"a":` + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + `}`)
	checkMerge(t, deep(5000, "1"), arrays, deep(5000, "2"), testSpec())
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("a very deep file took %v", took)
	}
}

// bigJSON is about 1 MB as an agent writes it.
func bigJSON(change int) []byte {
	servers, projects := map[string]any{}, map[string]any{}
	for i := range 1200 {
		v := i
		if i%100 == change {
			v = -i
		}
		servers[fmt.Sprint("server ", i)] = map[string]any{"run": "npx", "args": []any{"-y", fmt.Sprint("some-package-", v)},
			"env": map[string]any{"A_NAME": "some value", "NUMBER": strconv.Itoa(v)}}
		list := []any{}
		for j := range 12 {
			list = append(list, fmt.Sprintf("Bash(some command %d %d:*)", v, j))
		}
		projects[fmt.Sprint("@@HOME@@/dev/project-", i)] = map[string]any{"list": list, "trusted": true, "seen": v}
	}
	b, _ := json.MarshalIndent(map[string]any{"servers": servers, "projects": projects}, "", "  ")
	return append(b, '\n')
}

func bigText(change string) []byte {
	var b strings.Builder
	for i := range 19000 {
		if i%500 == 0 {
			b.WriteString(change)
		}
		fmt.Fprintf(&b, "- rule %d: %s\n", i, "always write a test for what changed"[:20+i%16])
	}
	return []byte(b.String())
}

func big(t testing.TB) map[string]func() {
	base, mine, theirs := bigJSON(-1), bigJSON(3), bigJSON(7)
	b, s := Base{base, bigJSON(9)}, testSpec()
	oldText, myText, theirText := bigText(""), bigText("mine\n"), bigText("theirs\n")
	text := Spec{Text: true}
	t.Logf("JSON %d bytes, text %d bytes", len(base), len(oldText))
	return map[string]func(){
		"Shared":     func() { must[[]byte](t)(Shared(mine, b, s)) },
		"Merge":      func() { merge(t, b, mine, theirs, s) },
		"WriteBack":  func() { must[[]byte](t)(WriteBack(mine, theirs, s)) },
		"Merge text": func() { merge(t, Base{oldText, oldText}, myText, theirText, text) },
		"Texts with nothing in common": func() {
			merge(t, Base{oldText, oldText}, bytes.ReplaceAll(oldText, []byte("r"), []byte("m")), bytes.ReplaceAll(oldText, []byte("r"), []byte("t")), text)
		},
		"The same few lines": func() {
			merge(t, Base{}, bytes.Repeat([]byte("a\nb\na\nc\n"), 4900), bytes.Repeat([]byte("b\na\nc\nc\nb\n"), 3900), text)
		},
	}
}

func BenchmarkOneMegabyte(b *testing.B) {
	for name, run := range big(b) {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				run()
			}
		})
	}
}

// The benchmark says how long it takes. This only finds a time that grows with the square of the size.
func TestOneMegabyteIsQuick(t *testing.T) {
	for name, run := range big(t) {
		best := time.Hour
		for range 3 {
			start := time.Now()
			run()
			best = min(best, time.Since(start))
		}
		if best > 2*time.Second {
			t.Errorf("%s took %v", name, best)
		}
	}
}
