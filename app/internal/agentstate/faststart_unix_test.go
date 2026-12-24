//go:build !windows

package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestKeptFilesWithoutRecordsAreAdopted(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(40)
	uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	batches, _ := blobs.reads()
	inode := func(rel string) uint64 {
		info, err := os.Stat(filepath.Join(mac.cfg, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return uint64(info.Sys().(*syscall.Stat_t).Ino)
	}
	kept := inode("skills/s007/SKILL.md")

	// the state file is lost; one file has other bytes of the same size, one another size
	if err := os.Remove(filepath.Join(mac.state, "agentstate", "state.json")); err != nil {
		t.Fatal(err)
	}
	same, other := "skills/s001/SKILL.md", "skills/s002/SKILL.md"
	writeFile(t, filepath.Join(mac.cfg, same), strings.Repeat("x", len(files[same])))
	writeFile(t, filepath.Join(mac.cfg, other), "edited on the machine, longer than before\n")
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	after, single := blobs.reads()
	got := flat(after[len(batches):])
	slices.Sort(got)
	want := []string{hashOf(files[same]), hashOf(files[other])}
	slices.Sort(want)
	if !slices.Equal(got, want) || len(single) != 0 {
		t.Fatalf("with the state file lost the machine fetched %d blobs in batches and %d singly, want only the 2 that differ", len(got), len(single))
	}
	mac.checkConfig(t, files)
	if inode("skills/s007/SKILL.md") != kept {
		t.Fatal("an adopted file was written again")
	}

	// adopted files are recorded: the next pass hashes and fetches nothing
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if b, _ := blobs.reads(); len(b) != len(after) {
		t.Fatalf("%d batch requests after the adoption", len(b)-len(after))
	}
}
