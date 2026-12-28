//go:build !windows

package databases

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// The table of environment.md §11.7. What may pass and what is refused is written out here: a line that goes out of the table, or
// comes into it, fails a case.

type object = map[string]any

func postgres(more object) object {
	s := object{"image": "postgres:17", "command": nil, "entrypoint": nil, "networks": object{"default": nil}, "environment": object{"POSTGRES_PASSWORD": "pw"},
		"ports": []any{object{"mode": "ingress", "target": 5432, "published": "25432", "protocol": "tcp"}}}
	maps.Copy(s, more)
	return s
}

func redis(more object) object {
	s := object{"image": "redis:8", "ports": []any{object{"mode": "ingress", "target": 6379, "published": "26379", "protocol": "tcp"}}}
	maps.Copy(s, more)
	return s
}

func config(t *testing.T, service object, volumes object) Config {
	t.Helper()
	b, err := json.Marshal(object{"name": "shop", "services": object{"db": service, "web": object{"build": object{"context": "/p"}}}, "volumes": volumes, "networks": object{"default": object{"name": "shop_default"}}})
	if err != nil {
		t.Fatal(err)
	}
	s := needs.Secret(b)
	return Config{Dir: "/p/shop", file: "compose.yaml", json: &s}
}

func withSix(t *testing.T, is bool) {
	old := six
	six = func() bool { return is }
	t.Cleanup(func() { six = old })
}

// ends is why a service does not start: the words of the line, "" when it does.
func ends(t *testing.T, service, volumes object) string {
	t.Helper()
	_, err := config(t, service, volumes).Take("db")
	var e *Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNone):
		return "none"
	case !errors.As(err, &e):
		t.Fatalf("%v is no *Error", err)
	case e.File != "compose.yaml":
		t.Errorf("the file is %q", e.File)
	case e.Kind == restore.NoPassword:
		return "no password"
	case e.Kind != restore.AsksMore:
		t.Errorf("kind %d", e.Kind)
	}
	return string(e.What)
}

