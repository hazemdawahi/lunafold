package needs

import (
	"cmp"
	"context"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// compose is what a project's Compose file says about its services, by name and in order.
type compose struct {
	in       string // the file, "" when the project has none
	names    []string
	services map[string]*composed
	uses     []string // every variable that the file names
}

// composed is one service.
type composed struct {
	in         string // the last file that says something of it
	kind       Kind   // "" when it is no database that this package knows
	asked      string
	extensions []string
	image      bool // it runs an image
	build      bool // the image is built from the project: this is the project's own program
	odd        bool // something of it was not read, so it gives no address
	env        map[string]string
	ports      []published
	password   string // what its command gives to redis-server
}

// published is a port of this machine and the one in the container behind it.
type published struct{ port, target int }

var (
	composeFiles       = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}
	composeDevelopment = regexp.MustCompile(`^(?:docker-)?compose[.-](?:dev|development|local)\.ya?ml$`)
	composeVariable    = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)
)

// compose reads the Compose file of the project's own folder, else of the first one that has one, with its override. The
// file for development beside it counts for the kinds of databases that this gives no port.
func (l *look) compose(ctx context.Context) compose {
	for _, f := range l.order {
		usual, development := l.first(f, composeFiles...), ""
		for _, name := range slices.Sorted(maps.Keys(f.names)) {
			if composeDevelopment.MatchString(name) && development == "" {
				development = l.first(f, name)
			}
		}
		if usual == "" && development == "" {
			continue
		}
		stem := strings.TrimSuffix(base(usual), path.Ext(usual)) + ".override"
		files := []string{usual, l.first(f, stem+".yaml", stem+".yml")}
		c := l.composeOf(ctx, f, files)
		if development == "" {
			return c
		}
		has := map[Kind]bool{"": true}
		for _, s := range c.services {
			if _, ok := s.address("", ""); ok {
				has[s.kind] = true
			}
		}
		d := l.composeOf(ctx, f, append(files, development))
		c.in, c.uses = cmp.Or(c.in, d.in), d.uses
		for _, name := range d.names {
			s := d.services[name]
			if _, ok := s.address("", ""); usual != "" && (!ok || has[s.kind]) {
				continue
			}
			if c.services[name] == nil {
				c.names = append(c.names, name)
			}
			c.services[name] = s
		}
		return c
	}
	return compose{}
}

// composeOf reads Compose files of a folder, each over the ones before it.
func (l *look) composeOf(ctx context.Context, f *folder, files []string) compose {
	c := compose{services: map[string]*composed{}}
	at := &place{folder: f.path}
	if i := slices.IndexFunc(l.places, func(p *place) bool { return p.folder == f.path }); i >= 0 {
		at = l.places[i]
	}
	for _, p := range files {
		if p == "" {
			continue
		}
		c.in = cmp.Or(c.in, p)
		b := l.read(p)
		if b == nil {
			continue
		}
		n, ok := readYAML(b)
		services := n.at("services")
		if !ok || services.odd {
			l.notRead(p)
			continue
		}
		if len(n.at("include").keys)+len(n.at("include").items) > 0 || n.at("include").text != "" {
			l.say(p, "It includes other Compose files, which Lunafold does not read.")
		}
		for _, m := range composeVariable.FindAllSubmatch(b, machine.ProjectNameLookupsMax) {
			c.uses = append(c.uses, string(m[1]))
		}
		for _, name := range services.keys {
			if len(c.names) == machine.ProjectComposeServicesMax || ctx.Err() != nil {
				l.say(p, "It has more services than Lunafold reads.")
				break
			}
			s := c.services[name]
			if s == nil {
				s = &composed{env: map[string]string{}}
				c.services[name] = s
				c.names = append(c.names, name)
			}
			s.in = p
			l.composed(at, s, services.at(name))
			for k := range s.env {
				c.uses = append(c.uses, k)
			}
		}
	}
	return c
}

// composed puts what a file says about a service over what is known of it.
func (l *look) composed(at *place, s *composed, n node) {
	fill := func(v node) string {
		text, ok := l.fill(at, v.text, true)
		if !ok || !v.plain() {
			s.odd = true
		}
		return text
	}
	if n.vals == nil {
		s.odd = true
		return
	}
	for _, key := range n.keys {
		v := n.at(key)
		switch key {
		case "<<", "extends":
			s.odd = true
		case "image":
			if text := fill(v); v.plain() {
				s.image = true
				s.kind, s.asked, s.extensions = imageOf(text)
			}
		case "build":
			s.build = true
		case "env_file":
			if v.plain() {
				v.items = []node{v}
			}
			s.odd = s.odd || v.items == nil
			for _, item := range v.items {
				if item.vals != nil {
					item = item.at("path")
				}
				file := path.Join(at.folder, fill(item))
				for _, name := range databaseNames {
					if !filepath.IsLocal(file) {
						break // it is not in the project
					}
					if text, ok := l.get(file, name); ok && s.env[name] == "" {
						s.env[name], _ = l.fill(at, text, false)
					}
				}
			}
		case "command":
			words := strings.Fields(v.text)
			for _, item := range v.items {
				words = append(words, item.text)
			}
			for i, w := range words[:max(len(words)-1, 0)] {
				if pw := strings.Trim(words[i+1], `"'`); w == "--requirepass" && !strings.Contains(pw, "$$") {
					s.password, _ = l.fill(at, pw, true)
				}
			}
		case "ports":
			s.odd = s.odd || v.items == nil && !v.plain()
			for _, item := range v.items {
				p, ok := l.port(item, fill)
				s.odd = s.odd || !ok
				if p.port > 0 {
					s.ports = append(s.ports, p)
				}
			}
		}
	}
	passed := func(name string) string { // a name without a value has the one of the environment file
		text, _ := l.fill(at, "${"+name+"}", true)
		return text
	}
	// Last, since it wins over env_file.
	env := n.at("environment")
	s.odd = s.odd || env.odd || env.text != ""
	for _, name := range env.keys {
		v := env.at(name)
		s.odd = s.odd || name == "<<"
		s.env[name] = fill(v)
		if v.plain() && v.text == "" {
			s.env[name] = passed(name)
		}
	}
	for _, item := range env.items {
		name, _, has := strings.Cut(item.text, "=")
		text := fill(item)
		if _, s.env[name], _ = strings.Cut(text, "="); !has {
			s.env[name] = passed(name)
		}
	}
	if s.env["POSTGRES_USER_FILE"] != "" || s.env["POSTGRES_DB_FILE"] != "" {
		s.odd = true
	}
}

