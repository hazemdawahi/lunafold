package tools

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

const nodeDist = "https://nodejs.org/dist/"

// nodeWish is what a project asks of Node.
type nodeWish struct {
	asked string
	lts   string // "*" for any release with long term support, or the name of one
}

var nodeV = regexp.MustCompile(`^v\d`)

func wishNode(asked string) (w nodeWish, note string) {
	asked = strings.TrimSpace(asked)
	if nodeV.MatchString(asked) {
		asked = asked[1:]
	}
	switch name := strings.ToLower(asked); {
	case name == "node" || name == "latest" || name == "stable" || name == "current":
		return nodeWish{}, ""
	case name == "lts" || strings.HasPrefix(name, "lts/-"):
		return nodeWish{lts: "*"}, ""
	case strings.HasPrefix(name, "lts/"):
		return nodeWish{lts: name[len("lts/"):]}, ""
	}
	if _, read := needs.Fits(needs.Node, asked, "1.0.0"); !read {
		return nodeWish{}, "The project's Node version could not be read, so Lunafold took one that it has."
	}
	return nodeWish{asked: asked}, ""
}

func (w nodeWish) fits(version, lts string) bool {
	if w.lts != "" {
		return lts != "" && (w.lts == "*" || strings.EqualFold(w.lts, lts))
	}
	fits, _ := needs.Fits(needs.Node, w.asked, version)
	return fits
}

// node gives the image's own Node when it fits, else one of <Data>/tools/node, else the newest release that fits.
func node(ctx context.Context, m machine.Machine, asked string) (Tool, error) {
	want, note := wishNode(asked)
	t := Tool{Name: "node", State: machine.There, Note: note, Env: nodeEnv(m)}
	if version, lts := askNode(ctx, m, "node"); version != "" && want.fits(version, lts) {
		t.Version = version
		return t, nil
	}
	have := func() bool {
		for _, v := range versions(m, "node", "bin/node") {
			lts := ""
			if want.lts != "" {
				_, lts = askNode(ctx, m, toolPath(m, "node", v, "bin", "node"))
			}
			if want.fits(v, lts) {
				t.Version, t.Bin = v, toolPath(m, "node", v, "bin")
				return true
			}
		}
		return false
	}
	if have() {
		return t, nil
	}
	unlock, err := m.Lock(ctx, "tool-node")
	if err != nil {
		return Tool{}, err
	}
	defer unlock()
	if have() {
		return t, nil
	}
	if t.Version, err = newestNode(ctx, m, want); err != nil {
		return Tool{}, err
	}
	file := fmt.Sprintf("node-v%s-%s-%s.tar.gz", t.Version, runtime.GOOS, nodeArch())
	list, err := getText(ctx, m, nodeDist+"v"+t.Version+"/SHASUMS256.txt")
	if err != nil {
		return Tool{}, err
	}
	s, ok := shasum(list, file)
	if !ok {
		return Tool{}, errors.New("nodejs.org gives no checksum for " + file)
	}
	f, err := fetch(ctx, m, "node", nodeDist+"v"+t.Version+"/"+file, s)
	if err != nil {
		return Tool{}, err
	}
	defer f.Close()
	if err := look(f, nil); err != nil {
		return Tool{}, err
	}
	t.State, t.Bin = machine.Made, toolPath(m, "node", t.Version, "bin")
	return t, place(ctx, m, f, "node", t.Version)
}

func nodeEnv(m machine.Machine) []string { return []string{"npm_config_cache=" + cache(m, "npm")} }

// askNode asks a Node for its version and the name of its long term support; "" when there is none.
func askNode(ctx context.Context, m machine.Machine, node string) (version, lts string) {
	out, err := m.Ask(ctx, machine.Command{Name: "tools", Dir: toolPath(m),
		Args: []string{node, "-p", `process.versions.node + " " + (process.release.lts || "")`}})
	if err != nil {
		return "", ""
	}
	version, lts, _ = strings.Cut(out, " ")
	return version, lts
}

func nodeArch() string {
	if runtime.GOARCH == "amd64" {
		return "x64"
	}
	return runtime.GOARCH
}

func newestNode(ctx context.Context, m machine.Machine, want nodeWish) (string, error) {
	var list []struct {
		Version string
		LTS     json.RawMessage
		Files   []string
	}
	if err := getJSON(ctx, m, nodeDist+"index.json", &list); err != nil {
		return "", err
	}
	system := runtime.GOOS + "-" + nodeArch()
	if runtime.GOOS == "darwin" {
		system = "osx-" + nodeArch() + "-tar"
	}
	best, bestLTS := "", false
	for _, r := range list {
		v, lts := strings.TrimPrefix(r.Version, "v"), ""
		_ = json.Unmarshal(r.LTS, &lts) // false when it has none
		if !exact.MatchString(v) || strings.Contains(v, "-") || !slices.Contains(r.Files, system) || !want.fits(v, lts) {
			continue
		}
		if best == "" || (lts != "") && !bestLTS || (lts != "") == bestLTS && compare(v, best) > 0 {
			best, bestLTS = v, lts != ""
		}
	}
	if best == "" {
		return "", fmt.Errorf("nodejs.org has no Node %s for this system", machine.Line(cmp.Or(want.asked, want.lts)))
	}
	return best, nil
}

func shasum(list []byte, file string) (sum, bool) {
	for lines := bufio.NewScanner(bytes.NewReader(list)); lines.Scan(); {
		if f := strings.Fields(lines.Text()); len(f) == 2 && f[1] == file && len(f[0]) == 64 {
			return sum{crypto.SHA256, f[0]}, true
		}
	}
	return sum{}, false
}
