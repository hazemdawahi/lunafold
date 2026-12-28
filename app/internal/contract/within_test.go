package contract

import (
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestWithinCases(t *testing.T) {
	data, err := os.ReadFile(contractsDir + "/examples/state/WithinCases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases WithinCases
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases.Cases {
		if got := NewWithin(c.Within, c.CaseInsensitive).Has(c.Path, c.Kind == string(EntryDir) || c.Kind == "delete"); got != c.In {
			t.Errorf("%s: %q in %q is %v", c.Name, c.Path, c.Within, got)
		}
	}
	if !NewWithin(nil, false).Has("work/a", false) {
		t.Error("no list is the whole linked folder")
	}
}

func TestWithinText(t *testing.T) {
	for _, list := range [][]string{nil, {}, {""}, {`my "work" & more`, "café/50%"}} {
		var got []string
		if text := WithinText(list); json.Unmarshal([]byte(text), &got) != nil || got == nil || !slices.Equal(got, list) {
			t.Errorf("%q became %q", list, text)
		}
	}
	if n := WithinChars([]string{"é"}); n != len("%5B%22%C3%A9%22%5D") {
		t.Errorf("%d characters", n)
	}
}

// The lists of all spaces in one address: a space that does not fit is left out, and the others come all the same.
func TestWithinLists(t *testing.T) {
	full := slices.Repeat([]string{strings.Repeat("a", 380)}, 20) // a little less than one list may have
	for _, c := range []struct {
		lists map[string][]string
		want  []string // the spaces that are named
	}{
		{nil, nil},
		{map[string][]string{}, nil},
		{map[string][]string{"spc_b": {`my "work" & more`, "café/50%"}, "spc_a": {}, "spc_c": nil}, []string{"spc_a", "spc_b", "spc_c"}},
		{map[string][]string{"spc_a": full, "spc_b": full, "spc_c": full, "spc_d": {"small"}}, []string{"spc_a", "spc_b", "spc_d"}},
	} {
		text := WithinLists(c.lists)
		var got map[string][]string
		if err := json.Unmarshal([]byte(text), &got); err != nil || got == nil || !slices.Equal(slices.Sorted(maps.Keys(got)), c.want) {
			t.Fatalf("the spaces %q of %.80q (%v), want %q", slices.Sorted(maps.Keys(got)), text, err, c.want)
		}
		for ns, list := range got {
			if list == nil || !slices.Equal(list, c.lists[ns]) {
				t.Errorf("%s became %.80q", ns, list)
			}
		}
		if n := len(url.QueryEscape(text)); n > 2*ServerProjectsMaxChars {
			t.Errorf("%d characters", n)
		}
	}
}