func TestDescription(t *testing.T) {
	withSix(t, true)
	const both = `[{"host_ip":"127.0.0.1","protocol":"tcp","published":"%d","target":%d},{"host_ip":"::1","protocol":"tcp","published":"%[1]d","target":%[2]d}]`
	pg, rd := fmt.Sprintf(both, 25432, 5432), fmt.Sprintf(both, 26379, 6379)
	for _, c := range []struct {
		name             string
		service, volumes object
		want             string // of the service, without its ports, which come between
		named            string
	}{
		{"the least", postgres(nil), nil, `{"environment":{"POSTGRES_PASSWORD":"pw"},"image":"postgres:17","ports":PORTS}`, `{}`},
		{"all that is taken over", postgres(object{
			"container_name": "shop_db", "restart": "unless-stopped", "user": "999:999", "shm_size": "268435456", "platform": "linux/arm64/v8",
			"command":     []any{"postgres", "-c", "max_connections=200", "--shared-buffers=256MB"},
			"environment": object{"POSTGRES_USER": "shop", "POSTGRES_DB": "shop-dev", "POSTGRES_PASSWORD": `p$$w "é<&>\ x`, "POSTGRES_HOST_AUTH_METHOD": "md5", "PGDATA": "/var/lib/postgresql/data/pgdata", "STRIPE_KEY": "app-key", "TZ": nil},
			"volumes": []any{object{"type": "volume", "source": "data", "target": "/var/lib/postgresql/data", "volume": object{}},
				object{"type": "volume", "target": "/more"}},
		}), object{"data": object{"name": "shop_data", "driver": "local", "labels": object{}}, "other": object{"name": "shop_other", "labels": object{"a": "b"}}},
			`{"command":["postgres","-c","max_connections=200","--shared-buffers=256MB"],"container_name":"shop_db","environment":{"PGDATA":"/var/lib/postgresql/data/pgdata",` +
				`"POSTGRES_DB":"shop-dev","POSTGRES_HOST_AUTH_METHOD":"md5","POSTGRES_PASSWORD":"p$$w \"é\u003c\u0026\u003e\\ x","POSTGRES_USER":"shop"},"image":"postgres:17",` +
				`"platform":"linux/arm64/v8","ports":PORTS,"restart":"unless-stopped","shm_size":"268435456","user":"999:999",` +
				`"volumes":[{"source":"data","target":"/var/lib/postgresql/data","type":"volume"},{"target":"/more","type":"volume"}]}`, `{"data":{"name":"shop_data"}}`},
		{"Redis", redis(object{"command": []any{"redis-server", "--requirepass", "p w$$", "--save", ""}, "environment": object{"REDIS_ARGS": "--x", "APP_KEY": "k"}}), nil,
			`{"command":["redis-server","--requirepass","p w$$","--save",""],"image":"redis:8","ports":PORTS}`, `{}`},
	} {
		x, err := config(t, c.service, c.volumes).Take("db")
		if err != nil {
			t.Errorf("%s: %+v", c.name, err)
			continue
		}
		ports := pg
		if x.Kind == contract.DatabaseRedis {
			ports = rd
		}
		want := `{"name":"shop","services":{"db":` + strings.Replace(c.want, "PORTS", ports, 1) + `},"volumes":` + c.named + `}`
		if got := string(*x.json); got != want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, want)
		}
		if got, want := string(*x.four), strings.Replace(want, ports, ports[:strings.Index(ports, ",{")]+"]", 1); got != want {
			t.Errorf("%s without ::1:\n got %s\nwant %s", c.name, got, want)
		}
		for _, secret := range []string{"pw", "p$$w", "app-key", "p w$$"} {
			if all := fmt.Sprintf("%v %+v %#v %v", x, x, x, config(t, c.service, c.volumes)); strings.Contains(all, secret) || strings.Contains(all, "STRIPE") {
				t.Errorf("%s: a print shows it: %s", c.name, all)
			}
		}
	}
	x, err := config(t, postgres(object{"container_name": "c", "volumes": []any{object{"type": "volume", "source": "data", "target": "/d"}}}), object{"data": object{"name": "shop_data"}}).Take("db")
	if got := strings.TrimSpace(fmt.Sprintln(x.Kind, x.Dir, x.Service, x.Project, x.Image, x.Port, x.Container, x.Volumes, err)); got != "postgres /p/shop db shop postgres:17 25432 c [shop_data] <nil>" {
		t.Errorf("%s", got)
	}
	withSix(t, false)
	if x, _ := config(t, postgres(nil), nil).Take("db"); x.four != nil || strings.Contains(string(*x.json), "::1") {
		t.Errorf("without ::1 here: %s", *x.json)
	}
}

func TestImages(t *testing.T) {
	const digest = "@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for image, want := range map[string]string{
		"postgres": "", "postgres:17.2-alpine": "", "pgvector/pgvector:pg17": "", "postgis/postgis:17-3.5": "", "timescale/timescaledb:latest-pg17": "",
		"docker.io/postgres:17": "", "docker.io/library/postgres:17": "", "index.docker.io/pgvector/pgvector:pg17": "", "library/postgres": "", "postgres:17" + digest: "", "postgres" + digest: "",
		"redis:8": "redis", "valkey/valkey:9": "redis",
	} {
		s := postgres(object{"image": image})
		if want == "redis" {
			s = redis(object{"image": image})
		}
		if got := ends(t, s, nil); got != "" {
			t.Errorf("%s: %s", image, got)
		}
	}
	for _, image := range []string{"ghcr.io/x/postgres:17", "localhost:5000/postgres", "quay.io/postgres", "bitnami/postgresql", "postgres-backup", "me/postgres", "library/pgvector/pgvector",
		"docker.io/me/redis", "docker.io/index.docker.io/postgres:17", "docker.io/index.docker.io/library/postgres", "index.docker.io/docker.io/postgres", "docker.io/docker.io/postgres", "supabase/postgres", "Postgres", "postgres:17 --privileged", "postgres:", "postgres@sha256:12", "", "redis/redis-stack:latest", "redis/redis-stack-server", "mysql:8", "mariadb", "mongo", "mongodb/mongodb-community-server"} {
		s := postgres(object{"image": image})
		if got := ends(t, s, nil); got != string(restore.OddImage) {
			t.Errorf("%q: %q", image, got)
		}
	}
	// What only makes a note.
	for image, want := range map[string]string{"redis/redis-stack:7": "redis 6379", "redis/redis-stack-server": "redis 6379", "mysql:8.4": "mysql 3306", "mariadb:11": "mysql 3306", "mongo:8": "mongodb 27017",
		"mongodb/mongodb-community-server:8.0-ubi9": "mongodb 27017", "docker.io/library/mysql": "mysql 3306", "valkey/valkey": "redis 6379"} {
		if r := ofImage(image); r == nil || fmt.Sprint(r.kind, " ", r.port) != want {
			t.Errorf("%s: %+v, want %s", image, r, want)
		}
	}
}

