package tools

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What never leaves this computer stops nothing, and is said by name with the reason and the way out. The target hears of it too, but
// not of what an ignore file names.
func TestRunNamesWhatStaysHere(t *testing.T) {
	private := contract.HomeFiles{Why: contract.HomePrivate, Count: 14, Files: []string{"model/key.pem", "model/.npmrc", "model/a/tls.key"}}
	link := contract.HomeFiles{Why: contract.HomeLink, Count: 1, Files: []string{"model/shared"}}
	elsewhere := contract.HomeFiles{Why: contract.HomeElsewhere, Count: 2, Files: []string{"model/disk", "model/cloud.txt"}}
	ignored := contract.HomeFiles{Why: contract.HomeIgnored, Count: 4, Files: []string{"model/data/", "model/runs/", "model/x.log"}}
	for name, c := range map[string]struct {
		stays, sent []contract.HomeFiles
		says        []string
	}{
		"all kinds": {[]contract.HomeFiles{private, link, elsewhere, ignored}, []contract.HomeFiles{private, link, elsewhere}, []string{
			"model/key.pem, model/.npmrc, model/a/tls.key and 11 more stay on this computer, since their names say that they can hold keys or passwords. What a command needs of it belongs in .env, whose values go along encrypted. If git tracks it, your other machines have it as it was last committed.",
			"What is behind model/shared stays on this computer, since the link leads to a place that does not go along. Put the files themselves there, then they go along.",
			"model/disk and model/cloud.txt stay on this computer, since Windows keeps them at another place, such as another disk or OneDrive. Your other machines can have an older one.",
			"Ignored files stay on this computer: model/data/, model/runs/, model/x.log and 1 more.",
		}},
		"nothing": {nil, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld()
				w.ordinary = true
				w.flush = func(context.Context, int) (contract.FlushResponse, error) {
					r := flushed(false)
					r.Stays = c.stays
					return r, nil
				}
				w.says("", func(string, *contract.JobView) {})
				there := thereOf(t, w, func(o *ThereOptions) { o.BigFiles = false })
				text := mustRun(t, there, trainAsk)
				holds(t, text, append(c.says, "The folder model goes along, nothing beside it.")...)
				if c.stays == nil {
					lacks(t, text, "stay on this computer", "gnored")
				}
				if sent := w.sent(); len(sent) != 1 || !reflect.DeepEqual(sent[0].Stays, c.sent) {
					t.Errorf("sent %+v", sent)
				}
			})
		})
	}
}

// A value that the hub did not take is a file that did not go: nothing starts, unless the start wants none.
func TestRunWaitsForNoOldValues(t *testing.T) {
	for _, without := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld()
			w.flush = func(context.Context, int) (contract.FlushResponse, error) {
				r := flushed(true)
				r.Values = []string{"model/.env"}
				return r, nil
			}
			w.says("", func(string, *contract.JobView) {})
			ask := trainAsk
			ask.WithoutEnv = without
			_, err := thereOf(t, w, nil).Run(t.Context(), ask, nil)
			if without {
				if err != nil || len(w.sent()) != 1 {
					t.Errorf("%v, %d starts", err, len(w.sent()))
				}
				return
			}
			if want := "Nothing was started: the newest values of model/.env have not reached your hub. Run it again in a minute, or with without_env."; err == nil || err.Error() != want || len(w.sent()) != 0 {
				t.Errorf("%v, %d starts", err, len(w.sent()))
			}
		})
	}
}

