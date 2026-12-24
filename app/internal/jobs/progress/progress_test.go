package progress

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// recorded is where the outputs of ten test runners are; app/internal/jobs/store/failure_test.go says how they were made.
const recorded = "../store/testdata/runners"

var codes = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// lines are the lines of a recorded output as a Counter gets them.
func lines(t testing.TB, file string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(recorded, file))
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Split(codes.ReplaceAllString(string(b), ""), "\n")
	for i, line := range all {
		line = strings.TrimRight(line, "\r")
		all[i] = line[strings.LastIndexByte(line, '\r')+1:]
	}
	return all
}

func count(c *Counter) string {
	n, ok := c.Count()
	switch {
	case !ok:
		return ""
	case n.Tests:
		return fmt.Sprintf("%d/%d tests", n.Done, n.Total)
	}
	return fmt.Sprintf("%d/%d", n.Done, n.Total)
}

// The last count that each of them shows.
func TestRecordedRunners(t *testing.T) {
	want := map[string]string{
		"pytest": "10/10 tests", "pytest-v": "10/10 tests", "pytest-q": "100/100", "playwright": "10/10 tests", "playwright-ci": "10/10 tests",
		"cargo": "10/10 tests",
		"ava":   "", "go": "", "go-v": "", "jest": "", "mocha": "", "node": "", "node-spec": "", "unittest": "", "vitest": "",
	}
	files, err := os.ReadDir(recorded)
	if err != nil || len(files) != 30 {
		t.Fatalf("%d outputs, %v", len(files), err)
	}
	for _, f := range files {
		name, _, _ := strings.Cut(f.Name(), ".")
		end, known := want[name]
		if !known {
			t.Errorf("%s: no count is said for it", f.Name())
			continue
		}
		c := New(16)
		var last Count
		shown := ""
		for _, line := range lines(t, f.Name()) {
			c.Line(line)
			n, ok := c.Count()
			if !ok {
				continue
			}
			if end == "" || n.Done < last.Done || n.Done > n.Total {
				t.Errorf("%s: %v after %v, at %q", f.Name(), n, last, line)
			}
			last, shown = n, count(c)
		}
		if shown != end {
			t.Errorf("%s ends at %q, want %q", f.Name(), shown, end)
		}
	}
}

// each is one text a line with the count after it.
type each [][2]string

func (e each) run(t *testing.T) {
	t.Helper()
	c := New(16)
	for i, s := range e {
		c.Line(s[0])
		if got := count(c); got != s[1] {
			t.Errorf("line %d, %q: %q, want %q", i+1, s[0], got, s[1])
		}
	}
}

