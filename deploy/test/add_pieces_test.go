package deploytest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pieceHome = "var/lib/lunafold/lunafold-machine"

// pieces gives the server an image with this piece (contracts/machine.md §6.9), and leads what root does there into the
// server's folder and to its programs.
func (s *server) pieces(piece string) {
	s.t.Helper()
	bin := filepath.Join(s.root, "bin")
	s.write("docker/pieces/10-test.sh", piece)
	if err := os.MkdirAll(filepath.Join(s.root, "var/lib"), 0o755); err != nil {
		s.t.Fatal(err)
	}
	s.file("install.sh", strings.NewReplacer(
		`"$look_root/var/lib/lunafold`, `"`+s.root+"/var/lib/lunafold",
		"/var/lib/lunafold", s.root+"/var/lib/lunafold",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \\\n", `"PATH=`+bin+`" "SERVER=$SERVER" "TOOLS=$TOOLS" AS_ROOT=1 \`+"\n",
	).Replace(readFile(s.t, installScript)))
	s.script = filepath.Join(s.root, "install.sh")
}

// An add runs the image's pieces too: what they find goes into the files before the start, their words are lines of the
// add, an add that finds the server so leaves it alone, and a no takes them away.
func TestAddWithPieces(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		control := "volume " + filepath.Join(s.root, pieceHome) + "/control:/run/lunafold-host"
		s.pieces("echo $* >> '" + s.root + "/ran'\nif [ $1 = before ]; then echo 'env LUNAFOLD_HOST_POWEROFF=yes'; echo '" + control +
			"'; echo 'device /dev/dri'; echo 'say Ready to stop.'; fi\n")
		more := "LUNAFOLD_HOST_POWEROFF=yes\n"
		// Docker gives this server no card, so it starts without one.
		r := s.report("--at-home")
		if r.code != 0 || !strings.Contains(r.stdout, "\n> Ready to stop.\nstep=files\n") || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || s.count("server.starts") != 1 {
			t.Fatalf("status %d, %d starts\n%s%s", r.code, s.count("server.starts"), r.stdout, r.stderr)
		}
		if got := s.read("home/.lunafold/machine.env"); got != machineEnv()+more {
			t.Errorf("machine.env has\n%s", got)
		}
		mounts := "server/docker/containers/lunafold-machine/mounts"
		if got := s.read(mounts); got != control+"\n" || strings.Contains(s.read("home/.lunafold/compose.yaml"), "devices:") {
			t.Errorf("the container has %q, compose.yaml\n%s", got, s.read("home/.lunafold/compose.yaml"))
		}
		if got := s.read("ran"); strings.Count(got, "before --name lunafold-machine --image "+image+" --at-home\n") != 1 || strings.Count(got, "after ") != 1 {
			t.Errorf("the piece ran so:\n%s", got)
		}
		if _, now := facts(t, s.check().stdout); now["at_home"] != "yes" {
			t.Errorf("the look says at_home=%s", now["at_home"])
		}

		// The same add again finds it so. One that was cut off between the files and the start does not.
		s.pieces("if [ $1 = before ]; then echo 'env LUNAFOLD_HOST_POWEROFF=yes'; echo '" + control + "'; fi\n")
		if r := s.report(); r.code != 0 || s.count("server.starts") != 1 {
			t.Errorf("the second add: status %d, %d starts\n%s", r.code, s.count("server.starts"), r.stdout)
		}
		s.without(mounts)
		if r := s.report(); r.code != 0 || s.count("server.starts") != 2 || s.read(mounts) != control+"\n" {
			t.Errorf("after a cut: status %d, %d starts\n%s", r.code, s.count("server.starts"), r.stdout)
		}
		s.keepsSecrets(t)

		// One that is connected has nothing to do, until a computer of the owner's sees it in its own network: once.
		s = newServer(t, sh)
		s.pieces("echo $* >> '" + s.root + "/ran'\n")
		looks["connected"](s)
		const nothing = "step=look\noutcome=connected\n"
		if r := s.report(); r.stdout != nothing || s.read("ran") != "" {
			t.Errorf("a connected one: %+v\n%s", r, s.read("ran"))
		}
		if r := s.report("--at-home"); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || strings.Count(s.read("ran"), " --at-home\n") != 2 {
			t.Errorf("a connected one that is told: %+v\n%s", r, s.read("ran"))
		}
		s.without("ran")
		if r := s.report("--at-home"); r.stdout != nothing || s.read("ran") != "" {
			t.Errorf("a connected one that was told: %+v\n%s", r, s.read("ran"))
		}
		// What he says of the graphics card counts each time: the card's page shows this command.
		for _, says := range []string{"--gpu", "--no-gpu", "--gpu"} {
			s.without("ran")
			if r := s.report(says); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || strings.Count(s.read("ran"), " --at-home "+says+"\n") != 2 || s.count("server.starts") != 1 {
				t.Errorf("a connected one and %s: %+v\n%s", says, r, s.read("ran"))
			}
		}

		// The owner says no on his phone.
		s = newServer(t, sh)
		s.pieces("echo $1 >> '" + s.root + "/ran'\nif [ $1 = before ]; then echo 'env LUNAFOLD_HOST_POWEROFF=yes'; fi\n")
		s.write("who", "refused - -\n")
		screen, code := s.add(t, "")
		if code != 1 || s.read("ran") != "before\nafter\nremove\n" || has(s.root, "var/lib/lunafold") || has(s.home, ".lunafold") {
			t.Errorf("after a no: status %d, the piece ran %q\n%s", code, s.read("ran"), screen)
		}
	})
}