// A path in the command that leads out of the project to something that is here is named, and what is no such path is not.
func TestPathsOutside(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(root, "Ada Byron") // as a home folder on a PC often has it
	for _, dir := range []string{"work/model/src", "work/common", "work/model-2"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	whole := filepath.ToSlash(filepath.Join(root, "work", "common"))
	for _, c := range []struct {
		cwd, command string
		want         []string
	}{
		{"work/model", "pip install -e ../common", []string{"../common"}},
		{"work/model", `python train.py --lib="../common" --lib=../common && cd ..`, []string{"../common", ".."}},
		{"work/model/src", "python ../train.py ../../model-2", []string{"../../model-2"}},
		{"work/model", "go test ./... ../nothing", nil},
		{"work/model", `ls "` + whole + `"`, []string{whole}},
		{"work/model", "ls '" + whole + "' ../common", []string{"../common", whole}},
		{"work/model/src", `ls "` + filepath.ToSlash(root) + `/work/model/src/a.py" "` + filepath.ToSlash(root) + `/work/model"`, nil},
		{"work/model", "/usr/bin/env python src/../train.py > /dev/null", nil},
		{"work/model", "curl https://example.com/a/../b", nil},
		{"work/model", "PYTHONPATH=../common:src python train.py", []string{"../common"}},
		{"work/model", "PYTHONPATH=src:../common:../model-2 pytest", []string{"../common", "../model-2"}},
		{"work/model", "docker run -v ../common:/data img", []string{"../common"}},
		{"work/model", "python train.py --data=../common,../model-2 --also [../common]", []string{"../common", "../model-2"}},
	} {
		f := Folder{Dir: filepath.Join(root, filepath.FromSlash(c.cwd)), Cwd: c.cwd, Project: "work/model", Name: "model"}
		if got := pathsOutside(RunAsk{Command: c.command}, f); !slices.Equal(got, c.want) {
			t.Errorf("%s in %s: %q, want %q", c.command, c.cwd, got, c.want)
		}
	}
	f := Folder{Dir: filepath.Join(root, "work"), Cwd: "", Project: "", Name: "work"}
	if got := pathsOutside(RunAsk{Words: []string{"ls", "common/../model", ".."}}, f); !slices.Equal(got, []string{".."}) {
		t.Errorf("in the linked folder itself: %q", got)
	}
	f = Folder{Dir: filepath.Join(root, "work", "model"), Cwd: "work/model", Project: "work/model", Name: "model"}
	if got := pathsOutside(RunAsk{Words: []string{"ls", whole}}, f); !slices.Equal(got, []string{whole}) {
		t.Errorf("a word with a space: %q", got)
	}
	s := &start{folder: Folder{Dir: filepath.Join(root, "work", "model"), Cwd: "work/model", Project: "work/model", Name: "model"}, ask: RunAsk{Command: "pip install -e ../common"},
		v: view{machine: Machine{Name: "gpu-box"}}}
	says, _ := s.goes(contract.FlushResponse{}, false)
	if want := `"../common" is outside of model, so nobody looked whether gpu-box has the same files there.`; !slices.Equal(says, []string{want}) {
		t.Errorf("%q", says)
	}
}

// A start that ended since newer files wait for another command says both ways on.
func TestNothingStartsWithOlderFiles(t *testing.T) {
	said := "python train.py runs on gpu-box and keeps the files that it started with, so your newest edits wait there: src/model.py and 2 more."
	for name, c := range map[string]struct {
		patient bool
		words   []string
		want    string
	}{
		"a person":               {true, []string{"npm", "test"}, "\nTo run with the older files: lunafold run --older-files gpu-box -- npm test\nTo let the edits in: lunafold jobs stop \"python train.py\""},
		"with quotes of his own": {true, []string{"npm test && echo ok"}, "\nTo run with the older files, run it again with --older-files.\nTo let the edits in: lunafold jobs stop \"python train.py\""},
		"an agent":               {false, nil, "\nTo run with the older files, call run again with older_files: true. To let the edits in, end that command with stop_job, when the owner says so."},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld()
				w.says(said, func(_ string, j *contract.JobView) {
					j.NotStarted, j.OlderFiles, j.Failed, j.EndedAt = "files", true, true, num(time.Now().UnixMilli())
				})
				there := thereOf(t, w, func(o *ThereOptions) { o.Patient = c.patient })
				ask := RunAsk{Machine: "gpu-box", Folder: "/dev/model", Words: c.words}
				if c.words == nil {
					ask.Command = "npm test"
				}
				_, err := there.Run(t.Context(), ask, nil)
				if want := `Nothing was started: gpu-box says: "` + said + `"` + c.want; err == nil || err.Error() != want {
					t.Errorf("%v\nwant %s", err, want)
				}
				ask.OlderFiles = true
				_, _ = there.Run(t.Context(), ask, nil)
				if sent := w.sent(); len(sent) != 2 || sent[0].OlderFiles || !sent[1].OlderFiles {
					t.Errorf("sent %+v", sent)
				}
			})
		})
	}
}

