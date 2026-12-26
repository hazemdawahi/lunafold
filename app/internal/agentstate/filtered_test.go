package agentstate

import (
	"strings"
	"testing"
)

// A line that was sent keeps its words when a value in it becomes a secret, or stops to be one. A line that somebody
// changed is none of them.
func TestKeepSent(t *testing.T) {
	const a, b = "first-value-0123456789", "other-value-9876543210"
	ta, tb := SecretToken(a), SecretToken(b)
	line := func(text string) string { return `{"type":"user","message":{"content":"` + text + `"}}` + "\n" }
	thought := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"x"},{"type":"text","text":"hi"}]}}` + "\n"
	bare := `{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}` + "\n"
	for name, tc := range map[string]struct{ mine, sent, want string }{
		"the same":                   {line("x"), line("x"), line("x")},
		"it grew":                    {line("x") + line("y"), line("x"), line("x") + line("y")},
		"a secret since":             {line("use " + ta + " now"), line("use " + a + " now"), line("use " + a + " now")},
		"none any more":              {line("use " + a + " now"), line("use " + ta + " now"), line("use " + ta + " now")},
		"at the end":                 {line(a), line(ta), line(ta)},
		"two beside each other":      {line(a + b), line(ta + tb), line(ta + tb)},
		"one each way":               {line(a + " " + tb), line(ta + " " + b), line(ta + " " + b)},
		"a new line stays filtered":  {line(ta) + line("and "+ta), line(a), line(a) + line("and "+ta)},
		"another value":              {line("use " + b + " now"), line("use " + ta + " now"), line("use " + b + " now")},
		"other words beside it":      {line("take " + a), line("use " + ta), line("take " + a)},
		"a rewind":                   {line("x") + line("new"), line("x") + line("old") + line("older"), line("x") + line("new")},
		"behind a rewind":            {line(a) + line("new"), line(ta) + line("old"), line(ta) + line("new")},
		"a thought that stayed home": {thought, bare, bare},
		"shorter than what was sent": {line(a), line(ta) + line("y"), line(ta)},
		"no JSON":                    {"plain " + a + "\n", "plain " + ta + "\n", "plain " + ta + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := string(keepSent([]byte(tc.mine), []byte(tc.sent))); got != tc.want {
				t.Errorf("keepSent = %q\nwant %q", got, tc.want)
			}
		})
	}
}

// Between two values there can be any number of other letters, whichever of the two is a placeholder on which side.
func TestKeepSentOfTwoValues(t *testing.T) {
	const a, b = "first-value-0123456789", "other-value-9876543210"
	ta, tb := SecretToken(a), SecretToken(b)
	for n := range 40 {
		between := strings.Repeat("x", n)
		for _, p := range [][2]string{{a + between + b, ta + between + tb}, {a + between + tb, ta + between + b}} {
			for _, p := range [][2]string{p, {p[1], p[0]}} {
				if got := string(keepSent([]byte(p[0]), []byte(p[1]))); got != p[1] {
					t.Errorf("%d letters: keepSent = %q\nwant %q", n, got, p[1])
				}
			}
		}
	}
}

// A line without its thoughts is the same line but for them, also when nothing is left of its list.
func TestWithoutThinking(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":1,"message":{"id":"m","content":[{"type":"thinking","thinking":"x","signature":"s"}],"stop_reason":null},"uuid":"u"}`: `{"a":1,"message":{"id":"m","content":[],"stop_reason":null},"uuid":"u"}`,
		`{"message":{"content":[{"type":"redacted_thinking","data":"x"}, {"type":"text","text":"a \u0041"}]}}`:                      `{"message":{"content":[{"type":"text","text":"a \u0041"}]}}`,
		`{"message":{"content":"I was thinking"}}`:                                 `{"message":{"content":"I was thinking"}}`,
		`{"message":{"content":[{"type":"text","text":"\"type\":\"thinking\""}]}}`: `{"message":{"content":[{"type":"text","text":"\"type\":\"thinking\""}]}}`,
		`no JSON "thinking"`: `no JSON "thinking"`,
	} {
		if got := string(withoutThinking([]byte(in))); got != want {
			t.Errorf("withoutThinking(%s)\n= %s\nwant %s", in, got, want)
		}
	}
}

// Comparing long lines with many placeholders takes no time worth telling.
func TestKeepSentIsFast(t *testing.T) {
	const v = "a-value-of-some-length-0123456789"
	words := strings.Repeat("some words and "+v+" and more. ", 20000)
	mine := `{"text":"` + words + `"}` + "\n"
	sent := strings.ReplaceAll(mine, v, SecretToken(v))
	if got := string(keepSent([]byte(mine), []byte(sent))); got != sent {
		t.Error("the line changed")
	}
}