func TestRunners(t *testing.T) {
	dots := func(n int) string { return strings.Repeat(".", n) }
	for name, e := range map[string]each{
		"pytest, some left out": {
			{"collected 500 items / 200 deselected / 300 selected", ""},
			{"", ""},
			{"tests/test_a.py ..F.sxXE                                   [  2%]", "7/300 tests"},
			{"............                                               [  6%]", "19/300 tests"},
			{"=================== FAILURES ===================", "19/300 tests"},
			{"...", "19/300 tests"},
		},
		"pytest, a test prints into the line": {
			{"collecting ... collected 500 items / 1 error", ""},
			{"tests/test_a.py .hello", ""},
			{".                                                          [ 62%]", "310/500 tests"},
			{"tests/test_a.py::test_x[a b] SKIPPED (no card)             [ 62%]", "311/500 tests"},
			{"tests/test_a.py::test_y", "311/500 tests"},
		},
		"pytest -s": {
			{"collected 10 items", ""}, {"", ""}, {"test_rows.py saved row 1", ""}, {".saved row 2", ""}, {".", ""}, {"", ""},
			{"============= 2 passed in 0.05s =============", ""},
		},
		"pytest, the end of each test fails": {
			{"collected 10 items", ""}, {"tests/test_a.py .E.E.E.E.E                                 [ 50%]", "5/10 tests"},
			{"tests/test_b.py .E.E.E.E.E                                 [100%]", "10/10 tests"},
		},
		"pytest -v, the end of each test fails": {
			{"collected 10 items", ""}, {"tests/test_a.py::test_a PASSED  [ 10%]", "1/10 tests"}, {"tests/test_a.py::test_a ERROR   [ 10%]", "1/10 tests"},
			{"tests/test_a.py::test_b PASSED  [ 20%]", "2/10 tests"}, {"tests/test_a.py::test_b ERROR   [ 20%]", "2/10 tests"},
		},
		"pytest, no test can begin": {
			{"collected 10 items", ""}, {"tests/test_a.py EEEEE                                      [ 50%]", "5/10 tests"},
		},
		"pytest, then a training": {
			{"collected 2 items", ""}, {"tests/test_a.py ..                                         [100%]", "2/2 tests"},
			{"===== 2 passed in 0.1s =====", "2/2 tests"}, {"step 1/300", "2/2 tests"}, {"step 2/300", "2/300"}, {"step 3/300", "3/300"},
		},
		"pytest that stops early, then something else": {
			{"collected 9 items", ""}, {"tests/test_a.py .F                                         [ 22%]", "2/9 tests"},
			{"===== 1 failed, 1 passed in 0.1s =====", ""}, {"deploying", ""},
		},
		"pytest -q, twice": {
			{"........................................ [ 40%]", "40/100"},
			{"...F.................................... [ 80%]", "80/100"},
			{"........................................ [ 20%]", "20/100"},
		},
		"Playwright, line": {
			{"Running 500 tests using 4 workers", ""},
			{"[312/500] [chromium] › a.spec.ts:3:1 › opens", "312/500 tests"},
			{"[311/500] [chromium] › b.spec.ts:3:1 › opens", "312/500 tests"},
			{"[1/2] of something else", "312/500 tests"},
			{"· and a dot that a test printed", "312/500 tests"},
		},
		"Playwright, tried again": {
			{"Running 3 tests using 1 worker", ""},
			{"  ✘   1 a.spec.ts:2:1 › opens (24ms)", "1/3 tests"},
			{"  ✓   2 a.spec.ts:2:1 › opens (retry #1) (24ms)", "1/3 tests"},
			{"·", "1/3 tests"},
			{"  -   3 a.spec.ts:3:1 › closes", "2/3 tests"},
		},
		"Playwright, dots": {
			{"Running 5 tests using 1 worker, shard 1 of 3", ""},
			{"·××±°", "3/5 tests"},
			{"FT", "5/5 tests"},
		},
		"Playwright, a test prints between the dots": {
			{"Running 9 tests using 1 worker", ""}, {"··hello · you", "2/9 tests"}, {"step 2/5", "2/9 tests"}, {"hello·", "3/9 tests"}, {"·F·", "6/9 tests"},
		},
		"cargo, two programs": {
			{"running 2 tests", ""},
			{"test a::b ... ok", "1/2 tests"},
			{"test a::c has been running for over 60 seconds", "1/2 tests"},
			{"test a::c ... ignored, slow", "2/2 tests"},
			{"running 3 tests", ""},
			{"test src/lib.rs - f (line 3) ... FAILED", "1/3 tests"},
			{"running 0 tests", "1/3 tests"},
		},
		"cargo, one test at a time that prints": {
			{"running 3 tests", ""}, {"test a::b ... hello", "1/3 tests"}, {"ok", "1/3 tests"}, {"test a::c ... ok", "2/3 tests"},
		},
		"cargo test -q": {
			{"running 300 tests", ""}, {dots(87) + " 87/300", "87/300 tests"}, {".i. 90/300", "90/300 tests"}, {"a::b --- FAILED", "90/300 tests"},
			{dots(87) + " 177/300", "177/300 tests"}, {dots(39), "216/300 tests"},
		},
		"TAP with a plan in front": {
			{"TAP version 14", ""}, {"1..3", ""}, {"ok 1 - a", "1/3 tests"}, {"not ok 2 - b", "2/3 tests"}, {"ok", "3/3 tests"},
		},
		"TAP, tests inside a test": {
			{"1..3", ""}, {"# Subtest: a", ""}, {"    1..2", ""}, {"    ok 1", ""}, {"    ok 2", ""}, {"ok 1 - a", "1/3 tests"},
			{"    ok 1 - x", "1/3 tests"}, {"    1..1", "1/3 tests"}, {"ok 2 - b", "2/3 tests"},
		},
		"TAP with a plan at the end": {
			{"ok 1 - a", ""}, {"ok 2 - b", ""}, {"1..2", ""},
		},
		// They say how many tests there were. What counts in their output is a test.
		"go test -json": {
			{`{"Action":"run","Package":"m/p1","Test":"TestA"}`, ""},
			{`{"Action":"output","Package":"m/p1","Test":"TestA","Output":"step 1/5"}`, ""},
			{`{"Action":"output","Package":"m/p1","Test":"TestA","Output":"step 2/5"}`, ""},
			{`{"Action":"pass","Package":"m/p1","Test":"TestA","Elapsed":0.02}`, ""},
		},
		"go test -v": {{"=== RUN   TestA", ""}, {"    a_test.go:3: step 1/5", ""}, {"    a_test.go:3: step 2/5", ""}, {"--- PASS: TestA (0.00s)", ""}},
		"go test":    {{"ok  \tm/p1\t0.2s", ""}, {"step 1/5", ""}, {"step 2/5", ""}},
		"vitest":     {{" RUN  v5.1.2 /src", ""}, {"step 1/5", ""}, {"step 2/5", ""}},
		"jest":       {{"PASS ./a.test.js", ""}, {"step 1/5", ""}, {"step 2/5", ""}},
		"node --test": {
			{"[4/4] Building fresh packages...", ""}, {"TAP version 13", ""}, {"# step 1/5", ""}, {"# step 2/5", ""}, {"ok 1 - a", ""},
		},
	} {
		t.Run(name, e.run)
	}
}

