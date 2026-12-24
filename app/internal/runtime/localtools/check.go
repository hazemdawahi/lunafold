package localtools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// holdCommands and the commands of every agent are those that no tool brings here by itself: npm's folder can come first
// on the PATH.
var holdCommands = strings.Fields("sudo su git ssh sh bash zsh node npm npx python python3 pip pip3 docker make curl lunafold")

func isHeld(command string) bool {
	command = strings.ToLower(command)
	return slices.Contains(holdCommands, command) || slices.ContainsFunc(contract.AgentProfiles(), func(a contract.AgentProfile) bool {
		return slices.Contains(a.Find.Commands, command)
	})
}

const (
	noAnswer  = "npm's registry did not answer"
	differs   = "its files and npm's record of it differ"
	oddBins   = "it does not say clearly which commands it adds"
	elsewhere = "it needs a package that does not come from npm's registry"
)

// Check makes the checks of agents.md §5.1 on an Install step, but for the age, which npm checks at the install. Where npm can
// install nothing at all, it asks nobody: Run says why.
func (n *Npm) Check(ctx context.Context, s Step) Step {
	if s.Kind != Install {
		return s
	}
	end := func(kind Kind, why string, wait time.Duration) Step {
		if ctx.Err() != nil {
			return s // stopped: the next pass goes on
		}
		s.Kind, s.Why = kind, why
		if wait > 0 {
			s.At = now().Add(wait)
		}
		return s
	}
	if why := refuse(s.Tool); why != "" {
		return end(Cannot, why, 0)
	}
	scope := ""
	if strings.HasPrefix(s.Name, "@") {
		scope, _, _ = strings.Cut(s.Name, "/")
	}
	_, own := n.Scopes[scope]
	if _, all := n.Scopes[""]; own || all {
		what := "its tools"
		if own && scope != "" {
			what = scope
		}
		return end(Cannot, "this computer takes "+what+" from another registry", 0)
	}
	if kind, _, _ := n.blocked(); kind != "" {
		return s
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	record, err := n.record(limited, s.Tool)
	switch {
	case errors.Is(err, errGone):
		return end(Cannot, "npm's public registry does not have this version", aDay())
	case err != nil:
		return end(Wait, noAnswer, 0)
	case !allows(record.OS, system(runtime.GOOS)) || !allows(record.CPU, system(runtime.GOARCH)):
		return end(Cannot, "it is not made for this computer", aDay())
	}
	files, err := n.files(limited, record)
	switch {
	case errors.Is(err, errDiffers):
		return end(Cannot, differs, aDay())
	case err != nil:
		return end(Wait, noAnswer, 0)
	}
	bins, ok := files.own.bins(files.names)
	if !ok {
		return end(Cannot, oddBins, aDay())
	}
	if !files.own.same(record, files) {
		return end(Cannot, differs, aDay())
	}
	for _, name := range slices.Sorted(maps.Keys(bins)) {
		if isHeld(name) {
			return end(Held, "it adds a command named "+clean(name), aDay())
		}
		if n.has(name) {
			return end(Held, "it adds a command named "+clean(name)+", which this computer has already", aDay())
		}
	}
	return s
}

// has reports whether this computer has a command of that name: on the PATH, or in the folder that npm would link it into.
func (n *Npm) has(name string) bool {
	if _, err := os.Lstat(filepath.Join(binFolder(n.Folder), name)); err == nil {
		return true
	}
	return slices.ContainsFunc(n.path, func(dir string) bool {
		st, err := os.Stat(filepath.Join(dir, name))
		return filepath.IsAbs(dir) && err == nil && !st.IsDir() && st.Mode()&0o111 != 0
	})
}

var (
	errGone    = errors.New("the registry does not have it")
	errDiffers = errors.New("the package is not what the registry says")
)

// manifest is what counts here of a package.json, and of the registry's record of one version.
type manifest struct {
	Name, Version               string
	OS, CPU                     words
	Tarball, Integrity          string // of a record
	rawBin, rawDirs, rawScripts json.RawMessage
}

// UnmarshalJSON reads the keys as npm does: by their exact letters, and of two the last one. The fields of a struct would
// take "Bin" for "bin".
func (m *manifest) UnmarshalJSON(data []byte) error {
	var all, dist map[string]json.RawMessage
	err := json.Unmarshal(data, &all)
	_ = json.Unmarshal(all["dist"], &dist) // a package.json may have anything there
	for _, f := range []struct {
		raw json.RawMessage
		to  any
	}{{all["name"], &m.Name}, {all["version"], &m.Version}, {all["os"], &m.OS}, {all["cpu"], &m.CPU},
		{dist["tarball"], &m.Tarball}, {dist["integrity"], &m.Integrity}} {
		if err == nil && f.raw != nil {
			err = json.Unmarshal(f.raw, f.to)
		}
	}
	m.rawBin, m.rawDirs, m.rawScripts = all["bin"], all["directories"], all["scripts"]
	return err
}

// words is a list, or one word.
type words []string

func (w *words) UnmarshalJSON(data []byte) error {
	var one string
	if json.Unmarshal(data, &one) == nil && one != "" {
		*w = words{one}
		return nil
	}
	var many []string
	_ = json.Unmarshal(data, &many) // anything else says nothing, as for npm
	*w = many
	return nil
}

// bins are the commands of a package and their files, as npm links them: `bin`, else the files of directories.bin, which are
// looked for in names. ok is false for a `bin` that npm does not describe.
func (m manifest) bins(names []string) (out map[string]string, ok bool) {
	var bin any
	var dirs map[string]any
	_ = json.Unmarshal(m.rawBin, &bin)
	_ = json.Unmarshal(m.rawDirs, &dirs)
	raw := map[string]string{}
	add := func(name string, file any) {
		text, isText := file.(string)
		raw[name], ok = text, ok && isText
	}
	ok = true
	switch bin := bin.(type) {
	case nil:
	case string:
		raw[m.Name] = bin
	case []any:
		for _, file := range bin {
			text, _ := file.(string)
			add(path.Base(text), file)
		}
	case map[string]any:
		for name, file := range bin {
			add(name, file)
		}
	default:
		ok = false
	}
	if dir, _ := dirs["bin"].(string); dir != "" && len(raw) == 0 {
		for _, name := range names {
			if strings.HasPrefix(name, inPackage(dir)+"/") && !strings.HasPrefix(path.Base(name), ".") {
				raw[name] = name
			}
		}
	}
	out = map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		file := inPackage(raw[name])
		if name = path.Base(path.Join("/", strings.NewReplacer(`\`, "/", ":", "/").Replace(name))); name != "/" && file != "" {
			out[name] = file
		}
	}
	return out, ok
}

// inPackage is a file's path in its package.
func inPackage(file string) string {
	return strings.TrimPrefix(path.Join("/", strings.ReplaceAll(file, `\`, "/")), "/")
}

// scripts are the scripts that npm would run at an install. A binding.gyp without one means node-gyp to npm.
func (m manifest) scripts(gyp bool) map[string]string {
	var all map[string]any
	_ = json.Unmarshal(m.rawScripts, &all)
	out := map[string]string{}
	for _, name := range []string{"preinstall", "install", "postinstall"} {
		if s, _ := all[name].(string); strings.TrimSpace(s) != "" {
			out[name] = strings.TrimSpace(s)
		}
	}
	if gyp && out["install"] == "" && out["preinstall"] == "" {
		out["install"] = "node-gyp rebuild"
	}
	return out
}

// same reports whether a package's own file says what the registry says.
func (m manifest) same(record manifest, f packageFiles) bool {
	sorted := func(w words) []string { return slices.Compact(slices.Sorted(slices.Values(w))) }
	mine, _ := m.bins(f.names)
	theirs, ok := record.bins(f.names)
	return m.Name == record.Name && strings.TrimLeft(strings.TrimSpace(m.Version), "v=") == record.Version &&
		ok && maps.Equal(mine, theirs) && maps.Equal(m.scripts(f.gyp), record.scripts(f.gyp)) &&
		slices.Equal(sorted(m.OS), sorted(record.OS)) && slices.Equal(sorted(m.CPU), sorted(record.CPU))
}

// allows reads a package's `os` or `cpu` as npm does.
func allows(list words, here string) bool {
	if len(list) == 0 || len(list) == 1 && list[0] == "any" {
		return true
	}
	not, match := 0, false
	for _, w := range list {
		if other, ok := strings.CutPrefix(w, "!"); ok {
			if not++; other == here {
				return false
			}
		} else if w == here {
			match = true
		}
	}
	return match || not == len(list)
}

// system is Node's name of a system or processor.
func system(name string) string {
	if node, ok := map[string]string{"windows": "win32", "amd64": "x64", "386": "ia32"}[name]; ok {
		return node
	}
	return name
}

// get asks the registry, and nobody else: n.HTTP follows no redirect.
func (n *Npm) get(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	res, err := n.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, errGone
	}
	return nil, errors.New("the registry answered " + res.Status)
}

// record is the registry's record of one version.
func (n *Npm) record(ctx context.Context, t Tool) (m manifest, err error) {
	res, err := n.get(ctx, n.Registry+strings.Replace(t.Name, "/", "%2f", 1)+"/"+url.PathEscape(t.Version))
	if err != nil {
		return m, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, contract.JsonBodyMaxBytes))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil { // a login page
		return m, err
	}
	if m.Name != t.Name || m.Version != t.Version {
		return m, errors.New("the registry answered with another package")
	}
	return m, nil
}

// packageFiles is what counts of a package's file.
type packageFiles struct {
	own   manifest // its package.json
	names []string
	gyp   bool
}

// files reads the package file that the record names, after its integrity matched. Nothing of it touches the disk.
func (n *Npm) files(ctx context.Context, record manifest) (f packageFiles, err error) {
	var sums []string
	for _, one := range strings.Fields(record.Integrity) {
		if sum, ok := strings.CutPrefix(one, "sha512-"); ok {
			sum, _, _ = strings.Cut(sum, "?")
			sums = append(sums, sum)
		}
	}
	if len(sums) == 0 || !strings.HasPrefix(record.Tarball, n.Registry) {
		return f, errDiffers
	}
	res, err := n.get(ctx, record.Tarball)
	if err != nil {
		return f, err
	}
	defer res.Body.Close()
	sum := sha512.New()
	body := io.TeeReader(res.Body, sum)
	bad := f.read(body)
	if _, err := io.Copy(io.Discard, body); err != nil {
		return f, err
	}
	if !slices.Contains(sums, base64.StdEncoding.EncodeToString(sum.Sum(nil))) || bad != nil {
		return f, errDiffers
	}
	return f, nil
}

// read reads a package file, whose files are all in one folder. Two files that can be its package.json are an error: which
// one counts then depends on the disk.
func (f *packageFiles) read(body io.Reader) error {
	gz, err := gzip.NewReader(body)
	if err != nil {
		return err
	}
	var own []byte
	for files := tar.NewReader(gz); ; {
		h, err := files.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		_, name, _ := strings.Cut(strings.TrimPrefix(path.Clean(h.Name), "/"), "/")
		if h.Typeflag != tar.TypeReg || name == "" {
			continue
		}
		f.names = append(f.names, name)
		f.gyp = f.gyp || name == "binding.gyp"
		if !strings.EqualFold(name, "package.json") {
			continue
		}
		if own != nil || h.Size > contract.JsonBodyMaxBytes {
			return errDiffers
		}
		if own, err = io.ReadAll(files); err != nil {
			return err
		}
	}
	return json.Unmarshal(bytes.TrimPrefix(own, []byte("\ufeff")), &f.own)
}

// client asks through the owner's proxy, trusts his company's certificates too, and follows no redirect.
func client(env []string, set map[string]any) (*http.Client, error) {
	either := func(names ...string) string {
		for _, name := range names {
			if v := value(env, name); v != "" {
				return v
			}
			if v, _ := set[name].(string); v != "" {
				return v
			}
		}
		return ""
	}
	plain := either("HTTP_PROXY", "http_proxy", "proxy")
	proxy := (&httpproxy.Config{HTTPProxy: plain, HTTPSProxy: either("HTTPS_PROXY", "https_proxy", "https-proxy", "proxy"),
		NoProxy: either("NO_PROXY", "no_proxy", "noproxy")}).ProxyFunc()
	t := &http.Transport{ForceAttemptHTTP2: true, Proxy: func(r *http.Request) (*url.URL, error) { return proxy(r.URL) }}
	for _, file := range []string{value(env, "NODE_EXTRA_CA_CERTS"), either("cafile")} {
		pem, err := os.ReadFile(file)
		if err != nil {
			continue // npm says it too, and goes on
		}
		if t.TLSClientConfig == nil {
			pool, err := x509.SystemCertPool()
			if err != nil {
				return nil, err
			}
			t.TLSClientConfig = &tls.Config{RootCAs: pool}
		}
		t.TLSClientConfig.RootCAs.AppendCertsFromPEM(pem)
	}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}
