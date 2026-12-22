// Package fakecloud is a stand-in for a provider's command line tool in tests: one program that answers as aws, gcloud,
// az, hcloud or doctl, by the name it is called with, in the form that the real ones print. It has one server, kept in
// $HOME/fakecloud.json, which its commands start, stop and tag, and it adds each call to $HOME/fakecloud.log. Nothing
// here reaches a network.
package fakecloud

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Cloud is what the stand-in knows.
type Cloud struct {
	// State is the server's state in the provider's own word.
	State string `json:"state"`
	// Size is the kind of server, that of the contract's example when it is empty. hcloud and doctl are not asked for it.
	Size string `json:"size"`
	// Tag is the value of the server's lunafold tag.
	Tag string `json:"tag"`
	// SignIns are the names that the tool lists.
	SignIns []string `json:"signIns"`
	// Blind are the sign-ins that do not see the server, "" for the tool's default, and what each of them gets.
	Blind map[string]Reply `json:"blind"`
	// Fails are replies to an action instead of doing it: read, start, stop, tag, list; with "@" and the name of a
	// sign-in ("tag@admin", "tag@" for the default) only to that one's.
	Fails map[string]Reply `json:"fails"`
}

// Reply is what a tool prints and how it exits.
type Reply struct {
	Exit   int    `json:"exit"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	// Hang: the tool and a program that it started ignore SIGTERM and stay.
	Hang bool `json:"hang"`
}

// Call is one run of the stand-in.
type Call struct {
	Pid    int      `json:"pid"`
	Tool   string   `json:"tool"`
	Args   []string `json:"args"`
	Env    []string `json:"env"`
	Dir    string   `json:"dir"`
	Input  string   `json:"input"`  // all of its standard input
	Leader bool     `json:"leader"` // of a session of its own, so without a terminal
}

// tools has the providers' words for a running and a stopped server, the size of the contract's example, and a read's
// answer with places for the state, the tag and the size.
var tools = map[string]struct{ running, stopped, size, server string }{
	"aws": {"running", "stopped", "g4dn.xlarge", `{"state":"STATE","size":"SIZE","tags":[{"Key":"Name","Value":"build-box"},{"Key":"lunafold","Value":"TAG"}],` +
		`"public":"203.0.113.7","private":"10.0.0.2"}`},
	"gcloud": {"RUNNING", "TERMINATED", "n1-standard-8", `{"status":"STATE","labels":{"lunafold":"TAG"},` +
		`"machineType":"https://www.googleapis.com/compute/v1/projects/example.com:build-farm/zones/us-central1-a/machineTypes/SIZE",` +
		`"networkInterfaces":[{"accessConfigs":[{"natIP":"203.0.113.7"}],"networkIP":"10.0.0.2"}]}`},
	"az": {"VM running", "VM deallocated", "Standard_NC4as_T4_v3",
		`{"state":"STATE","size":"SIZE","group":null,"tags":{"lunafold":"TAG"},"public":"203.0.113.7","private":"10.0.0.2"}`},
	"hcloud": {"running", "off", "", `{"id":42000001,"name":"build-box","status":"STATE","labels":{"lunafold":"TAG"},` +
		`"public_net":{"ipv4":{"ip":"203.0.113.7"},"ipv6":{"ip":"2001:db8:1::/64"}},"private_net":[{"ip":"10.0.0.2"}]}`},
	"doctl": {"active", "off", "", `[{"id":386734086,"name":"build-box","status":"STATE","tags":["web","lunafold:TAG"],` +
		`"networks":{"v4":[{"ip_address":"10.0.0.2","type":"private"},{"ip_address":"203.0.113.7","type":"public"}]}}]`},
}

// actions are the tools' own words for what they are asked.
var actions = map[string]string{
	"describe-instances": "read", "describe": "read", "show": "read", "get": "read",
	"start-instances": "start", "start": "start", "poweron": "start", "power-on": "start",
	"stop-instances": "stop", "stop": "stop", "deallocate": "stop", "shutdown": "stop",
	"create-tags": "tag", "add-labels": "tag", "add-label": "tag", "tag": "tag",
	"list-profiles": "list", "list": "list",
}

// Named reports whether a program is called by the name of one of the tools.
func Named(program string) bool {
	_, ok := tools[filepath.Base(program)]
	return ok
}

// Main is the whole program; it returns the exit status.
func Main() int {
	home, tool, args := os.Getenv("HOME"), filepath.Base(os.Args[0]), os.Args[1:]
	input, _ := io.ReadAll(os.Stdin)
	dir, _ := os.Getwd()
	session, _ := unix.Getsid(0)
	line, _ := json.Marshal(Call{os.Getpid(), tool, args, os.Environ(), dir, string(input), session == os.Getpid()})
	log, err := os.OpenFile(filepath.Join(home, "fakecloud.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		_, err = log.Write(append(line, '\n'))
	}
	file := filepath.Join(home, "fakecloud.json")
	var cloud Cloud
	if raw, rerr := os.ReadFile(file); err == nil && rerr == nil {
		err = json.Unmarshal(raw, &cloud)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakecloud:", err)
		return 99
	}
	before := cloud.State + cloud.Tag
	reply := cloud.answer(tool, args)
	if cloud.State+cloud.Tag != before {
		raw, _ := json.Marshal(cloud)
		_ = os.WriteFile(file+".new", raw, 0o600)
		_ = os.Rename(file+".new", file)
	}
	fmt.Print(reply.Stdout)
	fmt.Fprint(os.Stderr, reply.Stderr)
	if reply.Hang {
		hang()
	}
	return reply.Exit
}

// answer does what the arguments ask and says what the tool prints.
func (c *Cloud) answer(tool string, args []string) Reply {
	if slices.Equal(args, []string{"hang"}) {
		return Reply{Hang: true}
	}
	action, signIn, tag := "", "", ""
	for i, a := range args {
		if action == "" {
			action = actions[a]
		}
		if i > 0 && slices.Contains([]string{"--profile", "--configuration", "--context"}, args[i-1]) {
			signIn = a
		}
		if strings.Contains(a, "lunafold") {
			tag = a[strings.LastIndexAny(a, "=:")+1:]
		}
	}
	words := tools[tool]
	for _, key := range []string{action, action + "@" + signIn} {
		if r, ok := c.Fails[key]; ok {
			return r
		}
	}
	if r, ok := c.Blind[signIn]; ok && action != "list" {
		return r
	}
	switch action {
	case "read":
		places := strings.NewReplacer("STATE", c.State, "TAG", c.Tag, "SIZE", cmp.Or(c.Size, words.size))
		return Reply{Stdout: places.Replace(words.server)}
	case "start":
		c.State = words.running
	case "stop":
		c.State = words.stopped
	case "tag":
		c.Tag = tag
	case "list":
		return Reply{Stdout: strings.Join(c.SignIns, "\n") + "\n"}
	default:
		return Reply{Exit: 98, Stderr: "fakecloud: no such command\n"}
	}
	return Reply{}
}

// hang stays until it is killed, with one more program of its own that does the same and keeps the output open.
func hang() {
	signal.Ignore(syscall.SIGTERM)
	if self, err := os.Executable(); err == nil && len(os.Args) != 2 {
		child := exec.Cmd{Path: self, Args: []string{os.Args[0], "hang"}, Stdout: os.Stdout, Stderr: os.Stderr}
		_ = child.Start()
	}
	time.Sleep(time.Hour)
}