// The lines are written by hand. A page beside them says what they follow.
func TestTrainingsAndRenders(t *testing.T) {
	for name, e := range map[string]each{
		"plain": {
			{"step 1200/50000 loss 2.31", ""}, {"step 1300/50000 loss 2.29", "1300/50000"}, {"step 1400/50000 loss nan", "1400/50000"},
		},
		"epochs win over steps": {
			{"Epoch 1/300", ""}, {"step 1/500", ""}, {"step 2/500", ""}, {"Epoch 2/300", "1/300"},
			{"step 1/500", "1/300"}, {"step 400/500", "1/300"}, {"Epoch 3/300", "2/300"},
		},
		"epochs and steps in one line": {
			{"Epoch [1/5], Step [100/600], Loss: 0.41", ""}, {"Epoch [1/5], Step [200/600], Loss: 0.40", ""},
			{"Epoch [2/5], Step [100/600], Loss: 0.31", "1/5"},
		},
		"a line at the end of each epoch": {{"Epoch 1/3 loss 0.7", ""}, {"Epoch 2/3 loss 0.6", "2/3"}},
		"a line at both ends of each epoch": {
			{"Epoch 1/3", ""}, {"Epoch 1/3 loss 0.7", "1/3"}, {"Epoch 2/3", "1/3"}, {"Epoch 2/3 loss 0.6", "2/3"}, {"Epoch 3/3", "2/3"},
		},
		"a loop inside without a name": {
			{"batch 1/4", ""}, {"batch 4/4", "4/4"}, {"batch 1/4", ""}, {"batch 3/4", ""},
		},
		"a loop around it whose first round runs": {
			{"image 1/20", ""}, {"tile 1/9", ""}, {"tile 5/9", ""}, {"tile 9/9", ""}, {"image 2/20", "2/20"}, {"tile 1/9", "2/20"}, {"tile 5/9", "2/20"},
		},
		"epochs inside a fold": {
			{"Fold 1/5", ""}, {"Epoch 1/3", ""}, {"Epoch 2/3", ""}, {"Epoch 3/3", ""}, {"Fold 2/5", "1/5"}, {"Epoch 1/3", "1/5"}, {"Epoch 2/3", "1/5"},
		},
		// https://github.com/tqdm/tqdm#readme
		"tqdm": {
			{" 62%|██████▏   | 312/500 [00:10<00:06, 31.20it/s]", ""}, {" 63%|██████▎   | 313/500 [00:10<00:06, 1.20s/it]", "313/500"},
		},
		"tqdm --ascii": {
			{" 62%|###   | 312/500 [00:10<00:06, 31.20it/s]", ""}, {" 80%|####  | 400/500 [00:13<00:03, 31.20it/s]", "400/500"},
		},
		"tqdm, bytes": {
			{"Compressed:  42%|█████▎   | 148M/352M [00:14<00:19, 10.9MB/s]", ""}, {"Compressed:  60%|██████▎  | 211M/352M [00:20<00:13, 10.9MB/s]", "60/100"},
		},
		"tqdm over the epochs": {
			{"Epochs:  10%|█    | 1/10 [00:10<01:30, 10.00s/it]", ""}, {"Epochs:  20%|██   | 2/10 [00:20<01:20, 10.00s/it]", "2/10"},
		},
		"tqdm inside each epoch": {
			{"Epoch 1/3:  62%|███  | 312/500 [00:10<00:06, 31.20it/s]", ""}, {"Epoch 2/3:   1%|     | 5/500 [00:00<00:16, 31.20it/s]", "1/3"},
		},
		// https://github.com/pytorch/examples/blob/main/mnist/main.py: nothing says how many epochs there are.
		"PyTorch, MNIST": {
			{"Train Epoch: 1 [0/60000 (0%)]\tLoss: 2.299823", ""}, {"Train Epoch: 1 [640/60000 (1%)]\tLoss: 1.710893", ""},
			{"Train Epoch: 1 [1280/60000 (2%)]\tLoss: 0.919120", ""},
			{"Test set: Average loss: 0.0468, Accuracy: 9842/10000 (98%)", ""}, {"Test set: Average loss: 0.0347, Accuracy: 9885/10000 (99%)", ""},
		},
		// https://docs.pytorch.org/tutorials/beginner/basics/quickstart_tutorial.html
		"PyTorch, quickstart": {
			{"Epoch 1", ""}, {"-------------------------------", ""}, {"loss: 2.303494  [   64/60000]", ""}, {"loss: 2.294637  [ 6464/60000]", ""},
			{" Accuracy: 44.7%, Avg loss: 2.154514 ", ""}, {" Accuracy: 57.1%, Avg loss: 1.888836 ", ""},
		},
		// https://lightning.ai/docs/pytorch/stable/common/progress_bar.html: the same, and the bar of the tests stands beside it.
		"Lightning": {
			{"Epoch 0:  62%|███  | 312/500 [00:10<00:06, 31.20it/s, v_num=0]", ""},
			{"Validation DataLoader 0:  40%|##  | 4/10 [00:00<00:00]", ""}, {"Validation DataLoader 0:  50%|##  | 5/10 [00:00<00:00]", ""},
		},
		// https://github.com/huggingface/pytorch-image-models/blob/main/train.py: epoch 0, and nothing says how many.
		"timm": {
			{"Train: 0 [   0/1251 (  0%)]  Loss: 6.9", ""}, {"Train: 0 [  50/1251 (  4%)]  Loss: 6.8", ""}, {"Train: 0 [ 100/1251 (  8%)]  Loss: 6.7", ""},
		},
		// https://docs.blender.org/manual/en/latest/advanced/command_line/render.html renders a range of frames; the
		// page shows no output. It names the frame, and never how many.
		"Blender": {
			{"Fra:1 Mem:12.61M (Peak 13.21M) | Time:00:00.41 | Sample 1/128", ""}, {"Fra:1 Mem:12.61M (Peak 13.21M) | Time:00:00.61 | Sample 32/128", ""},
			{"Fra:2 Mem:12.61M (Peak 13.21M) | Time:00:00.41 | Sample 1/128", ""},
		},
		"frames with a total": {
			{"Fra:311/500 Mem:12.61M", ""}, {"Fra:312/500 Mem:12.61M", "312/500"}, {"Sample 12/128", "312/500"},
		},
		"Frame": {{"Frame 311/500", ""}, {"Frame 312/500", "311/500"}},
		// https://ffmpeg.org/ffmpeg.html, -stats: how far, and never of how much.
		"ffmpeg": {
			{"  Duration: 00:05:00.00, start: 0.000000, bitrate: 1205 kb/s", ""},
			{"frame=  312 fps= 24 q=28.0 size=    1024KiB time=00:00:13.00 bitrate= 645.3kbits/s speed=1.02x", ""},
			{"frame=  500 fps= 24 q=28.0 size=    2048KiB time=00:00:20.83 bitrate= 805.3kbits/s speed=1.02x", ""},
		},
		// https://ninja-build.org/manual.html, NINJA_STATUS
		"ninja":                {{"[311/500] Building CXX object a.o", ""}, {"[312/500] Linking CXX executable b", "312/500"}},
		"docker build":         {{"#5 [1/6] FROM node", ""}, {"#6 [2/6] RUN npm ci", "2/6"}, {"#7 [3/6] COPY . .", "3/6"}},
		"percent at the start": {{"61% done", ""}, {"62.5% done", "62/100"}},
		"percent at the end":   {{"Rendering 61%", ""}, {"Rendering 62%", "62/100"}},
		"percent in brackets":  {{"[ 61%] Building CXX object a.o", ""}, {"[ 62%] Linking CXX executable b", "62/100"}},
		"12 of 300":            {{"Page 12 of 300", ""}, {"Page 13 of 300", "13/300"}},
		"a download":           {{"Downloading 120/500 MB", ""}, {"Downloading 130/500 MB", "130/500"}},
		"one after the other": {
			{"Fetching 1/2", ""}, {"Fetching 2/2", "2/2"}, {"step 1/50", ""}, {"step 2/50", "2/50"},
		},
		"a total that grows": {
			{"[0 / 5] checking", ""}, {"[12 / 48] 3 actions running", "12/48"}, {"[13 / 48] 3 actions running", "13/48"},
			{"[700 / 812] 8 actions running", "700/812"}, {"[701 / 812] 8 actions running", "701/812"},
		},
		"a database that comes late": {
			{"waiting for the database, attempt 1/5", ""}, {"waiting for the database, attempt 2/5", ""}, {"connected", ""},
			{"step 1/50000 loss 9.1", ""}, {"step 2/50000 loss 9.0", "2/50000"}, {"step 40000/50000 loss 1.2", "40000/50000"},
		},
		"a part of something that came once": {
			{"Transferred 349/355 items from the weights", ""}, {"1/100 2.1G 0.5", ""}, {"2/100 2.2G 0.4", "2/100"},
		},
		"the work goes on without a number": {
			{"step 1/50", ""}, {"step 2/50", "2/50"}, {"saving", "2/50"}, {"sending", ""}, {"step 3/50", "3/50"}, {"saving", "3/50"}, {"sending", "3/50"},
		},
	} {
		t.Run(name, e.run)
	}
}

