package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestSplit(t *testing.T) {
	h := testFilesAt(t)
	seed := [16]byte{6: 0xff, 7: 0xee, 8: 0xff, 15: 1}
	line := func(kind, payload string) string { return `{"type":"` + kind + `","payload":` + payload + "}\n" }
	const sid = testFilesSid
	text := testFilesNew(false, sid, testFilesCwd).says("i1", "Hello").String() +
		line("event_msg", `{"type":"item_completed","thread_id":"`+sid+`","item":{"type":"SubAgentActivity","sender_thread_id":"`+sid+`","text":"`+sid+`"}}`) +
		line("event_msg", `{"type":"thread_settings_applied","thread_id":"`+sid+`"}`) +
		line("token_usage_record", `{"session_id":"`+sid+`","thread_id":"`+sid+`"}`) +
		line("compacted", `{"latest_token_usage_record":{"session_id":"`+sid+`","thread_id":"`+sid+`"},"resume_metadata":{"dynamic_tools":{"thread_id":"`+sid+`"}}}`) +
		line("response_item", `{"type":"reasoning","encrypted_content":"`+sid+`","summary":["`+sid+`"]}`)
	id, out, err := h.a.Split(sid, []byte(text), seed, "My PC")
	if err != nil {
		t.Fatal(err)
	}
	// The time is the old one's: a device finds the day by it.
	if id != sid[:13]+"-7fee-bf00-000000000001" || !rolloutID.MatchString(id) {
		t.Errorf("the id is %s", id)
	}
	if want := "2025/12/01/rollout-2025-12-01T10-00-00-" + id + ".jsonl"; filepath.ToSlash(placeName(id)) != want {
		t.Errorf("its file is %s", placeName(id))
	}
	kept := `"text":"` + sid + `"`
	lines := strings.SplitAfter(text, "\n")
	reasoning := lines[len(lines)-2]
	want := strings.ReplaceAll(strings.TrimSuffix(text, reasoning), sid, id)
	want = strings.ReplaceAll(want, `"text":"`+id+`"`, kept) + reasoning
	if string(out) != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}

	// An id of another version holds no time: that of the first line counts.
	const old = "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"
	id, _, err = h.a.Split(old, []byte(testFilesNew(true, old, testFilesCwd).String()), seed, "My PC")
	if err != nil || id != sid[:13]+"-7fee-bf00-000000000001" {
		t.Errorf("%s, %v", id, err)
	}
}

func TestWhatIsNeverSplit(t *testing.T) {
	h := testFilesAt(t)
	never := func(what, sid, text string) {
		t.Helper()
		if _, _, err := h.a.Split(sid, []byte(text), [16]byte{}, "My PC"); !contract.IsCode(err, contract.CodeNotSupported) {
			t.Errorf("%s: %v", what, err)
		}
	}
	plain := testFilesNew(false, testFilesSid, testFilesCwd).String()
	never("nothing", testFilesSid, "")
	never("no first line", testFilesSid, `{"type":"event_msg","payload":{}}`+"\n")
	never("another session", testFilesOther, plain)
	never("a forked one", testFilesSid, testFilesNew(false, testFilesSid, testFilesCwd, `"history_base":{"thread_id":"`+testFilesOther+`"}`).String())
	never("a helper", testFilesSid, testFilesNew(false, testFilesSid, testFilesCwd, `"parent_thread_id":"`+testFilesOther+`"`).String())
	never("one with programs", testFilesSid, testFilesNew(false, testFilesSid, testFilesCwd, `"selected_capability_roots":[]`).String())
	if _, _, err := h.a.Split(testFilesSid, []byte(plain), [16]byte{}, "My PC"); err != nil {
		t.Errorf("a plain one: %v", err)
	}
	// An edited one has a second file, of which the first one says nothing.
	h.write("sessions/2025/12/01/rollout-2025-12-01T10-00-00-"+testFilesSid+".jsonl", plain)
	h.write("sessions/2025/12/02/rollout-2025-12-02T08-00-00-"+testFilesSid+"_"+testFilesOther+".jsonl", plain)
	never("an edited one", testFilesSid, plain)
}

// Every place in the recorded sessions of the published Codex where a line names its own session has the new id.
func TestSplitRecordedSessions(t *testing.T) {
	for _, set := range testFilesSets(t) {
		paths, _ := filepath.Glob(filepath.Join(set, "rollout-*.jsonl"))
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			sid := rolloutName.FindStringSubmatch(filepath.Base(path))[2]
			h := testFilesAt(t)
			_, out, err := h.a.Split(sid, data, [16]byte{}, "My PC")
			if err != nil {
				t.Logf("%s: %v", filepath.Base(path), err)
				continue
			}
			for line := range strings.Lines(string(out)) {
				agentstate.StringsWith([]byte(line), []byte(sid), func(at string, raw []byte) {
					if string(raw) == `"`+sid+`"` {
						t.Errorf("%s: %s still names the first session", filepath.Base(path), at)
					}
				})
			}
		}
	}
}
