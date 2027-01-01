package sync

import (
	"os"
	"strings"
	"testing"
)

// PROOF, not for the repository: many kept branches, packed on both computers by git itself or by hand, a computer that is off meanwhile, a commit.
func TestStormrefsProof(t *testing.T) {
	for _, self := range []bool{true, false} {
		name := "by hand"
		if self {
			name = "by git itself"
		}
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Desktop", "Server")
			mac, desk := r.devs[0], r.devs[1]
			for _, d := range r.devs {
				d.git("config", "maintenance.autoDetach", "false")
			}
			want := map[string]string{}
			loose := func(d *device) (n int) {
				for b := range want {
					if _, err := os.Stat(d.abs(".git/refs/heads/" + b)); err == nil {
						n++
					}
				}
				return n
			}
			all := 14
			for i := range all {
				mine, theirs := mac.commit("mac"+string(rune('a'+i))), desk.commit("desk"+string(rune('a'+i)))
				mac.flush()
				desk.flush()
				r.settle()
				want[from("main", "Desktop", theirs)], want["main"] = theirs, mine
			}
			t.Logf("git %s; before: %d branches; files Mac %d, Desktop %d, Server %d", mac.git("version"), len(want), loose(mac), loose(desk), loose(r.devs[2]))
			for _, b := range []string{"x1", "x2", "x3"} {
				mac.git("branch", b)
				want[b] = want["main"]
			}
			r.settle()
			desk.stop() // off while the Mac commits and packs
			want["main"] = mac.commit("more")
			if !self {
				mac.git("pack-refs", "--all")
			}
			mac.flush()
			desk.start()
			r.settle()
			r.want(want)
			mac.stop()
			want["main"] = desk.commit("most")
			if !self {
				desk.git("pack-refs", "--all")
			}
			desk.flush()
			mac.start()
			r.settle()
			r.want(want)
			hub := 0
			for b, id := range want {
				if r.c.remoteContent(".git/refs/heads/"+b) == id+"\n" {
					hub++
				} else {
					t.Errorf("the hub has %s not at %s", b, id)
				}
			}
			t.Logf("after: %d branches; files Mac %d, Desktop %d, Server %d, hub %d; packed on the Mac %d", len(want), loose(mac), loose(desk), loose(r.devs[2]), hub, strings.Count(mac.git("for-each-ref", "refs/heads"), "\n")+1)
			if loose(mac) > 3 || loose(desk) > 3 {
				t.Logf("NOT PACKED here")
			}
		})
	}
}