// A training with one bar for all its steps, and a second one for its tests every 100 steps.
func TestTestsInsideATraining(t *testing.T) {
	c := New(16)
	for step := 1; step <= 500; step++ {
		c.Open(fmt.Sprintf("%3d%%|##  | %d/500 [00:10<00:06, 31.20it/s]", step/5, step))
		if got := count(c); step > 1 && got != fmt.Sprintf("%d/500", step) {
			t.Fatalf("step %d: %q", step, got)
		}
		if step%100 > 0 {
			continue
		}
		for i := range 11 {
			c.Open(fmt.Sprintf("%3d%%|##  | %d/10 [00:00<00:00, 31.20it/s]", i*10, i))
			if got := count(c); got != "" && got != fmt.Sprintf("%d/500", step) {
				t.Fatalf("test %d after step %d: %q", i, step, got)
			}
		}
	}
}

// A bar that was left early keeps the count of the work after it back only for a while.
func TestABarThatWasLeft(t *testing.T) {
	c := New(16)
	for i := range 5 {
		c.Line(fmt.Sprintf("calibrating:  %d%%|#   | %d/500 [00:01<00:09]", i*10, i*50))
	}
	since := 0
	for i := range 200 {
		c.Line(fmt.Sprintf("training:  %d%%|#   | %d/10000 [00:01<00:09]", i/100, i))
		switch got := count(c); got {
		case "":
		case "200/500":
			if i > 0 {
				t.Fatalf("line %d: %q", i, got)
			}
		case fmt.Sprintf("%d/10000", i):
			since++
		default:
			t.Fatalf("line %d: %q", i, got)
		}
	}
	if since < 150 {
		t.Fatalf("%d of 200 lines show the training", since)
	}
}

