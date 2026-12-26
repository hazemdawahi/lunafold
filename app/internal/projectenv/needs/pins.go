package needs

import (
	"encoding/json"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Pins is how a lock file names the packages of its unit.
type Pins struct {
	// Loose: something of the install has no sum there, such as a git address or a package that must be built first. Nobody
	// can say that today's is the one that another computer got.
	Loose bool
	// Own: a package is a folder, an archive or a patch of the project, so the install needs the project's own files.
	Own bool
	// Hosts are where the packages come from, without the registries that everybody uses.
	Hosts []string
}

var (
	sumRe = regexp.MustCompile(`^sha(?:1|256|384|512)-[A-Za-z0-9+/]+=*(?:\s|$)`)
	// An address of yarn 1 that ends with the sum of its archive.
	yarnSumRe = regexp.MustCompile(`^https?://\S+\.tgz#[0-9a-f]{40}$`)
	usual     = []string{"registry.npmjs.org", "registry.yarnpkg.com", "pypi.org", "files.pythonhosted.org"}
)

// PinsOf reads a lock file of npm, pnpm, yarn 1 or uv. One that it cannot read is loose.
func PinsOf(u Unit, lock []byte) Pins {
	p, hosts := Pins{Loose: true}, map[string]bool{}
	from := func(address string) {
		if at, err := url.Parse(address); err == nil && at.Host != "" && !slices.Contains(usual, at.Host) {
			hosts[at.Host] = true
		}
	}
	switch u.Manager {
	case Npm:
		p = npmPins(u, lock, from)
	case Pnpm:
		p = pnpmPins(lock, from)
	case Yarn:
		p = yarnPins(string(lock), from)
	case Uv:
		p = uvPins(lock, from)
	}
	p.Hosts = slices.Sorted(maps.Keys(hosts))
	return p
}

func npmPins(u Unit, lock []byte, from func(string)) (p Pins) {
	file, _ := readObject(lock)
	var all map[string]struct {
		Resolved, Integrity string
		Link, InBundle      bool
	}
	if json.Unmarshal(file["packages"], &all) != nil || all == nil {
		return Pins{Loose: true}
	}
	member := func(folder string) bool { return slices.Contains(u.Reads, path.Join(u.Folder, folder, "package.json")) }
	for at, one := range all {
		switch {
		case at == "":
		case !strings.Contains("/"+at+"/", "/node_modules/"):
			p.Own = p.Own || !member(at)
		case one.Link:
			p.Own = p.Own || !member(one.Resolved)
		case one.InBundle: // it lies in the archive of another one
		default:
			from(one.Resolved)
			p.Own = p.Own || strings.HasPrefix(one.Resolved, "file:")
			p.Loose = p.Loose || !sumRe.MatchString(one.Integrity)
		}
	}
	return p
}

func pnpmPins(lock []byte, from func(string)) (p Pins) {
	file, ok := readYAML(lock)
	all := file.at("packages")
	if !ok || file.odd || all.odd {
		return Pins{Loose: true}
	}
	p.Own = slices.Contains(file.keys, "patchedDependencies")
	for _, name := range all.keys {
		one := all.at(name).at("resolution")
		archive := one.at("tarball").text
		from(archive)
		switch {
		case one.odd:
			p.Loose = true
		case one.at("type").text == "directory" || strings.HasPrefix(archive, "file:"):
			p.Own = true
		case !sumRe.MatchString(one.at("integrity").text):
			p.Loose = true
		}
	}
	return p
}

func yarnPins(lock string, from func(string)) (p Pins) {
	var name, at, sum string
	end := func() {
		switch {
		case name == "":
		case at == "" || !strings.Contains(at, "://"):
			p.Own = true
		case !sumRe.MatchString(sum) && !yarnSumRe.MatchString(at):
			p.Loose = true
		}
		from(at)
		name, at, sum = "", "", ""
	}
	for line := range strings.Lines(lock) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" || line[0] == '#' {
			continue
		} else if line[0] != ' ' {
			end()
			name = line
		} else if v, ok := strings.CutPrefix(line, "  resolved "); ok {
			at = strings.Trim(v, `"`)
		} else if v, ok := strings.CutPrefix(line, "  integrity "); ok {
			sum = strings.Trim(v, `"`)
		}
	}
	end()
	return p
}

func uvPins(lock []byte, from func(string)) (p Pins) {
	t, ok := ReadTOML(lock)
	if !ok {
		return Pins{Loose: true}
	}
	// A wheel is an archive that is ready. What must be built takes the tools for it from the registry as it is today.
	wheels, away := map[string]bool{}, map[string]bool{}
	for key, v := range t {
		parts := strings.Split(key, "\x00")
		if len(parts) < 2 || parts[0] != "package" {
			continue
		}
		pkg := parts[1]
		switch {
		case len(parts) == 4 && parts[2] == "source":
			switch parts[3] {
			case "virtual", "editable", "directory", "path":
				p.Own = p.Own || parts[3] != "virtual"
			default:
				away[pkg] = true
				from(v)
			}
		case len(parts) == 5 && parts[2] == "wheels" && parts[4] == "hash":
			wheels[pkg] = wheels[pkg] || strings.HasPrefix(v, "sha256:")
		case len(parts) == 5 && parts[2] == "wheels" && parts[4] == "url":
			from(v)
			if !t.Has("package", pkg, "wheels", parts[3], "hash") {
				p.Loose = true
			}
		}
	}
	for pkg := range away {
		p.Loose = p.Loose || !wheels[pkg]
	}
	return p
}
