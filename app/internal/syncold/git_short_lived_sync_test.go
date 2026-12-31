package sync

import (
	"slices"
	"strings"
	"testing"
)

// What git and other tools put into .git for a moment stays where it is (state.md §12.1, D-1078), and nothing that git needs
// goes with it: after a fetch, a repack and a gc the repository is whole on the other device too.
func TestGitShortLived(t *testing.T) {
	for file, stays := range map[string]bool{
		"objects/tmp_objdir-incoming-x1/ab/cdef": true, "objects/tmp_objdir-t3-status-x/pack/pack-1.pack": true,
		"objects/pack/tmp_pack_x1": true, "worktrees/task1/index.t3-refresh": true,
		"t3-checkpoint-index-t17-aa": true, "t3-checkpoint-indexes/one": true, ".paseo-watcher-canary-aa-bb": true,
		"objects/pack/multi-pack-index": true, "objects/pack/multi-pack-index.d/multi-pack-index-chain": true,
		"objects/pack/pack-1.pack": false, "objects/pack/.tmp-412-pack-1.pack": false, "objects/info/commit-graphs/commit-graph-chain": false,
		"worktrees/task1/index": false, "index": false, "refs/heads/t3-checkpoint-index": false, "refs/heads/.tmp-x": false,
		"refs/t3/checkpoints/one": false, "FETCH_HEAD": false,
		"modules/lib/objects/pack/multi-pack-index": true, "modules/lib/objects/pack/multi-pack-index.d/multi-pack-index-chain": true,
		"worktrees/task1/modules/lib/objects/pack/tmp_pack_x1": true, "modules/lib/objects/ab/tmp_obj_x1": true, "modules/lib/gc.pid": true,
		"modules/lib/objects/pack/pack-1.pack": false, "modules/lib/objects/pack/.tmp-412-pack-1.pack": false, "modules/gc.pid/HEAD": false,
		"modules/x.lock/HEAD": false, "modules/lib/refs/heads/gc.pid": false,
	} {
		out := false // as the scan asks: the folders first
		for i := range file + "/" {
			if i == len(file) || file[i] == '/' {
				out = out || newRules(nil, true).decide(&frame{}, "shop/.git/"+file[:i], i < len(file)).excluded
			}
		}
		if out != stays {
			t.Errorf("%s stays here: %t, want %t", file, out, stays)
		}
	}

	r := newRepo(t, "Mac", "Mac", "Linux")
	mac, linux := r.devs[0], r.devs[1]
	other := t.TempDir()
	mac.git("clone", "-q", mac.root, other)
	mac.gitIn("", "-C", other, "commit", "-q", "--allow-empty", "-m", "of a colleague")
	mac.git("worktree", "add", "-q", "-b", "task1", "copies/task1")
	left := []string{".git/objects/tmp_objdir-paseo-fetch-1/aa/bb", ".git/worktrees/task1/index.t3-refresh",
		".git/t3-checkpoint-index-t1-a", ".git/t3-checkpoint-indexes/one", ".git/.paseo-watcher-canary-1"}
	for _, p := range left {
		mac.write(p, "for a moment\n")
	}
	r.settle()
	for _, step := range [][]string{
		{"fetch", "-q", other, "main:colleague"}, {"commit", "-q", "--allow-empty", "-m", "one more"},
		{"repack", "-q", "-a", "-d", "--write-midx"}, {"commit-graph", "write", "--reachable", "--split"}, {"gc", "-q", "--prune=now"},
	} {
		mac.git(step...)
		r.settle()
		if got := linux.git("fsck", "--full"); got != "" {
			t.Errorf("after git %v, git fsck on the other device says\n%s", step, got)
		}
		linux.git("multi-pack-index", "verify")
		for _, branch := range []string{"main", "task1"} {
			if got, want := linux.git("rev-parse", branch), mac.git("rev-parse", branch); got != want {
				t.Errorf("after git %v, %s is at %s on the other device, want %s", step, branch, got, want)
			}
		}
	}
	if got, want := linux.git("rev-parse", "colleague"), mac.git("-C", other, "rev-parse", "main"); got != want {
		t.Errorf("the fetched branch is at %s, want %s", got, want)
	}
	for _, p := range r.c.remotePaths(".git") {
		if slices.ContainsFunc(left, func(l string) bool {
			return strings.HasPrefix(p+"/", l+"/") || strings.HasPrefix(p, ".git/objects/tmp_objdir")
		}) {
			t.Errorf("the router has %s", p)
		}
	}
}