func TestNothingToCount(t *testing.T) {
	for name, text := range map[string]string{
		"date":        "24/12/2026 backup\n25/12/2026 backup\n01/12 08:00:01 backup\n02/12 08:00:01 backup\n2026/01/12 x\n2026/02/12 x",
		"version":     "using v1/2\nusing v2/2\nlib 1.1/2\nlib 1.2/2\nnode 1/2.5\nnode 2/2.5",
		"path":        "open /data/1/20\nopen /data/2/20\nopen a/1/20\nopen a/2/20\nopen 1/20/x\nopen 2/20/x\nC:\\1/20\nC:\\2/20",
		"recipe":      "add 1/4 cup milk\nadd 3/4 cup sugar",
		"once":        "it took 1/2 of the time",
		"address":     "http://10.0.0.1:80/443 up\nhttp://10.0.0.1:81/443 up\n10.0.0.0/24 up\n10.0.0.8/24 up",
		"ratio":       "cache hit ratio 640/1000\ncache hit ratio 812/1000",
		"load":        "CPU load: 23%\nCPU load: 27%\n23% cpu\n27% cpu\nGPU 0: 60%\nGPU 0: 62%\n23% of the cpu\n24% of the cpu",
		"coverage":    "src/a.py   20   3   85%\nsrc/b.py   20   2   90%\nTOTAL   40   5   88%",
		"accuracy":    "val_acc 61%\nval_acc 62%\nAccuracy: 9500/10000\nAccuracy: 9600/10000",
		"in words":    "accuracy on the 10000 test images: 91%\naccuracy on the 10000 test images: 92%\nDisk usage is 45%\nDisk usage is 46%\nnow at 45%\nnow at 46%",
		"iterations":  "iter 100: loss 2.31, time 97.30ms, mfu 10.51%\niter 200: loss 2.29, time 97.10ms, mfu 11.02%",
		"memory":      "VRAM 12/24 GB\nVRAM 13/24 GB\nGPU 0: 11 / 24 GB, 61 C\nGPU 0: 12 / 24 GB, 62 C",
		"how good":    "agent solved 3 of 10 levels\nagent solved 4 of 10 levels\nPassed 3 of 10 checks\nPassed 4 of 10 checks",
		"tries":       "attempt 1/5\nattempt 2/5\nretry 1 of 3\nretry 2 of 3\n1/5 attempts\n2/5 attempts\nwaiting for the database (1/30)\nwaiting for the database (2/30)",
		"no better":   "patience 1/10\npatience 2/10\nno improvement for 1/10 epochs\nno improvement for 2/10 epochs\nbest so far: epoch 3/300\nbest so far: epoch 7/300",
		"same again":  "Epoch 3/10\nEpoch 3/10\nEpoch 3/10",
		"too much":    "step 5/3\nstep 6/3\nx 1/9999999999\nx 2/9999999999\n101%\n102%",
		"no runner":   "collected 5 items from the shop\nRunning 5 tests\nrunning 3 tests from ./a_test.ts\ntest a ... ok",
		"only a plan": "1..10",
		"empty":       "\n \n/\n%\n of \n[%]\n[/]",
	} {
		c := New(16)
		for line := range strings.Lines(text) {
			c.Line(strings.TrimSuffix(line, "\n"))
			if got := count(c); got != "" {
				t.Errorf("%s: %q after %q", name, got, line)
			}
		}
	}
}