func TestSettings(t *testing.T) {
	// Each with a value that says something. An empty one is passed over, whatever its name.
	for want, all := range map[string]object{
		"": {"networks": object{"back": nil}, "healthcheck": object{"test": []any{"CMD", "pg_isready"}}, "expose": []any{"5432"}, "labels": object{"a": "b"},
			"depends_on": object{"web": object{"condition": "service_started"}}, "profiles": []any{"dev"}, "logging": object{"driver": "none"}, "hostname": "db", "stop_grace_period": "1m0s",
			"stop_signal": "SIGINT", "pull_policy": "always", "deploy": object{"resources": object{}}, "mem_limit": "1", "cpus": 2},
		string(restore.Builds):     {"build": object{"context": "/p"}},
		string(restore.OwnCommand): {"entrypoint": []any{"sh"}, "post_start": []any{object{"command": []any{"x"}}}, "pre_stop": []any{object{"command": []any{"x"}}}, "provider": object{"type": "x"}},
		string(restore.MoreRights): {"privileged": true, "cap_add": []any{"SYS_ADMIN"}, "devices": []any{"/dev/x"}, "device_cgroup_rules": []any{"a"}, "security_opt": []any{"x"}, "pid": "host", "ipc": "host",
			"userns_mode": "host", "cgroup": "host", "cgroup_parent": "x", "gpus": []any{object{"count": -1}}, "group_add": []any{"0"}, "use_api_socket": true, "credential_spec": object{"file": "x"}, "uts": "host"},
		string(restore.OddSetting): {"network_mode": "host", "secrets": []any{object{"source": "x"}}, "configs": []any{object{"source": "x"}}, "extra_hosts": []any{"a=1.2.3.4"}, "tmpfs": []any{"/x"},
			"volumes_from": []any{"web"}, "sysctls": object{"a": "b"}, "init": true, "runtime": "x", "extends": object{"service": "x"}, "nobody-knows-it-yet": "x", "working_dir": "/", "dns": []any{"1.1.1.1"}},
	} {
		for key, value := range all {
			if got := ends(t, postgres(object{key: value}), nil); got != want {
				t.Errorf("%s: %q, want %q", key, got, want)
			}
			for _, empty := range []any{nil, "", []any{}, object{}, false} {
				if got := ends(t, postgres(object{key: empty}), nil); got != "" {
					t.Errorf("%s with %#v: %q", key, empty, got)
				}
			}
		}
	}
	for key, values := range map[string][]any{"container_name": {"a b", "-x", "$$x"}, "restart": {"no no", object{"a": "b"}}, "user": {"$(id)", "-1"}, "shm_size": {"1 g"}, "platform": {"linux amd64"}} {
		for _, v := range values {
			if got := ends(t, postgres(object{key: v}), nil); got != string(restore.OddSetting) {
				t.Errorf("%s: %v: %q", key, v, got)
			}
		}
	}
	if got := ends(t, postgres(object{"shm_size": 64000000}), nil); got != "" {
		t.Errorf("a number: %q", got)
	}
}