var composePort = regexp.MustCompile(`^(?:(\[[0-9a-fA-F:]+\]|[0-9.]+):)?([0-9]*):([0-9]+)(?:/(tcp|udp))?$`)

// port reads one entry of ports. A port of 0 is one that no other program can count on: Docker picks it, or it is not open
// to this machine.
func (l *look) port(n node, fill func(node) string) (p published, ok bool) {
	var host, port, target, protocol string
	if n.vals != nil {
		host, port, target, protocol = fill(n.at("host_ip")), fill(n.at("published")), fill(n.at("target")), fill(n.at("protocol"))
	} else {
		text := fill(n)
		if _, err := strconv.ParseUint(strings.TrimSuffix(text, "/tcp"), 10, 16); err == nil {
			return p, true
		}
		m := composePort.FindStringSubmatch(text)
		if m == nil {
			return p, false
		}
		host, port, target, protocol = strings.Trim(m[1], "[]"), m[2], m[3], m[4]
	}
	if port == "" || protocol == "udp" || host != "" && host != "0.0.0.0" && host != "::" && !loopback(host) {
		return p, true
	}
	a, err := strconv.ParseUint(port, 10, 16)
	b, err2 := strconv.ParseUint(target, 10, 16)
	if err != nil || err2 != nil {
		return p, false
	}
	return published{int(a), int(b)}, true
}

var (
	imagePg      = regexp.MustCompile(`pg([0-9]+)`)
	imageVersion = regexp.MustCompile(`^v?([0-9]+(?:\.[0-9]+)*)`)
	images       = map[string]Kind{
		"postgres": Postgres, "postgresql": Postgres, "pgvector": Postgres, "postgis": Postgres, "timescaledb": Postgres, "timescaledb-ha": Postgres,
		"redis": Redis, "redis-stack": Redis, "redis-stack-server": Redis, "valkey": Redis,
		"mysql": MySQL, "mysql-server": MySQL, "mariadb": MySQL,
		"mongo": MongoDB, "mongodb": MongoDB, "mongodb-community-server": MongoDB, "mongodb-atlas-local": MongoDB,
	}
	imageExtensions = map[string][]string{"pgvector": {"vector"}, "postgis": {"postgis"}, "timescaledb": {"timescaledb"}, "timescaledb-ha": {"timescaledb"}}
)

// imageOf says what database an image is, of which version, and what it is made for.
func imageOf(image string) (kind Kind, asked string, extensions []string) {
	image, _, _ = strings.Cut(image, "@")
	name, tag, _ := strings.Cut(base(image), ":")
	kind, extensions = images[name], imageExtensions[name]
	if m := imagePg.FindStringSubmatch(tag); m != nil && kind == Postgres {
		asked = m[1]
	} else if m := imageVersion.FindStringSubmatch(tag); m != nil && (extensions == nil || name == "postgis") {
		asked = m[1]
	}
	return kind, asked, extensions
}

// address is where a service answers on this machine, ok false when its file does not say so.
func (s *composed) address(name, in string) (a address, ok bool) {
	a = address{Service: Service{Kind: s.kind, Asked: s.asked, Extensions: s.extensions}, host: "127.0.0.1", name: name, in: in}
	for _, p := range s.ports {
		if p.target == defaultPort[s.kind] || len(s.ports) == 1 {
			a.Port = p.port
			break
		}
	}
	first := func(names ...string) string {
		for _, n := range names {
			if v := s.env[n]; v != "" {
				return v
			}
		}
		return ""
	}
	switch s.kind {
	case Postgres:
		if a.User = first("POSTGRES_USER", "POSTGRESQL_USERNAME"); a.User == "" {
			a.User = "postgres"
		}
		a.Password = Secret(first("POSTGRES_PASSWORD", "POSTGRESQL_PASSWORD"))
		a.Database = first("POSTGRES_DB", "POSTGRESQL_DATABASE")
	case Redis:
		if a.Password = Secret(s.password); a.Password == "" {
			a.Password = Secret(first("REDIS_PASSWORD"))
		}
	}
	return a, !s.odd && a.Port > 0
}
