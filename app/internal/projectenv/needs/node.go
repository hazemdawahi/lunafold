package needs

import (
	"bytes"
	"cmp"
	"encoding/json"
	"regexp"
	"strings"
)

var (
	nodeName  = regexp.MustCompile(`^(?:lts/\*|lts/[a-z]+|node|latest|stable)$`)
	exact     = regexp.MustCompile(`^` + number + `\.` + number + `\.` + number + `(?:-[0-9A-Za-z.-]+)?$`)
	nodeLocks = []struct {
		manager Manager
		names   []string // the one that the manager prefers first
	}{
		{Pnpm, []string{"pnpm-lock.yaml"}},
		{Yarn, []string{"yarn.lock"}},
		{Bun, []string{"bun.lock", "bun.lockb"}},
		{Npm, []string{"npm-shrinkwrap.json", "package-lock.json"}},
	}
)

// object is a JSON object whose values are read one by one, so that one of a wrong kind spoils no other.
type object map[string]json.RawMessage

func readObject(b []byte) (o object, ok bool) {
	return o, json.Unmarshal(bytes.TrimPrefix(b, []byte("\ufeff")), &o) == nil && o != nil
}

func (o object) at(key string) object {
	in, _ := readObject(o[key])
	return in
}

func (o object) text(key string) (s string) {
	if json.Unmarshal(o[key], &s) != nil {
		return ""
	}
	return s
}

// named returns the objects at a key of devEngines, which holds one or a list.
func (o object) named(key string) []object {
	var list []object
	if json.Unmarshal(o[key], &list) == nil {
		return list
	}
	return []object{o.at(key)}
}

func (l *look) packageJSON(f *folder) (object, string) {
	p := l.first(f, "package.json")
	if p == "" {
		return nil, ""
	}
	b := l.read(p)
	if b == nil {
		return nil, p
	}
	o, ok := readObject(b)
	if !ok {
		l.notRead(p)
	}
	return o, p
}

func (l *look) node(f *folder) {
	pkg, p := l.packageJSON(f)
	if p == "" {
		return
	}
	var found []string
	locks := map[Manager]string{}
	u := Unit{Reads: []string{p}}
	for _, k := range nodeLocks {
		if lock := l.first(f, k.names...); lock != "" {
			locks[k.manager] = lock
			found = append(found, lock)
			u.Manager = cmp.Or(u.Manager, k.manager)
		}
	}
	if l.below(f, Node, p, found, pkg["dependencies"] != nil || pkg["devDependencies"] != nil) {
		return
	}
	if pkg == nil {
		l.add(f, Node, nil) // what lies below may be parts of it
		return
	}
	named := l.nodeManager(&u, pkg, p)
	u.Manager = cmp.Or(u.Manager, l.called(f, pkg))
	if asks := pkg.at("engines").text(string(u.Manager)); u.ManagerVersion == "" && u.ManagerAsked == "" && readable(asks) {
		u.ManagerAsked = asks
	}
	if u.Manager == Yarn { // its own yarn wins over every other: whichever starts gives way to it
		if own := l.first(f, ".yarnrc.yml", ".yarnrc"); own != "" {
			if m := yarnPath.FindSubmatch(l.read(own)); m != nil {
				u.ManagerVersion, u.ManagerHash, u.ManagerAsked = string(m[1]), "", ""
			}
		}
	}
	u.Lock = locks[u.Manager]
	for _, lock := range found {
		if lock != u.Lock {
			why := "The folder has several lock files"
			if named {
				why = "package.json names " + string(u.Manager)
			}
			l.say(lock, why+", so Lunafold uses "+string(u.Manager)+" and not this lock file.")
		}
	}
	for _, name := range []string{base(u.Lock), ".npmrc", "pnpm-workspace.yaml", ".pnpmfile.cjs", ".yarnrc.yml", ".yarnrc", "bunfig.toml"} {
		if r := l.first(f, name); name != "" && r != "" {
			u.Reads = append(u.Reads, r)
			if name == "pnpm-workspace.yaml" && u.Manager == Pnpm {
				u.Members = pnpmPackages(l.read(r))
			}
		}
	}
	if u.Manager != Pnpm {
		u.Members = workspaces(pkg)
	}
	a := l.asked(Node, f.path, l.nodeAsks)
	u.Asked, u.AskedIn = a.version, a.in
	l.add(f, Node, &u)
}