func TestCommands(t *testing.T) {
	run := func(kind string, words ...string) string {
		list := []any{}
		for _, w := range words {
			list = append(list, w)
		}
		if kind == "postgres" {
			return ends(t, postgres(object{"command": list}), nil)
		}
		return ends(t, redis(object{"command": list}), nil)
	}
	fine := func(kind string, words ...string) {
		t.Helper()
		if got := run(kind, words...); got != "" {
			t.Errorf("%q: %s", words, got)
		}
	}
	not := func(kind string, words ...string) {
		t.Helper()
		if got := run(kind, words...); got != string(restore.OwnCommand) {
			t.Errorf("%q passes: %q", words, got)
		}
	}
	for _, o := range []string{"max_connections", "shared_buffers", "work_mem", "maintenance_work_mem", "effective_cache_size", "statement_timeout", "shared_preload_libraries", "auto_explain.log_min_duration",
		"fsync", "full_page_writes", "synchronous_commit", "wal_level", "max_wal_size", "max_wal_senders", "max_replication_slots", "log_statement", "log_min_duration_statement", "timezone"} {
		fine("postgres", "postgres", "-c", o+"=1")
		fine("postgres", "--"+o+"=1")
		fine("postgres", "--"+strings.ToUpper(strings.ReplaceAll(o, "_", "-"))+"=1")
		not("postgres", "-c"+o+"=1")
		not("postgres", "--"+o, "1")
	}
	fine("postgres", "postgres")
	fine("postgres", "-c", "shared_preload_libraries=pg_stat_statements,auto_explain", "-c", "max_connections=100")
	for _, o := range []string{"archive_command", "archive_library", "restore_command", "primary_conninfo", "ssl_passphrase_command", "listen_addresses", "config_file", "hba_file", "data_directory",
		"dynamic_library_path", "log_directory", "port", "unix_socket_directories", "local_preload_libraries", "session_preload_libraries", "x"} {
		dashes := strings.ReplaceAll(o, "_", "-")
		for _, words := range [][]string{{"-c", o + "=y"}, {"-c" + o + "=y"}, {"--" + o + "=y"}, {"--" + dashes + "=y"}, {"--" + strings.ToUpper(dashes) + "=y"}, {"-c", dashes + "=y"}, {"-c", "--" + o + "=y"}} {
			not("postgres", append([]string{"postgres"}, words...)...)
			not("postgres", append([]string{"postgres", "-c", "fsync=off"}, words...)...)
		}
	}
	not("postgres", "sh", "-c", "postgres")
	not("postgres", "postgres", "postgres")
	not("postgres", "postgres", "-c")
	not("postgres", "postgres", "-D", "/x")
	not("postgres", "postgres", "-p", "1")
	not("postgres", "postgres", "--single")
	not("postgres", "redis-server")
	for _, v := range []string{"", "/tmp/x", "a b", "$$x", "a;b", "a\nb", "$(id)", "'a'"} {
		not("postgres", "-c", "shared_preload_libraries="+v)
	}

	for _, o := range []string{"requirepass", "appendonly", "appendfsync", "save", "maxmemory", "maxmemory-policy", "databases", "loglevel", "port"} {
		fine("redis", "redis-server", "--"+o, "1")
		fine("redis", "--"+o, "1")
		not("redis", "--"+o+"=1")
		not("redis", "redis-server", "--"+o, "--1")
	}
	fine("redis", "valkey-server", "--save", "60", "1", "--save", "300 10", "--appendonly", "yes")
	fine("redis", "redis-server", "--save")
	fine("redis", "redis-server", "--requirepass", "a b/$$c;'\"")
	for _, words := range [][]string{{"--requirepass"}, {"--requirepass", "a\nb"}, {"--requirepass", ""}, {"--loadmodule", "/x.so"}, {"--dir", "/x"}, {"--bind", "0.0.0.0"}, {"--replicaof", "a", "1"}, {"--slaveof", "a", "1"},
		{"--aclfile", "x"}, {"--include", "x"}, {"--enable-debug-command", "yes"}, {"--SAVE", "1"}, {"--maxmemory_policy", "x"}, {"/etc/redis.conf"}, {"redis.conf", "--save", "1"}, {"-c", "x=y"}, {"--appendonly", "/x"}, {"--sentinel"}} {
		not("redis", append([]string{"redis-server"}, words...)...)
	}
	if got := ends(t, postgres(object{"command": "postgres"}), nil); got != string(restore.OwnCommand) {
		t.Errorf("a command that is no list: %q", got)
	}
}

