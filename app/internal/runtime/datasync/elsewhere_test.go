//go:build darwin || linux

package datasync

import (
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A server that has only some of the owner's projects (server-projects.md §4), with the real layer, store and pipe. The owner has
// api and lib, the server has api, and what it has beside that it keeps for itself.

// looks has d look for as long as a delete takes to be believed.
func (s *scene) looks(d *device) {
	s.t.Helper()
	seen := func() int {
		d.loop.mu.Lock()
		defer d.loop.mu.Unlock()
		return d.loop.spots[spaceID].seen
	}
	for range 3 {
		s.time.Advance(2 * contract.DataSettleMs * time.Millisecond)
		was := seen()
		d.loop.Scanned(spaceID)
		s.until("a look", func() bool { return seen() > was })
	}
}

// living are the versions of the router that are not deleted.
func (s *scene) living() map[string]int64 {
	out := map[string]int64{}
	for _, set := range s.hub.Hub.All(spaceID) {
		if set.DeletedAt == nil {
			out[set.Path] = set.Version
		}
	}
	return out
}

func (s *scene) uses(d *device, projects ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.used = projects
}

func TestBigFilesBesideAServersProjects(t *testing.T) {
	model, result, own := noise(1, 5*mib), noise(2, 5*mib), noise(3, 5*mib)
	for _, c := range []struct {
		name string
		do   func(t *testing.T, s *scene, move func(from, to string))
		at   map[string]string // where the server has them then
	}{
		{"the project got a name that is taken", func(_ *testing.T, _ *scene, move func(from, to string)) { move("api", "lib") },
			map[string]string{"lib/data/model.bin": model, "lib/runs/last.pt": result}},
		{"its folders did", func(_ *testing.T, _ *scene, move func(from, to string)) {
			move("api/data", "lib/data")
			move("api/runs", "lib/runs")
		}, map[string]string{"lib/data/model.bin": model, "lib/runs/last.pt": result}},
		{"a new file there", func(_ *testing.T, s *scene, _ func(from, to string)) { s.gpu.write("lib/runs/last.pt", own) },
			map[string]string{"api/data/model.bin": model, "api/runs/last.pt": result, "lib/runs/last.pt": own}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newScene(t)
			s.uses(s.gpu, "api")
			s.mac.write("api/data/model.bin", model)
			s.mac.write("lib/runs/last.pt", "the owner's own")
			s.start()
			s.until("the server has the model", s.holds(s.gpu, "api/data/model.bin", 1))
			s.gpu.write("api/runs/last.pt", result)
			s.gpu.loop.Changed(spaceID, nil)
			s.until("the result comes home", func() bool { return s.mac.read("api/runs/last.pt") == result })
			s.until("the router knows both", func() bool { return s.holds(s.mac, "api/runs/last.pt", 1)() && s.holds(s.gpu, "api/runs/last.pt", 1)() })
			before := s.living()
			c.do(t, s, func(from, to string) {
				t.Helper()
				if err := os.MkdirAll(s.gpu.path("lib"), 0o755); err != nil {
					t.Fatal(err)
				}
				_ = os.Remove(s.gpu.path(to))
				if err := os.Rename(s.gpu.path(from), s.gpu.path(to)); err != nil {
					t.Fatal(err)
				}
			})
			s.looks(s.gpu)
			s.pass(10 * time.Minute) // time for what would come of it
			if now := s.living(); !maps.Equal(now, before) {
				t.Errorf("the router has %v, and had %v", now, before)
			}
			for p, want := range map[string]string{"api/data/model.bin": model, "api/runs/last.pt": result, "lib/runs/last.pt": "the owner's own", "lib/data/model.bin": ""} {
				if s.mac.read(p) != want {
					t.Errorf("the owner's %s is another file", p)
				}
			}
			for p, want := range c.at {
				if s.gpu.read(p) != want {
					t.Errorf("the server's %s is another file", p)
				}
			}
			if c.at["api/data/model.bin"] != "" {
				return
			}
			// With a free name it is a project of the server, and the result of its job moves with it.
			if err := os.Rename(s.gpu.path("lib"), s.gpu.path("web")); err != nil {
				t.Fatal(err)
			}
			s.uses(s.gpu, "api", "web")
			s.looks(s.gpu)
			s.until("the result is in its new place", func() bool { return s.mac.read("web/runs/last.pt") == result && s.mac.read("api/runs/last.pt") == "" })
			if s.mac.read("lib/runs/last.pt") != "the owner's own" {
				t.Error("the owner's own is another file")
			}
			// And what is deleted there is deleted: the server has no copy any more.
			s.uses(s.gpu, "api")
			if err := os.RemoveAll(s.gpu.path("web")); err != nil {
				t.Fatal(err)
			}
			s.looks(s.gpu)
			s.until("the router knows that the server has it no more", func() bool { return s.hub.Hub.Holders(spaceID, "web/runs/last.pt")[gpuID] == 0 })
			if s.mac.read("web/runs/last.pt") != result {
				t.Error("the owner's result went with the server's")
			}
		})
	}
}