var (
	calls    = regexp.MustCompile(`["\s;&|(](pnpm|yarn|bun) `)
	yarnPath = regexp.MustCompile(`(?m)^\s*"?(?:yarnPath:|yarn-path)"?\s+["']?[^\s"']*/yarn-(` + number + `\.` + number + `\.` + number +
		`(?:-[0-9A-Za-z.-]+)?)\.c?js`)
)

// called is the manager that a folder without a lock file speaks of: in its settings, its scripts, or the versions it asks for.
func (l *look) called(f *folder, pkg object) Manager {
	if l.has(f, "pnpm-workspace.yaml") {
		return Pnpm
	}
	if l.has(f, "bunfig.toml") {
		return Bun
	}
	if m := calls.FindSubmatch(pkg["scripts"]); m != nil {
		return Manager(m[1])
	}
	for _, m := range []Manager{Npm, Pnpm, Yarn, Bun} {
		if readable(pkg.at("engines").text(string(m))) {
			return m
		}
	}
	return Npm
}

// readable says that a manager's version is a range. Some name one that cannot be, such as "please-use-npm".
func readable(asked string) bool {
	_, ok := Fits(Node, asked, "")
	return asked != "" && ok
}

// base is the name of a file in its folder, "" for none.
func base(p string) string { return p[strings.LastIndexByte(p, '/')+1:] }

var packageManager = regexp.MustCompile(`^([a-z]+)(?:@([0-9][^+]*)(?:\+([a-z0-9]+\.[0-9A-Za-z+/=]+))?)?$`)

// nodeManager takes the manager that package.json names, if it does.
func (l *look) nodeManager(u *Unit, pkg object, p string) bool {
	take := func(name, version, hash string) bool {
		switch m := Manager(name); m {
		case "":
			return false
		case Npm, Pnpm, Yarn, Bun:
			u.Manager = m
			if exact.MatchString(version) {
				u.ManagerVersion, u.ManagerHash = version, hash
			} else if readable(version) {
				u.ManagerAsked = version
			}
			return true
		}
		l.say(p, "It names a package manager that Lunafold does not know.")
		return false
	}
	if s := pkg.text("packageManager"); s != "" {
		m := packageManager.FindStringSubmatch(s)
		if m == nil { // a range, an address, or a word such as latest
			name, version, _ := strings.Cut(s, "@")
			m = []string{"", name, version, ""}
		}
		if take(m[1], m[2], m[3]) {
			return true
		}
	}
	for _, o := range pkg.at("devEngines").named("packageManager") {
		if take(o.text("name"), o.text("version"), "") {
			return true
		}
	}
	for _, name := range []string{"pnpm", "yarn", "npm"} {
		if v := pkg.at("volta").text(name); v != "" && take(name, v, "") {
			u.Volta = true
			return true
		}
	}
	return false
}

func (l *look) nodeAsks(f *folder) (all []ask) {
	for _, name := range []string{".nvmrc", ".node-version"} {
		if p := l.first(f, name); p != "" {
			all = append(all, ask{firstLine(l.read(p)), p})
		}
	}
	all = append(all, l.toolFiles(f, "nodejs", "node")...)
	if pkg, p := l.packageJSON(f); pkg != nil {
		all = append(all, ask{pkg.at("volta").text("node"), p})
		for _, o := range pkg.at("devEngines").named("runtime") {
			if o.text("name") == "node" {
				all = append(all, ask{o.text("version"), p})
			}
		}
		all = append(all, ask{pkg.at("engines").text("node"), p})
	}
	for i, a := range all {
		if a.version = strings.ToLower(strings.TrimSpace(a.version)); a.version == "lts" {
			a.version = "lts/*"
		}
		if nodeName.MatchString(a.version) {
			all[i].version = a.version
		}
	}
	return all
}