func TestVariables(t *testing.T) {
	env := func(kv ...any) string {
		all := object{"POSTGRES_PASSWORD": "pw"}
		for i := 0; i < len(kv); i += 2 {
			all[kv[i].(string)] = kv[i+1]
		}
		return ends(t, postgres(object{"environment": all}), nil)
	}
	long := strings.Repeat("a", 63)
	for _, name := range []string{"POSTGRES_USER", "POSTGRES_DB"} {
		for v, want := range map[string]restore.What{"shop": "", "shop_dev-2": "", "_x": "", long: "", long + "a": restore.OddSetting, "-x": restore.OddSetting, "host=evil": restore.OddSetting, "a b": restore.OddSetting,
			"a'b": restore.OddSetting, `a"b`: restore.OddSetting, "a\nb": restore.OddSetting, "a\n": restore.OddSetting, "postgres://x": restore.OddSetting, "$$x": restore.OddSetting, "é": restore.OddSetting} {
			if got := env(name, v); got != string(want) {
				t.Errorf("%s=%q: %q, want %q", name, v, got, want)
			}
		}
	}
	// Old images write it between two "'" into what their psql reads, and psql can start a shell.
	for v, want := range map[string]restore.What{"p$$w \"é<&>\\ x": "", "$$(id)": "", "`id`": "", "\\! id": "", "a'b": restore.OddSetting, "a'\n\\! id": restore.OddSetting, "a\nb": restore.OddSetting, "a\n": restore.OddSetting,
		"a\rb": restore.OddSetting, "a\tb": restore.OddSetting, "a\x00b": restore.OddSetting, "a\x7fb": restore.OddSetting} {
		if got := env("POSTGRES_PASSWORD", v); got != string(want) {
			t.Errorf("the password %q: %q, want %q", v, got, want)
		}
	}
	for v, want := range map[string]restore.What{"trust": "", "scram-sha-256": "", "md5": "", "password": "", "Trust": restore.OddSetting, "trust\nhost all all all trust": restore.OddSetting, "ident": restore.OddSetting} {
		if got := env("POSTGRES_HOST_AUTH_METHOD", v); got != string(want) {
			t.Errorf("method %q: %q", v, got)
		}
	}
	for v, want := range map[string]restore.What{"/var/lib/postgresql": "", "/var/lib/postgresql/18/docker": "", "/var/lib/postgresql/../x": restore.OddSetting, "/tmp": restore.OddSetting, "/var/lib/postgresqlx": restore.OddSetting,
		"/var/lib/postgresql/a b": restore.OddSetting, "/var/lib/postgresql//": restore.OddSetting} {
		if got := env("PGDATA", v); got != string(want) {
			t.Errorf("PGDATA=%q: %q", v, got)
		}
	}
	// These count only while the image makes the folder of its data: his own `up` would never bring them back.
	for name, v := range map[string]string{"TZ": "Europe/Berlin", "LANG": "en_US.utf8", "LC_ALL": "C.UTF-8", "LC_COLLATE": "de_DE.UTF-8@euro", "LC_CTYPE": "C", "LC_MESSAGES": "C", "LC_MONETARY": "C", "LC_NUMERIC": "C",
		"LC_TIME": "C", "TIMESCALEDB_TELEMETRY": "off", "NO_TS_TUNE": "true", "TS_TUNE_MEMORY": "512MB", "TS_TUNE_NUM_CPUS": "2", "TS_TUNE_MAX_CONNS": "50", "TS_TUNE_MAX_BG_WORKERS": "8"} {
		x, err := config(t, postgres(object{"environment": object{"POSTGRES_PASSWORD": "pw", name: v, "X_" + name: "other"}}), nil).Take("db")
		if err != nil || !strings.Contains(string(*x.json), `{"POSTGRES_PASSWORD":"pw","`+name+`":"`+v+`"}`) && !strings.Contains(string(*x.json), `{"`+name+`":"`+v+`","POSTGRES_PASSWORD":"pw"}`) {
			t.Errorf("%s: %v", name, err)
		}
		for _, odd := range []string{"a b", "-x", "$$x", "a\nb", "a\n", "a'b", "a;b", "a=b", ":x", strings.Repeat("a", 129)} {
			if got := env(name, odd); got != string(restore.OddSetting) {
				t.Errorf("%s=%q: %q", name, odd, got)
			}
		}
		if got := env(name, ""); got != "" {
			t.Errorf("%s without a value: %q", name, got)
		}
	}
	for _, name := range []string{"POSTGRES_INITDB_ARGS", "POSTGRES_INITDB_WALDIR", "POSTGRES_PASSWORD_FILE", "POSTGRES_USER_FILE", "POSTGRES_DB_FILE"} {
		if got := env(name, "x"); got != string(restore.OddSetting) {
			t.Errorf("%s: %q", name, got)
		}
		if got := env(name, ""); got != "" {
			t.Errorf("%s without a value: %q", name, got)
		}
	}
	if got := ends(t, redis(object{"environment": object{"VALKEY_EXTRA_FLAGS": "--x"}}), nil); got != string(restore.OddSetting) {
		t.Errorf("VALKEY_EXTRA_FLAGS: %q", got)
	}
	for want, all := range map[string]object{"no password": {"POSTGRES_PASSWORD": nil}, "no password ": {"POSTGRES_PASSWORD": "", "POSTGRES_HOST_AUTH_METHOD": "md5"}, "": {"POSTGRES_HOST_AUTH_METHOD": "trust"}} {
		if got := ends(t, postgres(object{"environment": all}), nil); got != strings.TrimSpace(want) {
			t.Errorf("%v: %q", all, got)
		}
	}
	if got := ends(t, postgres(object{"environment": object{"POSTGRES_PASSWORD": 5}}), nil); got != string(restore.OddSetting) {
		t.Errorf("a number: %q", got)
	}
}

