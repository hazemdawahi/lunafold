package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A person copies a private project, and starts a command in the copy while it is still being made. The mark of the copy comes in the
// time in which `run` waits for the files that are "on their way" (D-1179). From then on the copy is private: no command of it may go to
// another machine (jobs.md §13.10), and nobody may hear its text. The real command line, daemon and file sync; only the hub is played.
func TestRunInACopyOfAPrivateProject(t *testing.T) {
	r := realRig(t)
	jobs := newJobsHub(t, r) // its list is there before the daemon starts
	r.startDaemon(t)
	r.router.Handle("PUT /v1/ns/"+r.spaceID+"/keep/{id}", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.KeepResponse{Rev: 1})
	})
	work := filepath.Join(r.home, "work")
	put := func(name, text string) {
		t.Helper()
		name = filepath.Join(work, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	project := func(dir string) {
		put(dir+"/.git/HEAD", "ref: refs/heads/main\n")
		put(dir+"/.git/index", "the index of a private project")
		put(dir+"/notes.txt", "what nobody else may read")
	}
	project("secret-client")
	if code, out, errOut := r.run(t, "", "projects", "--keep-here", filepath.Join(work, "secret-client")); code != 0 {
		t.Fatalf("keep: %d %q %q", code, out, errOut)
	}
	mark := filepath.Join(work, "secret-client", ".git", "lunafold-keep-here")
	var id []byte
	within(t, synced, "the mark of the private project", func() bool { id, _ = os.ReadFile(mark); return len(id) > 0 })

	project("secret-client copy") // the mark comes last
	t.Chdir(filepath.Join(work, "secret-client copy"))
	e, _, _ := r.env("", "run", "my", "pc", "--", "python", "bid_for_acme.py")
	out := &lockedOut{}
	e.Stdout, e.Stderr = out, out
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ended := make(chan int, 1)
	go func() { ended <- Run(ctx, e) }()
	var code int
	for !strings.Contains(out.String(), "on their way to your hub") {
		select {
		case code = <-ended:
			t.Fatalf("run ended before the mark came: %d %s", code, out.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	put("secret-client copy/.git/lunafold-keep-here", string(id)) // the copy is whole now
	code = <-ended
	if !strings.Contains(out.String(), "Nothing was started: This project stays on this computer only.") {
		t.Errorf("run ended with %d and said: %s", code, out.String())
	}
	for _, p := range jobs.sent() {
		t.Errorf("the hub and My PC heard of a private project: folder %q, command %q, author %+v", p.Cwd, p.Command, p.Git)
	}
}
