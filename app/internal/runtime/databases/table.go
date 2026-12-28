package databases

import (
	"encoding/json"
	"net"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// What Compose gets (environment.md §11.7). Everything here says what MAY pass, and what no list has is refused.

// row is a kind of database: with programs one that starts, else one that is only noted.
type row struct {
	kind     contract.DatabaseKind
	images   []string // of Docker's own library, or exactly these
	port     int      // in the container
	programs []string // how its command may begin
	options  map[string]*regexp.Regexp
	// variables that go in, by what their values may be. Those of refused are a refusal, every other one is left out.
	variables map[string]*regexp.Regexp
}

var (
	// No "/": a library or a file by its path does not pass.
	plain = regexp.MustCompile(`^[A-Za-z0-9_.,:%+-]{1,128}$`)
	saves = regexp.MustCompile(`^(?:[A-Za-z0-9_.,:%+-]{1,128}|[0-9 ]*)$`)
	line  = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,512}$`)
	// The start scripts of Postgres before August 2018 write the password between two "'" into what psql reads, and psql can start
	// a shell.
	password = regexp.MustCompile(`^[^'\x00-\x1f\x7f]+$`)
	// A name with a "=" is a whole address for the start scripts of PostGIS and TimescaleDB.
	name    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$`)
	methods = regexp.MustCompile(`^(?:trust|scram-sha-256|md5|password)$`)
	pgdata  = regexp.MustCompile(`^/var/lib/postgresql(?:/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)
	first   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:/@+-]{0,127}$`)

	value      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:/-]*$`)
	target     = regexp.MustCompile(`^/[A-Za-z0-9_.:/-]*$`)
	projectRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	imageRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9./_-]*(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[0-9a-f]{64})?$`)
	postgresRe = regexp.MustCompile(`^--([A-Za-z0-9_.-]+)=(.*)$`)
	redisRe    = regexp.MustCompile(`^--([a-z-]+)$`)
	explainRe  = regexp.MustCompile(`^auto_explain\.[a-z_]+$`)
	refusedRe  = regexp.MustCompile(`^(?:POSTGRES_INITDB_ARGS|POSTGRES_INITDB_WALDIR|POSTGRES_.*_FILE|VALKEY_EXTRA_FLAGS)$`)
)

// options are by their names as Postgres reads them: in small letters, "-" as "_".
func options(value *regexp.Regexp, names ...string) map[string]*regexp.Regexp {
	m := map[string]*regexp.Regexp{}
	for _, n := range names {
		m[n] = value
	}
	return m
}

var table = []row{
	{
		kind: contract.DatabasePostgres, port: 5432, programs: []string{"postgres"},
		images: []string{"postgres", "pgvector/pgvector", "postgis/postgis", "timescale/timescaledb"},
		options: options(plain, "max_connections", "shared_buffers", "work_mem", "maintenance_work_mem", "effective_cache_size", "statement_timeout",
			"shared_preload_libraries", "fsync", "full_page_writes", "synchronous_commit", "wal_level", "max_wal_size", "max_wal_senders",
			"max_replication_slots", "log_statement", "log_min_duration_statement", "timezone"), // and auto_explain.*
		variables: map[string]*regexp.Regexp{"POSTGRES_USER": name, "POSTGRES_DB": name, "POSTGRES_PASSWORD": password, "POSTGRES_HOST_AUTH_METHOD": methods, "PGDATA": pgdata,
			// They count only while the image makes the folder of the data, so his own `up` would never bring them back.
			"TZ": first, "LANG": first, "LC_ALL": first, "LC_COLLATE": first, "LC_CTYPE": first, "LC_MESSAGES": first, "LC_MONETARY": first, "LC_NUMERIC": first, "LC_TIME": first,
			"TIMESCALEDB_TELEMETRY": first, "NO_TS_TUNE": first, "TS_TUNE_MEMORY": first, "TS_TUNE_NUM_CPUS": first, "TS_TUNE_MAX_CONNS": first, "TS_TUNE_MAX_BG_WORKERS": first},
	},
	{
		kind: contract.DatabaseRedis, port: 6379, programs: []string{"redis-server", "valkey-server"},
		images: []string{"redis", "valkey/valkey"},
		options: map[string]*regexp.Regexp{"requirepass": line, "appendonly": plain, "appendfsync": plain, "save": saves, "maxmemory": plain, "maxmemory_policy": plain,
			"databases": plain, "loglevel": plain, "port": plain},
	},
	{kind: contract.DatabaseRedis, port: 6379, images: []string{"redis/redis-stack", "redis/redis-stack-server"}},
	{kind: contract.DatabaseMySQL, port: 3306, images: []string{"mysql", "mariadb"}},
	{kind: contract.DatabaseMongoDB, port: 27017, images: []string{"mongo", "mongodb/mongodb-community-server"}},
}

// What happens to a setting of the service: it is taken over, left out without a word (his own `up` brings it back), or it is
// the reason of a line. One that is not here is restore.OddSetting.
const (
	takes  restore.What = "takes"
	leaves restore.What = "leaves"
)

var settings = map[string]restore.What{
	"image": takes, "command": takes, "container_name": takes, "environment": takes, "ports": takes, "volumes": takes, "restart": takes, "user": takes,
	"shm_size": takes, "platform": takes,

	"networks": leaves, "healthcheck": leaves, "expose": leaves, "labels": leaves, "depends_on": leaves, "profiles": leaves, "logging": leaves,
	"hostname": leaves, "stop_grace_period": leaves, "stop_signal": leaves, "pull_policy": leaves, "deploy": leaves, "mem_limit": leaves, "cpus": leaves,

	"build": restore.Builds, "entrypoint": restore.OwnCommand, "post_start": restore.OwnCommand, "pre_stop": restore.OwnCommand, "provider": restore.OwnCommand,

	"privileged": restore.MoreRights, "cap_add": restore.MoreRights, "devices": restore.MoreRights, "device_cgroup_rules": restore.MoreRights,
	"security_opt": restore.MoreRights, "pid": restore.MoreRights, "ipc": restore.MoreRights, "userns_mode": restore.MoreRights, "cgroup": restore.MoreRights,
	"cgroup_parent": restore.MoreRights, "gpus": restore.MoreRights, "group_add": restore.MoreRights, "use_api_socket": restore.MoreRights,
	"credential_spec": restore.MoreRights, "uts": restore.MoreRights,
}

// ofImage is the row of an image by its name, whatever its version; nil for none.
func ofImage(image string) *row {
	image, _, _ = strings.Cut(image, "@")
	for _, registry := range []string{"docker.io/", "index.docker.io/"} { // one of them: behind it comes a name
		if own, ok := strings.CutPrefix(image, registry); ok {
			image = own
			break
		}
	}
	if i := strings.LastIndexByte(image, ':'); i > strings.LastIndexByte(image, '/') {
		image = image[:i]
	}
	if own, ok := strings.CutPrefix(image, "library/"); ok && !strings.Contains(own, "/") {
		image = own
	}
	for i := range table {
		if slices.Contains(table[i].images, image) {
			return &table[i]
		}
	}
	return nil
}

// six reports whether this computer has the address ::1.
var six = func() bool {
	l, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		return false
	}
	return l.Close() == nil
}

// Take checks a service by the table and makes its description. An error is an *Error, or ErrNone.
func (c Config) Take(service string) (Description, error) {
	var all struct {
		Name     string                    `json:"name"`
		Services map[string]map[string]any `json:"services"`
		Volumes  map[string]map[string]any `json:"volumes"`
	}
	if c.json == nil || decode(string(*c.json), &all) != nil {
		return Description{}, &Error{Kind: restore.NotRead, File: c.file}
	}
	no := func(what restore.What) (Description, error) {
		return Description{}, &Error{Kind: restore.AsksMore, What: what, File: c.file}
	}
	if c.EnvFiles(service) != nil {
		return no(restore.AnotherFile) // nobody looked at them, and without them it is another database
	}
	s := filled(all.Services[service])
	if len(s) == 0 || s["ports"] == nil {
		return Description{}, ErrNone
	}
	var whats []restore.What
	for key := range s {
		what, known := settings[key]
		if !known {
			what = restore.OddSetting
		}
		whats = append(whats, what)
	}
	for _, what := range []restore.What{restore.Builds, restore.MoreRights, restore.OwnCommand, restore.OddSetting} { // the first one is said
		if slices.Contains(whats, what) {
			return no(what)
		}
	}
	image, _ := s["image"].(string)
	t := ofImage(image)
	if t == nil || t.programs == nil || !imageRe.MatchString(image) {
		return no(restore.OddImage)
	}
	if !projectRe.MatchString(all.Name) || !serviceRe.MatchString(service) {
		return no(restore.OddSetting)
	}
	x := Description{Kind: t.kind, Dir: c.Dir, Service: service, Project: all.Name, Image: image}
	out := map[string]any{"image": image}
	for _, key := range []string{"container_name", "restart", "user", "shm_size", "platform"} {
		if s[key] == nil {
			continue
		}
		if !value.MatchString(text(s[key])) {
			return no(restore.OddSetting)
		}
		out[key] = s[key]
	}
	x.Container, _ = s["container_name"].(string)
	if s["command"] != nil {
		if !t.command(s["command"]) {
			return no(restore.OwnCommand)
		}
		out["command"] = s["command"]
	}
	env, ok := t.environment(s["environment"])
	if !ok {
		return no(restore.OddSetting)
	}
	if t.kind == contract.DatabasePostgres && env["POSTGRES_PASSWORD"] == nil && env["POSTGRES_HOST_AUTH_METHOD"] != "trust" {
		return Description{}, &Error{Kind: restore.NoPassword, File: c.file}
	}
	if len(env) > 0 {
		out["environment"] = env
	}
	if x.Port, ok = t.published(s["ports"]); !ok {
		return no(restore.OddSetting)
	} else if x.Port == 0 {
		return Description{}, ErrNone
	}
	mounts, volumes, what := volumesOf(s["volumes"], all.Volumes)
	if what != "" {
		return no(what)
	}
	if len(mounts) > 0 {
		out["volumes"] = mounts
	}
	for _, v := range volumes {
		x.Volumes = append(x.Volumes, v["name"])
	}
	slices.Sort(x.Volumes)

	write := func(hosts ...string) *needs.Secret {
		var ports []any
		for _, host := range hosts {
			ports = append(ports, map[string]any{"target": t.port, "published": strconv.Itoa(x.Port), "host_ip": host, "protocol": "tcp"})
		}
		out["ports"] = ports
		b, _ := json.Marshal(map[string]any{"name": x.Project, "services": map[string]any{service: out}, "volumes": volumes}) // of plain values alone
		json := needs.Secret(b)
		return &json
	}
	if x.json = write("127.0.0.1"); six() {
		x.json, x.four = write("127.0.0.1", "::1"), x.json
	}
	return x, nil
}

// EnvFiles are the files that Compose has to open to say what a service gets, absolute and sorted: those of its env_file, and those
// of all services when one of its variables has no value, which only the whole answer has. nil when there are none, or when they
// were read (ReadEnv).
func (c Config) EnvFiles(service string) []string {
	all, _ := c.whole().(map[string]any)
	services, _ := all["services"].(map[string]any)
	s, _ := services[service].(map[string]any)
	variables, _ := s["environment"].(map[string]any)
	for _, v := range variables {
		if v == nil {
			return envFiles(c.Dir, all)
		}
	}
	return envFiles(c.Dir, s)
}

// envFiles are the files of every env_file in v, wherever it stands: jobs and hooks of a service have one too.
func envFiles(dir string, v any) (files []string) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			files = append(files, envFiles(dir, one)...)
		}
	case map[string]any:
		for key, one := range v {
			list, ok := one.([]any)
			if key != "env_file" || !ok {
				files = append(files, envFiles(dir, one)...)
				continue
			}
			for _, file := range list {
				if m, ok := file.(map[string]any); ok {
					file = m["path"]
				}
				if name := text(file); filepath.IsAbs(name) {
					files = append(files, name)
				} else if name != "" {
					files = append(files, filepath.Join(dir, name))
				}
			}
		}
	}
	slices.Sort(files)
	return slices.Compact(files)
}

// whole is Compose's answer, nil when it cannot be read.
func (c Config) whole() (all any) {
	if c.json != nil {
		_ = decode(string(*c.json), &all)
	}
	return all
}

func decode(s string, to any) error {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	return d.Decode(to)
}

// filled is what has a value: null, false and what is empty say nothing.
func filled(all map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range all {
		switch v := v.(type) {
		case nil:
			continue
		case bool:
			if !v {
				continue
			}
		case string:
			if v == "" {
				continue
			}
		case []any:
			if len(v) == 0 {
				continue
			}
		case map[string]any:
			if len(v) == 0 {
				continue
			}
		}
		out[k] = v
	}
	return out
}

// text is a string or a number as a string, "" for anything else.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

func objects(v any) (all []map[string]any, ok bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, v == nil
	}
	for _, one := range list {
		m, ok := one.(map[string]any)
		if !ok {
			return nil, false
		}
		all = append(all, filled(m))
	}
	return all, true
}

// command reports whether every word of a command is the server's own program or one of its options with a plain value.
func (t *row) command(v any) bool {
	list, ok := v.([]any)
	if !ok {
		return false
	}
	var words []string
	for _, w := range list {
		word, ok := w.(string)
		if !ok {
			return false
		}
		words = append(words, word)
	}
	if len(words) > 0 && slices.Contains(t.programs, words[0]) {
		words = words[1:]
	}
	for len(words) > 0 {
		word, values := words[0], []string(nil)
		words = words[1:]
		option := ""
		if t.kind == contract.DatabasePostgres {
			if word == "-c" && len(words) > 0 {
				word, words = "--"+words[0], words[1:]
			}
			m := postgresRe.FindStringSubmatch(word)
			if m == nil {
				return false
			}
			option, values = m[1], []string{m[2]}
		} else {
			m := redisRe.FindStringSubmatch(word)
			if m == nil {
				return false
			}
			option = m[1]
			for len(words) > 0 && !strings.HasPrefix(words[0], "-") { // with a "-" it is a name, never a value
				values, words = append(values, words[0]), words[1:]
			}
		}
		option = strings.ReplaceAll(strings.ToLower(option), "-", "_")
		may := t.options[option]
		if may == nil && t.kind == contract.DatabasePostgres && explainRe.MatchString(option) {
			may = plain
		}
		if may == nil || len(values) == 0 && option != "save" || slices.ContainsFunc(values, func(v string) bool { return !may.MatchString(v) }) {
			return false
		}
	}
	return true
}

// environment are the variables that go in. The others are left out: `env_file: .env` would put the app's keys into the database.
func (t *row) environment(v any) (map[string]any, bool) {
	all, isMap := v.(map[string]any)
	if !isMap {
		return nil, v == nil
	}
	out := map[string]any{}
	for name, v := range filled(all) {
		if refusedRe.MatchString(name) {
			return nil, false
		}
		if may := t.variables[name]; may != nil {
			if s, ok := v.(string); !ok || !may.MatchString(s) {
				return nil, false
			}
			out[name] = v
		}
	}
	return out, true
}

// published is the port of the kind on this computer, 0 when there is none. ok is false when it is not one plain number from
// 1024 up, or stands on the address of one network alone.
func (t *row) published(v any) (port int, ok bool) {
	ports, ok := objects(v)
	if !ok {
		return 0, false
	}
	for _, p := range ports {
		if text(p["target"]) != strconv.Itoa(t.port) || p["protocol"] != nil && p["protocol"] != "tcp" {
			continue
		}
		n, err := strconv.ParseUint(text(p["published"]), 10, 16)
		if err != nil || n < 1024 || port != 0 {
			return 0, false
		}
		if host := text(p["host_ip"]); !slices.Contains([]string{"", "0.0.0.0", "127.0.0.1", "::", "::1"}, host) {
			return 0, false
		}
		port = int(n)
	}
	return port, true
}

// volumesOf are the mounts of a service and the volumes that they name, else why not.
func volumesOf(v any, top map[string]map[string]any) (mounts []any, named map[string]map[string]string, what restore.What) {
	list, ok := objects(v)
	if !ok {
		return nil, nil, restore.OddSetting
	}
	named = map[string]map[string]string{}
	for _, m := range list {
		if m["type"] == "bind" {
			return nil, nil, restore.Mounts
		}
		at := text(m["target"])
		if m["type"] != "volume" || !only(m, "type", "source", "target") || !target.MatchString(at) {
			return nil, nil, restore.OddSetting
		}
		mount := map[string]any{"type": "volume", "target": at}
		if m["source"] != nil {
			source := text(m["source"])
			// Its options can name a folder of the computer. Compose keeps a hash of its name, driver, options and labels on it, and
			// with another one his own `up` offers to make it anew, without his rows: so what Compose gets has all that it counts.
			volume := filled(top[source])
			full := text(volume["name"])
			if !value.MatchString(source) || !value.MatchString(full) || !only(volume, "name", "driver") ||
				volume["driver"] != nil && volume["driver"] != "local" {
				return nil, nil, restore.OddSetting
			}
			mount["source"], named[source] = source, map[string]string{"name": full}
		}
		mounts = append(mounts, mount)
	}
	return mounts, named, ""
}

func only(m map[string]any, keys ...string) bool {
	for k := range m {
		if !slices.Contains(keys, k) {
			return false
		}
	}
	return true
}