func TestPortsAndVolumes(t *testing.T) {
	port := func(more object) object {
		p := object{"target": 5432, "published": "5433", "protocol": "tcp"}
		maps.Copy(p, more)
		return p
	}
	for i, c := range []struct {
		ports []any
		want  string
	}{
		{[]any{port(nil)}, ""}, {[]any{port(object{"host_ip": "127.0.0.1"})}, ""}, {[]any{port(object{"host_ip": "0.0.0.0"})}, ""}, {[]any{port(object{"host_ip": "::"})}, ""}, {[]any{port(object{"host_ip": "::1"})}, ""},
		{[]any{port(nil), object{"target": 8080, "published": "80"}}, ""}, {[]any{port(object{"protocol": nil})}, ""}, {[]any{port(object{"published": "1024"})}, ""}, {[]any{port(object{"published": 5433})}, ""},
		{[]any{port(object{"host_ip": "192.168.1.4"})}, "odd"}, {[]any{port(object{"published": "1023"})}, "odd"}, {[]any{port(object{"published": "5432-5433"})}, "odd"}, {[]any{port(object{"published": ""})}, "odd"},
		{[]any{port(object{"published": "0"})}, "odd"}, {[]any{port(object{"published": "70000"})}, "odd"}, {[]any{port(nil), port(object{"published": "5434"})}, "odd"}, {[]any{"5432:5432"}, "odd"},
		{nil, "none"}, {[]any{object{"target": 8080, "published": "8080"}}, "none"}, {[]any{port(object{"protocol": "udp"})}, "none"},
	} {
		if got := ends(t, postgres(object{"ports": c.ports}), nil); got != strings.Replace(c.want, "odd", string(restore.OddSetting), 1) {
			t.Errorf("%d %v: %q, want %q", i, c.ports, got, c.want)
		}
	}
	mount := func(more object) object {
		v := object{"type": "volume", "source": "data", "target": "/var/lib/postgresql/data"}
		maps.Copy(v, more)
		return v
	}
	top := func(more object) object {
		v := object{"name": "shop_data"}
		maps.Copy(v, more)
		return object{"data": v}
	}
	for i, c := range []struct {
		mount, top object
		want       restore.What
	}{
		{mount(nil), top(nil), ""}, {mount(nil), top(object{"driver": "local"}), ""}, {mount(nil), top(object{"driver_opts": object{}, "external": false}), ""}, {mount(object{"read_only": false, "volume": object{}}), top(nil), ""},
		{mount(object{"type": "bind", "source": "/p"}), nil, restore.Mounts}, {mount(object{"type": "tmpfs", "source": nil}), nil, restore.OddSetting}, {mount(object{"type": "npipe"}), nil, restore.OddSetting},
		{mount(object{"volume": object{"subpath": "x"}}), top(nil), restore.OddSetting}, {mount(object{"read_only": true}), top(nil), restore.OddSetting}, {mount(object{"target": "x"}), top(nil), restore.OddSetting},
		{mount(nil), top(object{"driver_opts": object{"type": "none", "o": "bind", "device": "/p"}}), restore.OddSetting}, {mount(nil), top(object{"external": true}), restore.OddSetting},
		// Compose keeps a hash of the labels on the volume: with another one his own `up` offers to make it anew, without his rows.
		{mount(nil), top(object{"labels": object{"com.example.what": "the rows of shop"}}), restore.OddSetting},
		{mount(nil), top(object{"driver": "nfs"}), restore.OddSetting}, {mount(nil), top(object{"name": "/p"}), restore.OddSetting}, {mount(nil), nil, restore.OddSetting}, {mount(object{"source": "../x"}), top(nil), restore.OddSetting},
	} {
		if got := ends(t, postgres(object{"volumes": []any{c.mount}}), c.top); got != string(c.want) {
			t.Errorf("%d %v %v: %q, want %q", i, c.mount, c.top, got, c.want)
		}
	}
}

