package sync

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// smallSpace is n small files with distinct content.
func smallSpace(n int) map[string]string {
	files := map[string]string{}
	for i := range n {
		files[fmt.Sprintf("src/d%02d/f%03d.txt", i%20, i)] = fmt.Sprintf("content of file %d\n", i)
	}
	return files
}

// Small files of a space come through batch-get, a bigger file chunk by chunk (files-api.md §5,
// D-137); the downloaded byte count, the handoff's progress signal, grows with both.
func TestMachineMaterializesSmallFilesInBatches(t *testing.T) {
	c := newCluster(t)
	files := smallSpace(600)
	big := strings.Repeat("0123456789abcdef", 9<<16) // 9 MiB: three chunks
	files["big.bin"] = big
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
	a.flush()

	m := c.device("Cloud", contract.DeviceMachine, withBatch())
	m.apply()
	for p, want := range files {
		m.mustRead(p, want)
	}
	batches, single := m.bst.reads()
	if len(batches) == 0 || len(batches) > 4 {
		t.Fatalf("%d batch-get requests for 600 small files, want 1 to 4", len(batches))
	}
	if chunks := c.mustEntry("big.bin").Chunks; len(chunks) != 3 || len(single) != 3 {
		t.Fatalf("%d single blob reads, want the big file's %d chunks", len(single), len(chunks))
	}
	var small int64
	for p, content := range files {
		if p != "big.bin" {
			small += int64(len(content))
		}
	}
	if got := m.s.DownloadedBytes(testNS); got != small+int64(len(big)) {
		t.Fatalf("DownloadedBytes = %d, want %d", got, small+int64(len(big)))
	}
}

// A restart on the same root and state directory finds its records and its files: no blob is read
// and nothing is committed (goal: the second and later starts copy only what changed).
func TestRestartWithKeptTreeDownloadsNothing(t *testing.T) {
	c := newCluster(t)
	files := smallSpace(40)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
	a.flush()
	m := c.device("Cloud", contract.DeviceMachine, withBatch())
	m.apply()
	batches, single := m.bst.reads()
	commits := len(m.st.requests())

	m.restart()
	m.apply()
	if b, s := m.bst.reads(); len(b) != len(batches) || len(s) != len(single) {
		t.Fatalf("a restart with the tree kept read blobs: %d batch requests, %d single reads", len(b)-len(batches), len(s)-len(single))
	}
	if n := len(m.st.requests()); n != commits {
		t.Fatalf("a restart with the tree kept committed %d times", n-commits)
	}

	// one file changes while the machine is down: only its blob is read
	a.write("src/d00/f000.txt", "changed on the laptop\n")
	a.flush()
	m.restart()
	m.apply()
	m.mustRead("src/d00/f000.txt", "changed on the laptop\n")
	b, s := m.bst.reads()
	if len(b) != len(batches)+1 || len(b[len(b)-1]) != 1 || len(s) != len(single) {
		t.Fatalf("after one remote change: %d batch requests, %d single reads, want one batch request of one hash",
			len(b)-len(batches), len(s)-len(single))
	}
}

// A wiped tree (a new root: another tree identity) with the state kept is materialized again in
// batches, and no delete is committed for the files that were gone (state.md §9).
func TestWipedTreeIsMaterializedAgain(t *testing.T) {
	c := newCluster(t)
	files := smallSpace(300)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
	a.flush()
	m := c.device("Cloud", contract.DeviceMachine, withBatch())
	m.apply()
	batches, _ := m.bst.reads()
	head := c.base.Head(testNS)

	m.stop()
	if err := os.RemoveAll(m.root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(m.root, 0o755); err != nil {
		t.Fatal(err)
	}
	m.start()
	m.apply()
	for p, want := range files {
		m.mustRead(p, want)
	}
	b, single := m.bst.reads()
	if n := len(b) - len(batches); n == 0 || n > 4 || len(single) != 0 {
		t.Fatalf("the wiped tree came back with %d batch requests and %d single reads", n, len(single))
	}
	if countDeletes(m.st.requests()) != 0 || c.base.Head(testNS) != head {
		t.Fatalf("the wipe was committed: head %d, was %d", c.base.Head(testNS), head)
	}
}

// A blob the router does not have fails only its file: the others of the group land, and the file
// lands on a later retry once the blob is there.
func TestAbsentBlobFailsOnlyItsFile(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"a.txt": "a", "b.txt": "b"}))
	a.flush()
	ghost := []byte("the blob that is not stored yet")
	c.commitAs("dev_web", "Web", contract.PutFile("ghost.txt", contract.BaseAbsent(),
		[]contract.Chunk{{SHA256: contract.SHA256Hex(ghost), Size: int64(len(ghost))}}, digestBytes(ghost).CRC32, time.Now().UnixMilli(), false))

	m := c.device("Cloud", contract.DeviceMachine, withBatch())
	m.mustRead("a.txt", "a")
	m.mustRead("b.txt", "b")
	if m.exists("ghost.txt") {
		t.Fatal("a file without its blob was written")
	}
	if _, single := m.bst.reads(); len(single) != 0 {
		t.Fatalf("the absent blob was asked for by itself: %v", single)
	}
	c.base.AddBlob(ghost)
	eventually(t, 15*time.Second, "the file whose blob arrived", func() bool {
		m.rescan()
		return m.exists("ghost.txt")
	})
	m.mustRead("ghost.txt", string(ghost))
}

// PlanBlobGroups keeps every group within blobBatchMaxCount distinct hashes and blobBatchMaxBytes
// with the framing, in order.
func TestBlobGroupsRespectTheLimits(t *testing.T) {
	chunk := func(i int, size int64) contract.Chunk {
		return contract.Chunk{SHA256: contract.SHA256Hex([]byte(fmt.Sprint(i, size))), Size: size}
	}
	check := func(name string, chunks []contract.Chunk, wantGroups int) {
		t.Helper()
		groups := PlanBlobGroups(chunks)
		next := 0
		for _, g := range groups {
			hashes := GroupHashes(chunks, g)
			size := manifestFrameBytes
			sizes := map[string]int64{}
			for _, i := range g {
				if i != next {
					t.Fatalf("%s: item %d out of order (want %d)", name, i, next)
				}
				next++
				sizes[chunks[i].SHA256] = chunks[i].Size
			}
			for _, s := range sizes {
				size += s + manifestItemBytes(s)
			}
			if len(hashes) != len(sizes) || len(hashes) > contract.BlobBatchMaxCount || size > contract.BlobBatchMaxBytes {
				t.Fatalf("%s: a group of %d hashes and %d framed bytes", name, len(hashes), size)
			}
		}
		if next != len(chunks) || len(groups) != wantGroups {
			t.Fatalf("%s: %d groups covering %d of %d items, want %d groups", name, len(groups), next, len(chunks), wantGroups)
		}
	}
	var small, large, same []contract.Chunk
	for i := range 600 {
		small = append(small, chunk(i, 100))
	}
	for i := range 20 {
		large = append(large, chunk(i, contract.BlobBatchItemMaxBytes))
	}
	for range 1000 {
		same = append(same, chunk(1, 4096))
	}
	check("by count", small, 3)
	check("by bytes", large, 3) // 7 blobs of 1 MiB fit 8 MiB with the framing
	check("one hash many times", same, 1)
	check("none", nil, 0)
}
