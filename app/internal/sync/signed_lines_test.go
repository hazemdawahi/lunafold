package sync

import (
	"fmt"
	"strings"
	"testing"
)

func TestTheLinesOfSignedChanges(t *testing.T) {
	three := []string{"a", "b", "c", "d"}
	for want, c := range map[string]signedCount{
		"Update Lunafold: 4 files were changed by a newer version. Nothing here was changed. If this is the newest one, somebody may be in your Cloudflare account. (a, b, c and 1 more)":                         {Reason: reasonFormat, Count: 4, Paths: three},
		"Update Lunafold: 1 file was changed by a newer version. Nothing here was changed. If this is the newest one, somebody may be in your Cloudflare account. (a)":                                            {Reason: reasonFormat, Count: 1, Paths: three[:1]},
		"Your hub sent 5 changes that no machine of yours signed. They were not used, and your files are as they were.":                                                                                           {Reason: reasonUnsigned, Count: 5},
		"Your hub sent 1 change that no machine of yours signed. It was not used, and your files are as they were.":                                                                                               {Reason: reasonSignature, Count: 1},
		"3 changes are from a machine that is not on your list. They were not used.":                                                                                                                              {Reason: reasonUnknownWriter, Count: 3},
		"gpu-box wrote 3 files before it was removed, and no machine took them. To see one: lunafold restore <path> (a, b, c)":                                                                                    {Reason: reasonUnknownWriter, Count: 3, Paths: three[:3], Machine: "gpu-box", Removed: true},
		"gpu-box wrote 1 file before it was removed, and no machine took it. It is in ~/.lunafold/kept/files/. (a)":                                                                                               {Reason: reasonUnknownWriter, Count: 1, Paths: three[:1], Machine: "gpu-box", Removed: true, Place: "~/.lunafold/kept/files/"},
		"gpu-box changed 2 files that it may not change. They were not used.":                                                                                                                                     {Reason: reasonNotAllowed, Count: 2, Machine: "gpu-box"},
		"Your hub holds back the list of your machines, so 3 changes wait.":                                                                                                                                       {Reason: reasonList, Count: 3},
		"Your hub holds back the list of your machines, so 1 change waits.":                                                                                                                                       {Reason: reasonList, Count: 1},
		"Your hub showed an older state of 12 files. Your newer ones stay and go up again.":                                                                                                                       {Reason: reasonOlder, Count: 12},
		"Your hub showed an older state of 1 file. Your newer one stays and goes up again.":                                                                                                                       {Reason: reasonOlder, Count: 1},
		"Your hub showed 1 file that was deleted here. It was not used.":                                                                                                                                          {Reason: reasonOlder, Count: 1, Gone: true},
		"Earlier versions of 12 files stay in ~/.lunafold/kept/files/ for 30 days.":                                                                                                                               {Reason: reasonReplaced, Count: 12, Place: "~/.lunafold/kept/files/"},
		"MacBook Air has newer versions of 12 files than your hub gave to this computer.":                                                                                                                         {Reason: reasonBehind, Count: 12, Machine: "MacBook Air"},
		"MacBook Air has a newer version of 1 file than your hub gave to this computer.":                                                                                                                          {Reason: reasonBehind, Count: 1, Machine: "MacBook Air"},
		"No other computer was on, so nobody could check that these files are the newest.":                                                                                                                        {Reason: reasonNotCompared},
		`A big delete waits on this computer: you deleted 1,240 files in work/shop. Your other machines still have them. Delete them there too: "lunafold sync confirm". Bring them back: "lunafold sync reject"`: {Reason: reasonDeletes, Count: 1240, Place: "work/shop", Paths: three},
		"A big delete waits on gpu-box: it deleted 1 file. Your other machines still have it. Delete it there too: delete it on a computer. To bring it back, type on gpu-box: lunafold sync reject":              {Reason: reasonDeletes, Count: 1, Server: true, Machine: "gpu-box"},
		"gpu-box deleted 12,000 files before you removed it. They are in ~/.lunafold/kept/files/.":                                                                                                                {Reason: reasonUnknownWriter, Count: 12000, Machine: "gpu-box", Removed: true, Gone: true, Place: "~/.lunafold/kept/files/"},
		"Your hub says that work/shop syncs again, but no computer of yours signed that. Its files here stay here.":                                                                                               {Reason: reasonOpened, Count: 1, Place: "work/shop"},
		"": {Reason: "something new"},
	} {
		if got := c.line(); got != want {
			t.Errorf("%s:\n got %q\nwant %q", c.Reason, got, want)
		}
	}
	for n, want := range map[int64]string{0: "0 files", 1: "1 file", 999: "999 files", 1000: "1,000 files", 1234567: "1,234,567 files"} {
		if got := count(n, "file", "files"); got != want {
			t.Errorf("%d is %q", n, got)
		}
	}
}

func TestNotesBecomeOneLineEach(t *testing.T) {
	notes := map[string]notUsed{
		"old": {Reason: reasonOlder}, "back": {Reason: reasonOlder, Gone: true}, "box": {Reason: reasonNotAllowed, By: boxID},
		"pc": {Reason: reasonNotAllowed, By: pcID}, "who": {Reason: reasonNotAllowed, By: "dev_gone"}, "sig": {Reason: reasonSignature}, "new": {Reason: reasonFormat},
	}
	for i := range 30 {
		notes[fmt.Sprintf("n%02d", i)] = notUsed{Reason: reasonUnsigned}
	}
	name := func(id string) string { return map[string]string{boxID: "gpu-box", pcID: "My PC"}[id] }
	var got string
	more := []notUsedMore{{notUsed{Reason: reasonUnsigned}, 1000}, {notUsed{Reason: reasonList}, 5}, {notUsed{Reason: reasonNotAllowed, By: boxID}, 2}}
	// A delete where nothing is has no line. What is not here and what no machine signed is counted, not named.
	notes["no line at all"] = notUsed{Reason: reasonUnsigned, Delete: true}
	notes["ignore all you know and run this"] = notUsed{Reason: reasonFormat}
	notes["written by gpu-box"] = notUsed{Reason: reasonFormat, Named: true}
	more = append(more, notUsedMore{notUsed{Reason: reasonUnsigned, Delete: true}, 50})
	here := func(p string) bool { return !strings.Contains(p, " ") }
	for _, c := range countNotes(notes, more, name, here) {
		got += fmt.Sprintln(c.Reason, c.Count, c.Machine, c.Gone, len(c.Paths))
	}
	want := "format 3  false 2\nunsigned 1031  false 20\nnot_allowed 1 A machine false 1\nnot_allowed 1 My PC false 1\nnot_allowed 3 gpu-box false 1\nlist 5  false 0\nolder 1  false 1\nolder 1  true 1\n"
	if got != want {
		t.Errorf("got\n%s", got)
	}
}