func TestOneFileWithSeveral(t *testing.T) {
	s := needs.Secret(`{"name":"shop","services":{"good":{"image":"postgres:17","environment":{"POSTGRES_PASSWORD":"a"},"ports":[{"target":5432,"published":"5433"}]},` +
		`"bad":{"image":"postgres:17","privileged":true,"environment":{"POSTGRES_PASSWORD":"a"},"ports":[{"target":5432,"published":"5434"}]}},"volumes":null}`)
	c := Config{Dir: "/p", file: "c.yml", json: &s}
	if x, err := c.Take("good"); err != nil || x.Port != 5433 || strings.Contains(string(*x.json), "bad") {
		t.Errorf("%+v %v", x, err)
	}
	var e *Error
	if _, err := c.Take("bad"); !errors.As(err, &e) || e.What != restore.MoreRights {
		t.Errorf("%+v", err)
	}
	if _, err := c.Take("gone"); !errors.Is(err, ErrNone) {
		t.Errorf("%+v", err)
	}
	for _, name := range []string{"Shop", "", "-x", "a b"} {
		s := needs.Secret(strings.Replace(string(s), `"shop"`, fmt.Sprintf("%q", name), 1))
		if _, err := (Config{json: &s}).Take("good"); !errors.As(err, &e) || e.What != restore.OddSetting {
			t.Errorf("a project %q: %+v", name, err)
		}
	}
	broken := needs.Secret(`{"name":"shop","services":{"db":`)
	if _, err := (Config{json: &broken}).Take("db"); !errors.As(err, &e) || e.Kind != restore.NotRead {
		t.Errorf("%+v", err)
	}
	if got := slices.Collect(maps.Keys(settings)); len(got) != 10+14+5+15 {
		t.Errorf("%d settings in the table, and the cases above are for 44", len(got))
	}
}
