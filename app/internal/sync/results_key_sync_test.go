package sync

import (
	"encoding/binary"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A key file in a folder that was named stays and is told, and comes when it is named itself. What only looks a little like one comes.
func TestAKeyInAFolderThatWasNamed(t *testing.T) {
	_, box, mac := resultHome(t)
	const key = "KEY-1"
	box.s.deps.HoldsKey = func(_, text string) bool { return !strings.Contains(text, "\x00") && strings.Contains(text, key) } // as agentstate.HoldsKey
	units := utf16.Encode([]rune("\ufeff" + key + " ü"))                                                                      // what > writes in PowerShell
	wide := make([]byte, 0, 2*len(units))
	for _, u := range units {
		wide = binary.LittleEndian.AppendUint16(wide, u)
	}
	for p, text := range map[string]string{
		"outputs/a.txt": "a", "outputs/gcp.json": key, "outputs/deep/ps.txt": string(wide),
		"outputs/cut.txt": strings.Repeat("ü", contract.RunResultKeyBytes/2-3) + key + "ü", "outputs/late.txt": strings.Repeat("x", contract.RunResultKeyBytes) + key,
		"outputs/m.bin": "\x00" + key, "outputs/.terraformrc": "t", "outputs/gpu.kubeconfig": "k", "outputs/train_accessKeys.csv": "c", "outputs/metrics.csv": "1",
	} {
		box.write("p/"+p, text)
	}
	box.write("p/kept/plain.txt", key) // git does not ignore it: it goes with the project
	box.flush()
	said := box.results("p/outputs", "p/kept")
	want := map[string]contract.JobResultWhy{
		"p/outputs/gcp.json": contract.JobResultKey, "p/outputs/deep/ps.txt": contract.JobResultKey, "p/outputs/cut.txt": contract.JobResultKey,
		"p/outputs/.terraformrc": contract.JobResultPrivate, "p/outputs/gpu.kubeconfig": contract.JobResultPrivate, "p/outputs/train_accessKeys.csv": contract.JobResultPrivate,
	}
	if got := staysOf(said); !maps.Equal(got, want) || said.Waits || said.Files != 5 {
		t.Fatalf("what stays: %v\nwant %v (%+v)", got, want, said)
	}
	mac.land()
	for _, p := range []string{"outputs/a.txt", "outputs/late.txt", "outputs/m.bin", "outputs/metrics.csv", "kept/plain.txt"} {
		if !mac.exists("p/" + p) {
			t.Errorf("%s did not come", p)
		}
	}
	for p := range want {
		if mac.exists(p) {
			t.Errorf("%s came", p)
		}
		if !box.exists(p) {
			t.Errorf("%s is gone on its machine", p)
		}
	}
	if said = box.results("p/outputs/gcp.json"); said.Files != 1 || len(said.Stays) != 0 {
		t.Fatalf("named itself: %+v", said)
	}
	mac.land()
	mac.mustRead("p/outputs/gcp.json", key)
	if again := staysOf(box.results("p/outputs")); again["p/outputs/gcp.json"] != "" || again["p/outputs/cut.txt"] != contract.JobResultKey {
		t.Errorf("after it came: %v", again)
	}
}

// On a free hub that is used up for today every result that did not go waits, and says until when.
func TestResultsOnAUsedUpDay(t *testing.T) {
	_, box, mac := resultHome(t)
	box.write("p/outputs/a.txt", "a")
	box.write("p/outputs/b.bin", strings.Repeat("b", 9000))
	box.refuses(1, contract.CodePlatformQuotaExceeded)
	said := box.results("p/outputs")
	want := map[string]contract.JobResultWhy{"p/outputs/a.txt": contract.JobResultDay, "p/outputs/b.bin": contract.JobResultDay}
	if got := staysOf(said); !maps.Equal(got, want) || !said.Waits || said.Files != 0 {
		t.Fatalf("said %+v", said)
	}
	if said = box.results("p/outputs"); said.Waits || said.Files != 2 || len(said.Stays) != 0 {
		t.Fatalf("the next day: %+v", said)
	}
	mac.land()
	mac.mustRead("p/outputs/a.txt", "a")
}

// What stays with a machine says why: a file over the limit, and one whose name can hold a secret.
func TestWhatStaysSaysWhy(t *testing.T) {
	c := newCluster(t)
	d := c.device("gpu-box", contract.DeviceMachine)
	d.write("p/a.txt", "a")
	d.write("p/server.key", "K")
	d.write("q/server.key", "K")
	d.write("p/big.bin", "")
	if err := grow(d.abs("p/big.bin"), contract.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	d.flush()
	files, _ := d.s.Unsent(testNS)
	if len(files) != 1 || files[0].Path != "p/big.bin" || files[0].Why != contract.JobResultTooLarge || !files[0].Held || files[0].Bytes != contract.MaxFileBytes+1 {
		t.Errorf("not sent: %+v", files)
	}
	if got := d.s.Private(testNS, "p"); len(got) != 1 || filepath.ToSlash(got[0]) != "p/server.key" {
		t.Errorf("private: %v", got)
	}
}
