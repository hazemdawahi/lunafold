package codex

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// A field that has another shape in a later version of Codex hides nothing beside it.
func TestRolloutRead(t *testing.T) {
	var l rolloutLine
	if !rolloutRead([]byte(`{"timestamp":7,"type":"event_msg","payload":{"num_turns":"many","item":{"type":"Plan","id":["x"],"text":"Rest","action":"go","changes":[1]},"turn_id":"t"}}`), &l) {
		t.Fatal("not read")
	}
	if p := l.Payload; l.Type != "event_msg" || p.TurnID != "t" || p.Item == nil || p.Item.Type != "Plan" || p.Item.Text != "Rest" || p.Item.ID != "" {
		t.Errorf("read %+v", l)
	}
	for _, bad := range []string{"", "{", `{"type":"event_msg"`, `{"type":"event_msg"}}`} {
		if rolloutRead([]byte(bad), &rolloutLine{}) {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestRolloutLines(t *testing.T) {
	long := strings.Repeat("x", 300<<10)
	data := "one\n\n" + long + "\nhalf"
	for _, from := range []int64{0, 4, 5} {
		var got []string
		end, err := rolloutLines(strings.NewReader(data), from, int64(len(data)), func(line []byte, at int64) bool {
			if !strings.HasPrefix(data[at:], string(line)+"\n") {
				t.Errorf("a line at %d that is not there", at)
			}
			got = append(got, string(line))
			return true
		})
		if want := []string{"one", "", long}[min(from/4+from/5, 2):]; err != nil || end != int64(len(data)-len("half")) || len(got) != len(want) {
			t.Errorf("from %d: %d lines up to %d, %v", from, len(got), end, err)
		}
	}
	if end, err := rolloutLines(strings.NewReader(data), 0, int64(len(data)), func([]byte, int64) bool { return false }); err != nil || end != 4 {
		t.Errorf("stopped at %d, %v", end, err)
	}
	if _, err := rolloutLines(testFilesNoDisk{}, 0, 9, func([]byte, int64) bool { return true }); !errors.Is(err, iotest.ErrTimeout) {
		t.Errorf("a disk that fails: %v", err)
	}
}

type testFilesNoDisk struct{}

func (testFilesNoDisk) ReadAt([]byte, int64) (int, error) { return 0, iotest.ErrTimeout }

func TestRolloutHash(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 10000)
	h, err := rolloutHash(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(data)
	changed[len(data)-65536]++
	if other, _ := rolloutHash(bytes.NewReader(changed), int64(len(data))); other == h {
		t.Error("the first of the last 65536 bytes does not count")
	}
	changed = bytes.Clone(data)
	changed[len(data)-65537]++
	if other, _ := rolloutHash(bytes.NewReader(changed), int64(len(data))); other != h {
		t.Error("a byte in front of the last 65536 counts")
	}
	if _, err := rolloutHash(bytes.NewReader(data), int64(len(data))+1); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a file that ends too early: %v", err)
	}
}

func TestRolloutPath(t *testing.T) {
	for in, want := range map[string]string{
		"file:///Users/sam/my%20f%C3%BCn": "/Users/sam/my fün",
		"file://@@LF_SPACE:spc_1@@/a%25b": "@@LF_SPACE:spc_1@@/a%b",
		"/Users/sam/my%20app":             "/Users/sam/my%20app",
		"file:///Users/sam/50%":           "/Users/sam/50%",
		"":                                "",
	} {
		if got := rolloutPath(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