// A line that comes in piece by piece ends with the same count as a whole one.
func TestOpenLineGrows(t *testing.T) {
	for _, file := range []string{"pytest.bad.txt", "pytest-q.good.txt", "pytest-v.good.txt", "playwright.bad.txt", "playwright-ci.bad.txt", "cargo.good.txt", "node.good.txt"} {
		whole, pieces := New(16), New(16)
		for _, line := range lines(t, file) {
			for i := range len(line) + 1 {
				pieces.Open(line[:i])
			}
			open := count(pieces)
			whole.Line(line)
			pieces.Line(line)
			if want := count(whole); open != want || count(pieces) != want {
				t.Fatalf("%s: %q open, %q ended, %q whole, at %q", file, open, count(pieces), want, line)
			}
		}
	}
}

// The letters of a line that still grows count, unless a line before it showed that they cannot be trusted.
func TestOpenLineOfPytest(t *testing.T) {
	c := New(16)
	c.Line("collected 10 items")
	for _, s := range (each{{"a.py ..", "2/10 tests"}, {"a.py ..F.", "4/10 tests"}, {"a.py ..F.  [ 40%]", "4/10 tests"}}) {
		if c.Open(s[0]); count(c) != s[1] {
			t.Errorf("%q: %q, want %q", s[0], count(c), s[1])
		}
	}
	c.Line("a.py ..F.  [ 40%]")
	c.Line("b.py .printed")
	if c.Open("..."); count(c) != "4/10 tests" {
		t.Errorf("behind a line without a percentage: %q", count(c))
	}
}

