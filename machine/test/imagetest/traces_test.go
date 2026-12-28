package imagetest

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// tracesScript searches the server for TEXTS (grep's -e options) as its root: its files with those of its Docker (the
// logs and the settings of its containers), the files in the machine's container with its volumes, what docker inspect
// and docker logs tell, the environment of every process, the container's too, and the memory of the runner. It prints
// "<place> <path>:<text>" for each text it finds. The program folders of the container are left out: the stand-in
// claude is there, whose script holds what it says.
const tracesScript = `texts() { grep -aoF TEXTS "$@" | sort -u; }
texts -r -D skip /home /root /tmp /var/tmp /var/log /run /etc /var/lib/docker/containers | sed 's/^/server /'
docker exec lunafold-machine grep -raoF -D skip TEXTS /data /home /Users /work /tmp /private /root /run /var /etc | sort -u | sed 's/^/container /'
docker inspect lunafold-machine lunafold-data lunafold-home lunafold-users lunafold-work | texts | sed 's/^/docker-inspect :/'
docker logs lunafold-machine 2>&1 | texts | sed 's/^/docker-logs :/'
cat /proc/[0-9]*/environ 2> /dev/null | texts | sed 's/^/environment :/'
for runner in $(pgrep -x lunafold); do # both of its processes
  while read -r range mode rest; do
    case $mode in rw*) ;; *) continue ;; esac
    from=$((0x${range%-*}))
    dd if=/proc/$runner/mem iflag=skip_bytes,count_bytes bs=64K skip=$from count=$((0x${range#*-} - from)) status=none 2> /dev/null
  done < /proc/$runner/maps
done | texts | sed 's/^/runner-memory :/'
`

var containerID = regexp.MustCompile(`[0-9a-f]{64}`)

// wantTraces checks where on the server, on the computer that ran setup, in the memory of those runs and in the hub each
// text of want is, as "<place> <path>": nowhere else, and for nil nowhere at all (D-355). Each place also holds a text
// that has to be found there, so that a search that sees nothing fails.
func (w *serverWorld) wantTraces(t *testing.T, mac computer, want map[string][]string, runs ...setupResult) {
	t.Helper()
	known := map[string]string{"server": "LUNAFOLD_PROVIDER=own", "container": "agentHome", "docker-inspect": "LUNAFOLD_PROVIDER=own",
		"docker-logs": "runner ready", "environment": "LUNAFOLD_PROVIDER=own", "runner-memory": "LUNAFOLD_PROVIDER=own",
		"computer": "owner@" + serverAlias, "setup-memory": w.adminToken, "hub": "hello from the own server"}
	texts := slices.AppendSeq(slices.Collect(maps.Keys(want)), maps.Values(known))
	found := map[string][]string{}
	places := map[string]bool{} // the places where their known text was found
	note := func(place, path, text string) {
		if text == known[place] {
			places[place] = true
		}
		at := place + " " + containerID.ReplaceAllString(path, "<id>")
		if _, asked := want[text]; asked && !slices.Contains(found[text], at) {
			found[text] = append(found[text], at)
		}
	}

	script := strings.ReplaceAll(tracesScript, "TEXTS", "-e '"+strings.Join(texts, "' -e '")+"'")
	for _, line := range strings.Split(w.mustConsole(t, w.server, "root", script), "\n") {
		place, rest, _ := strings.Cut(line, " ")
		if path, text, ok := cutLast(rest, ":"); ok {
			note(place, path, text)
		}
	}
	search := func(place, root string) {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				var b []byte
				if b, err = os.ReadFile(p); err == nil {
					for _, text := range texts {
						if bytes.Contains(b, []byte(text)) {
							note(place, strings.TrimPrefix(p, root), text)
						}
					}
				}
			}
			if errors.Is(err, fs.ErrNotExist) { // the hub runs meanwhile
				return nil
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	search("computer", mac.home)
	search("hub", w.r.Dir)
	for _, run := range runs {
		search("setup-memory", run.memory)
		_ = os.Remove(run.memory)
	}

	for place, text := range known {
		if !places[place] {
			t.Errorf("the search did not find %q in the %s, where it is", text, place)
		}
	}
	for text, at := range want {
		slices.Sort(found[text])
		if !slices.Equal(found[text], at) {
			t.Errorf("%q is in %q, want %q", text, found[text], at)
		}
	}
}