// In a terminal a command that failed at once is no success: `lunafold run gpu-box -- npm test && git push` pushes nothing.
func TestRunInATerminalTellsAFailure(t *testing.T) {
	for how, end := range map[string]func(j *contract.JobView){
		"done":    func(*contract.JobView) {},
		"failed":  func(j *contract.JobView) { j.Failed = true },
		"stopped": func(j *contract.JobView) { j.StoppedBy = contract.JobStopperOwner },
		"lost":    func(j *contract.JobView) { j.Lost = true },
	} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld()
			w.says("", func(_ string, j *contract.JobView) { j.EndedAt = num(time.Now().UnixMilli()); end(j) })
			_, err := thereOf(t, w, func(o *ThereOptions) { o.Patient = true }).Run(t.Context(), trainAsk, func(string) {})
			if want := map[bool]error{true: nil, false: ErrEnded}[how == "done"]; err != want {
				t.Errorf("%s: %v", how, err)
			}
		})
	}
}

// On a Windows PC Go's own clock goes on while it sleeps, so the start asks the one that does not.
func TestASleepByTheClockOfTheSystem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		began, slept := time.Now(), time.Duration(0)
		w.flush = func(context.Context, int) (contract.FlushResponse, error) {
			time.Sleep(9 * time.Hour)
			slept = 9 * time.Hour
			return flushed(true), nil
		}
		there := thereOf(t, w, func(o *ThereOptions) {
			o.Patient, o.Awake = true, func() time.Duration { return time.Since(began) - slept }
		})
		_, err := there.Run(t.Context(), trainAsk, func(string) {})
		if err == nil || !strings.Contains(err.Error(), "this computer slept while your files were on their way. Run it again.") || len(w.sent()) != 0 {
			t.Errorf("%v, %d starts", err, len(w.sent()))
		}
	})
}

func TestAwakeGoesOn(t *testing.T) {
	was, at := Awake(), time.Now()
	time.Sleep(200 * time.Millisecond)
	if went, by := Awake()-was, time.Since(at); was < 0 || went < 100*time.Millisecond || went > by+50*time.Millisecond {
		t.Errorf("%v after %v", went, by)
	}
}

// A start that ended since many files are gone on the target alone says how it runs without them, and what brings them back.
func TestNothingStartsWithoutWhatManyDeletesLeft(t *testing.T) {
	const said = "gpu-box deleted src/a.py, src/b.py, src/c.py and 57 more. Your other machines still have them, and a command there runs without them."
	for name, c := range map[string]struct {
		patient bool
		words   []string
		want    string
	}{
		"a person":               {true, []string{"npm", "test"}, "\nTo run without them: lunafold run --older-files gpu-box -- npm test\nTo bring them back there: lunafold run --older-files gpu-box -- lunafold sync reject"},
		"with quotes of his own": {true, []string{"npm test && echo ok"}, "\nTo run without them: run it again with --older-files.\nTo bring them back there: lunafold run --older-files gpu-box -- lunafold sync reject"},
		"an agent":               {false, nil, "\nTo run without them: call run again with older_files: true.\nTo bring them back there: call run with the command lunafold sync reject and older_files: true, when the owner says so."},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld()
				w.says(said, func(_ string, j *contract.JobView) {
					j.NotStarted, j.OlderFiles, j.Failed, j.EndedAt = "files", true, true, num(time.Now().UnixMilli())
				})
				ask := RunAsk{Machine: "gpu-box", Folder: "/dev/model", Words: c.words}
				if c.words == nil {
					ask.Command = "npm test"
				}
				_, err := thereOf(t, w, func(o *ThereOptions) { o.Patient = c.patient }).Run(t.Context(), ask, nil)
				if want := `Nothing was started: gpu-box says: "` + said + `"` + c.want; err == nil || err.Error() != want {
					t.Errorf("%v\nwant %s", err, want)
				}
			})
		})
	}
}

// The same command asked for again while the first still sends files is that one, and the answer says what it can miss.
func TestTheSameCommandAgainWhileFilesGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		w.flush = func(_ context.Context, n int) (contract.FlushResponse, error) {
			if n <= 30 {
				return flushed(true, contract.FlushFile{Path: "model/big.bin", Size: num(2 << 30)}), nil
			}
			return flushed(true), nil
		}
		there := thereOf(t, w, nil)
		if first := mustRun(t, there, trainAsk); strings.Contains(first, "a moment ago") {
			t.Errorf("the first one: %s", first)
		}
		holds(t, mustRun(t, there, trainAsk), "This is the command that you started a moment ago. What you changed since then can be missing in it.")
		time.Sleep(30 * time.Minute)
		if sent := w.sent(); len(sent) != 1 {
			t.Errorf("%d were started", len(sent))
		}
	})
}