func TestOpenLineWrittenOver(t *testing.T) {
	c := New(16)
	for i := range 500 {
		c.Open(fmt.Sprintf("%3d%%|%-10s| %d/500 [00:10<00:06, 31.20it/s]", i/5, strings.Repeat("█", i/50), i))
		want := fmt.Sprintf("%d/500", i)
		if i == 0 {
			want = ""
		}
		if got := count(c); got != want {
			t.Fatalf("at %d: %q", i, got)
		}
	}
	c.Line("100%|██████████| 500/500 [00:16<00:00, 31.20it/s]")
	if got := count(c); got != "500/500" {
		t.Fatal(got)
	}
}

// More forms than are remembered: a loop whose first round runs stays, and what came once makes room.
func TestManyForms(t *testing.T) {
	name := func(i int) string { return string([]byte{'a' + byte(i/26), 'a' + byte(i%26)}) }
	c := New(16)
	c.Line("image 1/20")
	for i := range 200 {
		c.Line("x" + name(i) + " 3/7")
	}
	c.Line("image 2/20")
	if got := count(c); got != "2/20" {
		t.Errorf("the loop around them all: %q", got)
	}

	c = New(16)
	for i := range 200 {
		c.Line("x" + name(i) + " 3/7")
	}
	c.Line("last 1/9")
	c.Line("last 2/9")
	if got := count(c); got != "2/9" {
		t.Errorf("the last one: %q", got)
	}
	if n := len(c.forms); n != 16 {
		t.Errorf("%d forms are remembered", n)
	}

	c = New(16)
	for i := range 200 {
		c.Line("x" + name(i) + " 1/7") // each can be around what comes after it
	}
	c.Line("last 1/9")
	c.Line("last 2/9")
	if got := count(c); got != "" {
		t.Errorf("behind 200 loops: %q", got)
	}
}

