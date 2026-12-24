//go:build !windows

// Command fake-cloud is a provider's command line tool in the end to end tests (docs/integration/harness.md): the
// stand-in of package fakecloud under the name it is called with, and the few commands of AWS's IAM that make and delete a
// start key (power.md §8.1). Everything it knows is in the folder of its own program, so all computers of a test see the
// same server. It reaches no network.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower/fakecloud"
)

func main() {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-cloud:", err)
		os.Exit(99)
	}
	dir := filepath.Dir(self)
	unlock := lock(filepath.Join(dir, "lock"))
	code := run(dir, os.Args[1:])
	unlock()
	os.Exit(code)
}

// lock keeps the test, which changes the same files, out while one command runs. A lock of 5 s is a dead one's.
func lock(path string) (unlock func()) {
	for os.Mkdir(path, 0o700) != nil {
		if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) > 5*time.Second {
			_ = os.Remove(path)
		}
		time.Sleep(2 * time.Millisecond)
	}
	return func() { _ = os.Remove(path) }
}

func run(dir string, args []string) int {
	if filepath.Base(os.Args[0]) != "aws" || len(args) < 2 || args[0] != "iam" && args[1] != "describe-volumes" {
		os.Setenv("HOME", dir) // fakecloud keeps its server and its log there
		return fakecloud.Main()
	}
	line, _ := json.Marshal(fakecloud.Call{Pid: os.Getpid(), Tool: "aws", Args: args})
	if log, err := os.OpenFile(filepath.Join(dir, "fakecloud.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		_, _ = log.Write(append(line, '\n'))
	}
	answer, refusal := iam(filepath.Join(dir, "iam.json"), args)
	if refusal != "" {
		fmt.Fprintf(os.Stderr, "\naws: [ERROR]: An error occurred (%s) when calling the operation: refused\n", refusal)
		return 254
	}
	if answer != nil {
		raw, _ := json.Marshal(answer)
		fmt.Println(string(raw))
	}
	return 0
}

// Key is an access key.
type Key struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// account is what IAM knows: one user, its policy and its keys. Made counts the keys that there ever were.
type account struct {
	User   string `json:"user"`
	Policy string `json:"policy"`
	Keys   []Key  `json:"keys"`
	Made   int    `json:"made"`
}

// iam does one command and returns what it prints, or the code of AWS's error.
func iam(file string, args []string) (answer any, refusal string) {
	var a account
	if raw, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(raw, &a)
	}
	option := func(flag string) string {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	user := option("--user-name")
	there := a.User != "" && a.User == user
	switch args[1] {
	case "describe-volumes":
		return []string{}, "" // no disk with a key of its own
	case "create-user":
		if there {
			return nil, "EntityAlreadyExists"
		}
		a.User = user
	case "put-user-policy":
		if !there {
			return nil, "NoSuchEntity"
		}
		a.Policy = option("--policy-document")
	case "list-access-keys":
		if !there {
			return nil, "NoSuchEntity"
		}
		ids := []string{}
		for _, k := range a.Keys {
			ids = append(ids, k.ID)
		}
		return ids, ""
	case "create-access-key":
		if !there {
			return nil, "NoSuchEntity"
		}
		if len(a.Keys) == 2 {
			return nil, "LimitExceeded"
		}
		a.Made++
		k := Key{ID: fmt.Sprintf("AKIALUNAFOLDTEST%04d", a.Made), Secret: fmt.Sprintf("%s%04d", strings.Repeat("Ab/9", 9), a.Made)}
		a.Keys = append(a.Keys, k)
		answer = k
	case "delete-access-key":
		i := slices.IndexFunc(a.Keys, func(k Key) bool { return k.ID == option("--access-key-id") })
		if !there || i < 0 {
			return nil, "NoSuchEntity"
		}
		a.Keys = slices.Delete(a.Keys, i, i+1)
	case "delete-user-policy":
		if !there || a.Policy == "" {
			return nil, "NoSuchEntity"
		}
		a.Policy = ""
	case "delete-user":
		switch {
		case !there:
			return nil, "NoSuchEntity"
		case a.Policy != "" || len(a.Keys) > 0:
			return nil, "DeleteConflict"
		}
		a.User = ""
	default:
		return nil, "InvalidAction"
	}
	raw, _ := json.Marshal(a)
	if err := os.WriteFile(file+".new", raw, 0o600); err != nil {
		return nil, "ServiceFailure"
	}
	if err := os.Rename(file+".new", file); err != nil { // in one step: the test reads it at any moment
		return nil, "ServiceFailure"
	}
	return answer, ""
}
