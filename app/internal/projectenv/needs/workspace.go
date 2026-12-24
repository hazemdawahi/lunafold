package needs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The patterns of a workspace say which folders below it belong to it. One that begins with "!" leaves folders out.

// workspaces are those of a package.json, for npm, yarn and bun.
func workspaces(pkg object) (all []string) {
	if json.Unmarshal(pkg["workspaces"], &all) != nil {
		_ = json.Unmarshal(pkg.at("workspaces")["packages"], &all)
	}
	return all
}

// pnpmPackages are those of a pnpm-workspace.yaml; one that cannot be read may take in everything.
func pnpmPackages(b []byte) (all []string) {
	n, ok := readYAML(b)
	list := n.at("packages")
	if !ok || list.odd {
		return []string{"**"}
	}
	for _, item := range list.items {
		all = append(all, item.text)
	}
	return all
}

// PnpmBuilds are the packages whose install scripts pnpm runs from version 11 on, by the allowBuilds of a
// pnpm-workspace.yaml: names, some with "@" and a version. all says that it runs every one.
func PnpmBuilds(text string) (names []string, all bool) {
	n, _ := readYAML([]byte(text))
	allowed := n.at("allowBuilds")
	for _, key := range allowed.keys {
		if allowed.at(key).text != "true" {
			continue
		}
		name, versions := key, ""
		if i := strings.LastIndexByte(key, '@'); i > 0 && i+1 < len(key) && key[i+1] >= '0' && key[i+1] <= '9' {
			name, versions = key[:i], key[i+1:]
		} else if i := strings.IndexByte(key[min(1, len(key)):], '@'); i >= 0 { // one that is no version, such as a file
			name = key[:i+1]
		}
		for v := range strings.SplitSeq(versions, "||") {
			if v = strings.TrimSpace(v); v != "" {
				v = "@" + v
			}
			names = append(names, name+v)
		}
	}
	return names, n.at("dangerouslyAllowAllBuilds").text == "true"
}

func uvMembers(t Table) []string {
	all := t.List("tool", "uv", "workspace", "members")
	for _, p := range t.List("tool", "uv", "workspace", "exclude") {
		all = append(all, "!"+p)
	}
	return all
}

// Takes says whether the unit is a workspace that takes in the folder, which is named from the unit's own.
func (u Unit) Takes(folder string) bool { return takesIn(u.Members, folder) }

func takesIn(patterns []string, folder string) (in bool) {
	for _, p := range patterns {
		p, not := strings.CutPrefix(p, "!")
		if re := glob(p); re == nil && !not || re != nil && re.MatchString(folder) {
			in = !not // the last one that fits decides
		}
	}
	return in
}

var globWords = strings.NewReplacer(`/\*\*`, `(?:/.*)?`, `\*\*/`, `(?:.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`, `\?`, `[^/]`, `\{`, `(?:`, `\}`, `)`)

// glob is a pattern as a regular expression, nil when it has more than *, **, ? and {a,b}.
func glob(p string) *regexp.Regexp {
	if strings.ContainsAny(p, `[]()\`) {
		return nil
	}
	text := globWords.Replace(regexp.QuoteMeta(strings.Trim(strings.TrimPrefix(p, "./"), "/")))
	if strings.Contains(p, "{") {
		text = strings.ReplaceAll(text, ",", "|")
	}
	re, _ := regexp.Compile("^" + text + "$")
	return re
}

// Above finds the workspace above the folder dir that takes it in, "" when there is none. yarn 1, bun and uv look for one
// up to the root of the disk, and work there instead of in dir.
func Above(dir string, m Manager) string {
	name := "package.json"
	if m == Uv {
		name = "pyproject.toml"
	}
	for at := filepath.Dir(dir); ; at = filepath.Dir(at) {
		if b := fileIn(at, name); b != nil {
			var patterns []string
			decides := true // uv asks only the nearest one
			if m == Uv {
				t, _ := ReadTOML(b)
				patterns = uvMembers(t)
			} else {
				pkg, _ := readObject(b)
				patterns, decides = workspaces(pkg), pkg["workspaces"] != nil
			}
			if below, err := filepath.Rel(at, dir); decides {
				if err == nil && takesIn(patterns, filepath.ToSlash(below)) {
					return at
				}
				return ""
			}
		}
		if at == filepath.Dir(at) {
			return ""
		}
	}
}

func fileIn(dir, name string) []byte {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer r.Close()
	b, _ := ReadFile(r, name)
	return b
}