func FuzzCounter(f *testing.F) {
	for _, s := range []string{
		"collected 5 items\na.py ..\n... [100%]\n=== x ===", "Running 3 tests using 1 worker\n[2/3] a\n·F×\n✓ 1 a", "running 2 tests\ntest a ... ok",
		"1..2\nok 1\nnot ok 2 - b\n1..2", "Epoch 1/3\nstep 4/5\nEpoch 2/3\nEpoch 1", " 62%|██| 312/500 [x]\n 63%|██| 313/500 [x]", "1 of 3\n2 of 3\n[ 6%] a\n7.5%",
		"running 9 tests\n... 3/9\n..", "a 1/4\nb 1/2\nb 2/2\na 2/8\na 1/8", "collected 3 items\n.E [ 33%]\nx\n. [ 66%]\n=== 1 in 2 ===\ns 1/2\ns 2/2",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		whole, pieces := New(3), New(3)
		for line := range strings.Lines(text) {
			line = strings.TrimSuffix(line, "\n")
			pieces.Open(line[:len(line)/2])
			pieces.Count()
			whole.Line(line)
			pieces.Line(line)
			n, ok := whole.Count()
			if ok && (n.Done < 0 || n.Done > n.Total || n.Total < 1) || !ok && n != (Count{}) {
				t.Fatalf("%v, %v after %q", n, ok, line)
			}
			if count(whole) != count(pieces) {
				t.Fatalf("%q whole, %q in pieces, after %q", count(whole), count(pieces), line)
			}
		}
	})
}

// A line of 1 MiB takes a time that grows with its length alone, whatever is in it.
func TestLongLines(t *testing.T) {
	for _, piece := range []string{"1/2/", "1 of 2 ", "7%", "9", "a b ", "....", "::x PASSEDx", "[", "test ... ", "·", "· ", " ... 1/9", "epoch 1/2 "} {
		line := strings.Repeat(piece, 1<<20/len(piece))
		for _, before := range []string{"Epoch 1/9", "collected 9 items", "Running 9 tests using 1 worker", "running 9 tests"} {
			c := New(16)
			c.Line(before)
			start := time.Now()
			c.Open(line)
			c.Line(line)
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("%q after %q took %v", piece, before, took)
			}
		}
	}
}

// 100 MB, which must take less than 2 s: go test -bench . reads MB/s, and 50 are needed.
func BenchmarkCounter(b *testing.B) {
	for name, text := range map[string]string{
		"log":     "2026-12-24 10:00:01 INFO shop.api: GET /v1/items/12/300 200 in 14 ms, 3 of 9 from the cache",
		"bar":     " 62%|██████▏   | 312/500 [00:10<00:06, 31.20it/s]",
		"pytest":  "tests/test_a.py ..F.sxXE                                   [  2%]",
		"compile": "[312/500] Building CXX object src/CMakeFiles/shop.dir/items.cc.o",
	} {
		b.Run(name, func(b *testing.B) {
			c := New(16)
			if name == "pytest" {
				c.Line("collected 500 items")
			}
			b.SetBytes(int64(len(text) + 1))
			b.ReportAllocs()
			for b.Loop() {
				c.Line(text)
			}
		})
	}
}
