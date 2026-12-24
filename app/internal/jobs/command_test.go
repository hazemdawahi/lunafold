package jobs

import (
	"slices"
	"strings"
	"testing"
)

func TestWords(t *testing.T) {
	for command, want := range map[string]string{
		"npm   test":                       "npm·test",
		" cd app&&npm test 2>&1 | tail -5": "cd·app·&&·npm·test·2>&1·|·tail·-5",
		`grep "a | b"  'c;  d' x\ y`:       `grep·"a | b"·'c;  d'·x\ y`,
		`echo "a \" | b" "$(date; id)"`:    `echo·"a \" | b"·"$(date; id)"`,
		"make 2>&1; echo a2>&1":            "make·2>&1·;·echo·a2·>·&·1",
		"a||b|&c>>d<<e":                    "a·||·b·|&·c·>>·d·<<·e",
		"for i in 1 2\ndo x; done &":       "for·i·in·1·2·\n·do·x·;·done·&",
		"echo 'open":                       "echo·'open",
		"":                                 "",
	} {
		if got := strings.Join(Words(command), "·"); got != want {
			t.Errorf("%q\n got %s\nwant %s", command, got, want)
		}
	}
	if slices.Equal(Words(`echo "a  b"`), Words(`echo "a b"`)) {
		t.Error("spaces in quotes do not count")
	}
}

func TestCutFilter(t *testing.T) {
	for command, want := range map[string][2]string{
		"npm test 2>&1 | tail -20":        {"npm test 2>&1", "tail"},
		"npm test | grep x | tee out.log": {"npm test | grep x", "tee"},
		"npm test | sort":                 {"npm test | sort", ""},
		"npm test | tail -5; echo done":   {"npm test | tail -5 ; echo done", ""},
		"npm test | tail -5 && echo done": {"npm test | tail -5 && echo done", ""},
		"npm test |":                      {"npm test |", ""},
		"npm test":                        {"npm test", ""},
	} {
		rest, filter := CutFilter(Words(command))
		if got := [2]string{strings.Join(rest, " "), filter}; got != want {
			t.Errorf("%q: %q, want %q", command, got, want)
		}
	}
}
