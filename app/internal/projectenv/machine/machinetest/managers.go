package machinetest

import (
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Each install makes two packages: @s/esb has an install script, odd has none. What $W/hook holds runs in the middle of it.
const fill = `
package() { # folder, name, more
  mkdir -p "$1"
  echo '{"name":"'$2'"'$3'}' > "$1/package.json"
}
hook() { if [ -f "$W/hook" ]; then . "$W/hook"; fi; }
flat() { # the file that is written last
  mkdir -p node_modules
  package node_modules/odd odd
  hook
  for n in @s/esb $(cat "$W/more" 2>/dev/null); do package node_modules/$n $n ',"scripts":{"postinstall":"node x"}'; done
  if [ -f "$W/with-workspace" ]; then package packages/a/node_modules/deep deep; ln -s ../packages/a node_modules/a; fi
  if [ -n "$1" ]; then echo end > "node_modules/$1"; fi
}
empty() { rm -rf node_modules/* node_modules/.[!.]*; }
# Every install script runs in the script shell that npm or pnpm was given, those of the project itself too. Those of the
# packages opt and bad fail, and only bad is needed.
scripts() {
  case "$*" in *--ignore-scripts*|*skip-build*) return ;; esac
  shell=/bin/sh; failed=
  for a; do case $a in --script-shell=*|--config.script-shell=*) shell=${a#*=} ;; esac; done
  for p in . packages/* node_modules/* node_modules/@*/* packages/*/node_modules/* node_modules/.pnpm/*/node_modules/* node_modules/.pnpm/*/node_modules/@*/*; do
    if [ -L "$p" ] || ! grep -qs 'install"' "$p/package.json"; then continue; fi
    if [ "$p" = . ] && [ -f "$W/own-fails" ]; then echo 'npm error the own script is broken'; exit 1; fi
    name=$(sed 's/.*"name":"\([^"]*\)".*/\1/' "$p/package.json")
    (cd "$p" && INIT_CWD=$W/project npm_package_name=$name npm_package_version=1.0.0 "$shell" -c \
      'case $npm_package_name in opt|bad) exit 1 ;; esac; echo "$INIT_CWD" > built') || failed="$failed $p"
  done
}
`

const npmScript = fill + `
for a; do if [ "$last" = --prefix ]; then cd "$a" || exit 1; fi; last=$a; done
case $1 in
ci|install) empty; flat ''; scripts "$@"
  case $failed in *bad*) echo 'npm error gyp ERR! not ok'; exit 1 ;; ?*) rm -rf $failed ;; esac
  echo end > node_modules/.package-lock.json ;;
rebuild) scripts "$@"; if [ -n "$failed" ]; then echo 'npm error gyp ERR! not ok'; exit 1; fi ;;
query) echo '[{"name":"opt"}]' ;;
esac`

const pnpmScript = fill + `
case $1 in
install)
  mkdir -p node_modules/.pnpm
  package node_modules/.pnpm/odd@1/node_modules/odd odd
  hook
  package node_modules/.pnpm/esb@1/node_modules/@s/esb @s/esb ',"scripts":{"postinstall":"node x"}'
  mkdir -p node_modules/@s
  ln -sfn ../.pnpm/esb@1/node_modules/@s/esb node_modules/@s/esb
  ln -sfn .pnpm/odd@1/node_modules/odd node_modules/odd
  if [ -f "$W/with-workspace" ]; then mkdir -p packages/a/node_modules; ln -sfn ../../../node_modules/.pnpm/odd@1/node_modules/odd packages/a/node_modules/odd; fi
  scripts "$@"
  echo end > node_modules/.modules.yaml ;;
esac`

const yarnScript = fill + `
case $1 in
config) if [ -f "$W/yarn-$3" ]; then cat "$W/yarn-$3"; elif [ "$3" = nodeLinker ]; then echo node-modules; else echo true; fi ;;
install) empty; case "$*" in *immutable*) mkdir -p .yarn; echo x > .yarn/install-state.gz; flat .yarn-state.yml ;; *) flat .yarn-integrity ;; esac; scripts "$@" ;;
esac`

const bunScript = fill + `
case $1 in
pm) printf 'Default trusted dependencies (1):\n - @s/esb\n' ;;
install) flat ''; scripts "$@" ;;
esac`

const uvScript = fill + `
if [ "$1" = --no-config ]; then shift; fi
key() { echo "cpython-$1-test"; }
case "$1 $2" in
"python list")
  s='['
  for v in 3.15.1rc1 3.15.0 3.14.2 3.13.5 3.13.4 3.12.9 3.10.8 3.9.7; do
    printf '%s{"key":"%s","version":"%s","path":null,"variant":"default","implementation":"cpython"}' "$s" "$(key $v)" "$v"; s=,
  done
  echo ',{"key":"pypy","version":"3.13.9","path":null,"variant":"default","implementation":"pypy"}]' ;;
"python install")
  for v; do :; done
  mkdir -p "$UV_PYTHON_INSTALL_DIR/.temp/bin"
  printf '#!/bin/sh\n' > "$UV_PYTHON_INSTALL_DIR/.temp/bin/python3"
  chmod +x "$UV_PYTHON_INSTALL_DIR/.temp/bin/python3"
  rm -rf "$UV_PYTHON_INSTALL_DIR/$(key $v)"
  mv "$UV_PYTHON_INSTALL_DIR/.temp" "$UV_PYTHON_INSTALL_DIR/$(key $v)" ;;
"tool install")
  case "$*" in *"==3.0.0 --with"*) echo 'error: no solution found' >&2; exit 1 ;; esac
  mkdir -p "$UV_TOOL_BIN_DIR"
  name=${5%%==*}
  cp "$W/bin/$name-tool" "$UV_TOOL_BIN_DIR/$name" ;;
"venv "*)
  for v; do case $v in */bin/python3) exe=$v ;; esac; done
  mkdir -p .venv/bin .venv/lib; ln -sfn "$exe" .venv/bin/python; echo '*' > .venv/.gitignore
  v=${exe#*/cpython-}; echo "version_info = ${v%%-*}" > .venv/pyvenv.cfg ;;
"pip install"|"sync "*) hook; mkdir -p .venv/lib/idna ;;
esac`

const toolScript = fill + `
case $1 in install|sync) hook; mkdir -p .venv/lib/idna ;; verify) if [ -f "$W/stale" ]; then echo 'Pipfile.lock is out-of-date. Run $ pipenv lock to update.'; exit 1; fi ;; esac`

const goScript = fill + `
case "$1 $2" in
"env GOVERSION") if [ -f "$W/toolchain" ] && [ "$GOTOOLCHAIN" != local ]; then cat "$W/toolchain"; else echo go1.27.5; fi ;;
"mod download")
  hook
  for a; do case $a in -modfile=*) echo 'sum' >> "$(dirname "${a#-modfile=}")/go.sum" ;; esac; done
  if [ -n "$GOWORK" ] && [ "$GOWORK" != off ]; then cat "$GOWORK" > "$W/go.work.seen"; echo sum >> "$GOWORK.sum"; fi
  mkdir -p "$GOMODCACHE/cache" ;;
esac`

// Managers puts stand-ins on the machine and into the web: the machine's own Node 24.11.0 with its npm, and uv, but no Go. The web has
// Node 22.5.0, 22.22.1, 25.2.0 and 26.1.0, Go 1.27.5, and pnpm, yarn and bun at the versions that a test names with Package.
func (w *World) Managers() {
	w.Program("node", `echo "24.11.0 Krypton"`)
	w.Program("npm", npmScript)
	w.Program("uv", uvScript)
	w.Program("go", "exit 127") // none, whatever the computer of the test has
	w.File(filepath.Join(w.Bin, "poetry-tool"), 0o755, w.Script("poetry", toolScript))
	w.File(filepath.Join(w.Bin, "pipenv-tool"), 0o755, w.Script("pipenv", toolScript))

	system := map[string]string{"darwin/arm64": "osx-arm64-tar", "darwin/amd64": "osx-x64-tar", "linux/amd64": "linux-x64", "linux/arm64": "linux-arm64"}[runtime.GOOS+"/"+runtime.GOARCH]
	arch := strings.Replace(runtime.GOARCH, "amd64", "x64", 1)
	var list []map[string]any
	for _, r := range [][2]string{{"27.0.0-alpha.1", ""}, {"26.1.0", "Lithium"}, {"26.0.0", ""}, {"25.2.0", ""}, {"24.11.0", "Krypton"}, {"22.22.1", "Jod"}, {"22.5.0", ""}} {
		v, lts := r[0], any(false)
		if r[1] != "" {
			lts = r[1]
		}
		list = append(list, map[string]any{"version": "v" + v, "lts": lts, "files": []string{system}})
		top := fmt.Sprintf("node-v%s-%s-%s", v, runtime.GOOS, arch)
		archive, sum := Tar(Entry{Name: top + "/bin/node", Content: w.Script("node-"+v, `echo "`+v+` `+r[1]+`"`)},
			Entry{Name: top + "/lib/npm.js", Content: w.Script("npm-of-"+v, npmScript)}, Entry{Name: top + "/bin/npm", Link: "../lib/npm.js"})
		at := "https://nodejs.org/dist/v" + v + "/"
		w.Web.Page(at+top+".tar.gz", archive)
		w.Web.Page(at+"SHASUMS256.txt", []byte("00  other\n"+sum+"  "+top+".tar.gz\n"))
	}
	b, _ := json.Marshal(list)
	w.Web.Page("https://nodejs.org/dist/index.json", b)

	file := fmt.Sprintf("go1.27.5.%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archive, sum := Tar(Entry{Name: "go/bin/go", Content: w.Script("go", goScript)})
	w.Web.Page("https://go.dev/dl/"+file, archive)
	b, _ = json.Marshal([]map[string]any{{"version": "go1.28rc1", "stable": false}, {"version": "go1.27.5", "stable": true,
		"files": []map[string]string{{"filename": file, "os": runtime.GOOS, "arch": runtime.GOARCH, "kind": "archive", "sha256": sum}}}})
	w.Web.Page("https://go.dev/dl/?mode=json", b)
}

// UvHere puts the stand-in of uv where a computer has its own one, so that it is not fetched.
func (w *World) UvHere() {
	w.File(filepath.Join(w.Data, "tools", "uv", contract.ProjectUv, ".bin", "uv"), 0o755, w.Script("uv", uvScript))
}

// Package puts a manager into the registry of the web and returns the archive of it.
func (w *World) Package(name, version string) []byte {
	script := map[string]string{"pnpm": pnpmScript, "yarn": yarnScript, "@yarnpkg/cli-dist": yarnScript}[name]
	program := name
	if name == "@yarnpkg/cli-dist" {
		program = "yarn"
	}
	about := map[string]any{"version": version, "bin": map[string]string{program: "bin/" + program + ".js"}}
	entries := []Entry{{Name: "package/bin/" + program + ".js", Content: w.Script(program, script)}}
	own, file := "", ""
	switch {
	case name == "bun":
		script = bunScript
		own, file = "@oven/bun-"+runtime.GOOS+"-"+strings.NewReplacer("arm64", "aarch64", "amd64", "x64").Replace(runtime.GOARCH), "bin/bun"
	case name == "pnpm" && strings.HasPrefix(version, "12."):
		own, file = "@pnpm/exe."+runtime.GOOS+"-"+strings.Replace(runtime.GOARCH, "amd64", "x64", 1), "pnpm"
	}
	if own != "" {
		about["optionalDependencies"] = map[string]string{own: version, own + "-baseline": version}
		entries = []Entry{{Name: "package/install.js", Content: "no"}}
		archive, _ := Tar(Entry{Name: "package/" + file, Content: w.Script(program, script)})
		for _, n := range []string{own, own + "-baseline"} {
			w.publish(n, version, map[string]any{"version": version}, archive)
		}
	}
	archive, _ := Tar(entries...)
	w.publish(name, version, about, archive)
	return archive
}

func (w *World) publish(name, version string, about map[string]any, archive []byte) {
	at := "https://registry.npmjs.org/" + name
	sum := sha512.Sum512(archive)
	about["dist"] = map[string]string{"tarball": at + "/-/" + version + ".tgz", "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}
	b, _ := json.Marshal(about)
	w.Web.Page(at+"/"+version, b)
	if w.published == nil {
		w.published = map[string]map[string]any{}
	}
	if w.published[name] == nil {
		w.published[name] = map[string]any{}
	}
	w.published[name][version] = struct{}{}
	b, _ = json.Marshal(map[string]any{"versions": w.published[name]})
	w.Web.Page(at, b)
	w.Web.Page(at+"/-/"+version+".tgz", archive)
}

// YarnFile is the one file of the yarn that Package makes.
func (w *World) YarnFile() string { return w.Script("yarn", yarnScript) }
