package services

import (
	"bufio"
	"context"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// noPrograms is a machine on which a program may not start.
func noPrograms(t *testing.T) machine.Machine {
	return machine.Machine{Data: t.TempDir(), User: os.Getuid(), Now: time.Now,
		Free: func(string) (int64, int64, error) { return 90, 100, nil },
		Run: func(_ context.Context, c machine.Command) error {
			t.Errorf("%s was started", c.Name)
			return nil
		}}
}

// listen answers every line of a connection with what say gives, on a free port.
func listen(t *testing.T, say func(line string) string) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				for in := bufio.NewScanner(c); in.Scan(); {
					if _, err := c.Write([]byte(say(in.Text()))); err != nil {
						return
					}
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestARunningRedisIsTakenAsItIs(t *testing.T) {
	port := listen(t, func(line string) string {
		switch line {
		case "SELECT":
			return "+OK\r\n"
		case "INFO":
			return "$21\r\nredis_version:7.2.4\r\n\r\n"
		}
		return ""
	})
	m := noPrograms(t)
	for range 2 {
		got, err := Start(context.Background(), m, t.TempDir(), needs.Service{Kind: needs.Redis, Port: port, Asked: "6.2"})
		if err != nil || got.State != machine.There || len(got.Notes) == 0 ||
			got.Notes[0] != "The project asks for Redis 6, and version 7 runs here." {
			t.Fatalf("%+v %v", got, err)
		}
	}
}

func TestTheWordsAboutAnotherRedisHoldNoValue(t *testing.T) {
	for name, answer := range map[string]string{
		"runs with another password": "-WRONGPASS invalid username-password pair\r\n",
		"is no Redis":                "HTTP/1.1 400 Bad Request\r\n",
	} {
		s := needs.Service{Kind: needs.Redis, Port: listen(t, func(string) string { return answer }), User: "ann", Password: "hunter2", From: "REDIS_URL in .env"}
		_, words, _ := askRedis(context.Background(), s)
		if !strings.Contains(words, name) || !strings.Contains(words, s.From) || strings.Contains(words, "ann") || strings.Contains(words, "hunter2") {
			t.Errorf("%q", words)
		}
	}
}

func TestOnlyWhatLunafoldKnowsIsStarted(t *testing.T) {
	for _, s := range []needs.Service{{Kind: needs.Postgres}, {Kind: needs.Redis, Port: 70000}, {Kind: needs.MySQL, Port: 3306}, {Kind: "../x", Port: 1}} {
		if _, err := Start(context.Background(), noPrograms(t), t.TempDir(), s); err == nil {
			t.Errorf("%+v was started", s)
		}
	}
}

func TestAnotherProjectWithTheSameDatabaseIsNamed(t *testing.T) {
	p := place{m: noPrograms(t), name: "postgres-5432"}
	base := t.TempDir()
	shop, blog, odd := filepath.Join(base, "shop"), filepath.Join(base, "blog"), filepath.Join(base, "odd; name")
	for _, dir := range []string{shop, blog, odd} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(root, database, want string) {
		t.Helper()
		if got, err := p.others(root, database); err != nil || got != want {
			t.Fatalf("got %q %v, want %q", got, err, want)
		}
	}
	expect(odd, "app", "")
	expect(odd, "app", "")
	expect(shop, "app", "another project")
	expect(blog, "blog", "")
	if err := os.Remove(odd); err != nil {
		t.Fatal(err)
	}
	expect(shop, "app", "")
	expect(blog, "app", "the project shop")
	if err := os.WriteFile(filepath.Join(p.m.Data, "state/project/postgres-5432.json"), []byte(`{"app":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	expect(shop, "app", "")
}

func TestTheRedisConfigurationTakesAnyPassword(t *testing.T) {
	got := redisConfig("/data/services/redis-6379", needs.Service{Port: 6379, User: "ann", Password: "a \"b\"\nport 1", Database: "20"})
	for _, want := range []string{"bind 127.0.0.1 -::1\n", "\nport 6379\n", "\ndatabases 21\n", `requirepass "a\x20\x22b\x22\x0aport\x201"`, `user "ann" on "\x3ea\x20`} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in\n%s", want, got)
		}
	}
	if strings.Contains(got, "\nport 1") {
		t.Error("the password is a line of its own")
	}
}

// The processes that a stop of the server must not name as an agent's: those that Start's servers wrote down.
func TestRunning(t *testing.T) {
	data := t.TempDir()
	if got := Running(data); len(got) != 0 {
		t.Errorf("without a service: %v", got)
	}
	for name, text := range map[string]string{
		"postgres-5432/data/postmaster.pid": "41\n/data/services/postgres-5432/data\n1700000000\n5432\n",
		"postgres-5433/data/postmaster.pid": "", // it comes up now
		"redis-6379/data/redis.pid":         "42\n",
		"redis-6380/log":                    "43\n",
	} {
		file := filepath.Join(data, "services", name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := Running(data); !maps.Equal(got, map[int]string{41: "postgres", 42: "redis-server"}) {
		t.Errorf("%v", got)
	}
}

func TestStopWithoutServicesStartsNothing(t *testing.T) {
	if err := Stop(context.Background(), noPrograms(t)); err != nil {
		t.Fatal(err)
	}
}