// A job moves the project to a name that is taken, goes on writing its files there, and makes another project in the old place. The
// router hears nothing of all that, and the owner keeps what he has.
func TestBigFilesOfAProjectThatAJobTookAway(t *testing.T) {
	s := newScene(t)
	s.uses(s.gpu, "api")
	model, result := noise(1, 5*mib), noise(2, 5*mib)
	s.mac.write("api/data/model.bin", model)
	s.start()
	s.until("the server has the model", s.holds(s.gpu, "api/data/model.bin", 1))
	s.gpu.write("api/runs/last.pt", result)
	s.gpu.loop.Changed(spaceID, nil)
	s.until("the result comes home", func() bool { return s.mac.read("api/runs/last.pt") == result })
	s.until("the router knows both", func() bool { return s.holds(s.mac, "api/runs/last.pt", 1)() && s.holds(s.gpu, "api/runs/last.pt", 1)() })
	before := s.living()
	if err := os.Rename(s.gpu.path("api"), s.gpu.path("lib")); err != nil {
		t.Fatal(err)
	}
	s.gpu.mu.Lock()
	s.gpu.took = "api"
	s.gpu.mu.Unlock()
	s.looks(s.gpu)
	s.gpu.write("lib/runs/last.pt", noise(3, 5*mib))
	s.gpu.write("lib/data/model.bin", noise(4, 5*mib))
	s.gpu.write("api/data/model.bin", noise(5, 5*mib))
	s.looks(s.gpu)
	s.pass(10 * time.Minute) // time for what would come of it
	if now := s.living(); !maps.Equal(now, before) {
		t.Errorf("the router has %v, and had %v", now, before)
	}
	if s.mac.read("api/data/model.bin") != model || s.mac.read("api/runs/last.pt") != result {
		t.Error("the owner has other files, or none")
	}
}

// A computer renames a project that the server has. The new name is not on the server's list: its copy waits in its trash, and nothing
// is written until a job brings the project.
func TestAProjectThatAComputerRenames(t *testing.T) {
	s := newScene(t)
	s.uses(s.gpu, "api")
	model := noise(1, 5*mib)
	s.mac.write("api/data/model.bin", model)
	s.start()
	s.until("the server has the model", s.holds(s.gpu, "api/data/model.bin", 1))
	if err := os.Rename(s.mac.path("api"), s.mac.path("shop")); err != nil {
		t.Fatal(err)
	}
	s.mac.loop.Changed(spaceID, nil)
	s.until("the server's copy went", func() bool { return s.gpu.read("api/data/model.bin") == "" })
	s.until("the router heard of it", func() bool {
		h := s.hub.Hub.Holders(spaceID, "shop/data/model.bin")
		return h[macID] > 0 && h[gpuID] == 0
	})
	s.pass(time.Hour) // the router of the tests sends everything to everybody
	if left, err := os.ReadDir(s.gpu.path("")); err != nil || slices.ContainsFunc(left, func(e os.DirEntry) bool { return e.Name() == "shop" }) {
		t.Errorf("the server has %v, %v", left, err)
	}
	trash, err := s.gpu.store.Trash()
	if err != nil || len(trash) != 1 || trash[0].Set.Path != "api/data/model.bin" {
		t.Errorf("its trash has %+v, %v", trash, err)
	}
	s.uses(s.gpu, "shop")
	s.gpu.loop.Changed(spaceID, nil)
	s.until("a job brought the project", func() bool { return s.gpu.read("shop/data/model.bin") == model })
}

// Only the server has a result when its project leaves the list: the owner renamed the project on a computer that was away. The
// server still gives the file.
func TestAResultOfAProjectThatLeftTheList(t *testing.T) {
	s := newScene(t)
	s.uses(s.gpu, "api")
	model, result := noise(1, 5*mib), noise(2, 5*mib)
	s.mac.write("api/data/model.bin", model)
	s.start()
	s.until("the server has the model", s.holds(s.gpu, "api/data/model.bin", 1))
	s.mac.offline()
	s.gpu.write("api/runs/last.pt", result)
	s.gpu.loop.Changed(spaceID, nil)
	s.until("the router knows the result", s.holds(s.gpu, "api/runs/last.pt", 1))
	if err := os.Rename(s.mac.path("api"), s.mac.path("shop")); err != nil {
		t.Fatal(err)
	}
	s.uses(s.gpu, []string{}...) // a list with nothing on it
	s.looks(s.gpu)
	s.mac.online()
	s.mac.loop.Changed(spaceID, nil)
	s.until("the result comes home", func() bool { return s.mac.read("api/runs/last.pt") == result })
	s.until("the model is under its new name", func() bool {
		return s.mac.read("shop/data/model.bin") == model && s.gpu.read("api/data/model.bin") == ""
	})
}
