package imagetest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An agent that the owner adds comes to his server by itself (agents.md §3.12): one of the list from its pin, and Gemini CLI
// from the lockfile of the image. It runs as luna, who cannot change her copy of it, and goes when he removes it. The real
// packages are installed; nobody signs in, and no agent gets a prompt.
func TestAnAddedAgent(t *testing.T) {
	needSessions(t)
	name := startRunner(t, runOpts{router: true})
	r := testRouter(t)
	waitLog(t, name, logReady, 90*time.Second)
	// Who runs a program below /data/agents, but for npm, which root runs.
	mustDocker(t, "exec", "-d", name, "sh", "-c",
		`while sleep 0.05; do ps -eo user=,args= | grep '/data/agents/' | grep -v 'npm\|grep\|ps -eo' >> /tmp/who; done`)
	kinds := map[string]string{"glm": "GLM Agent"}
	var gemini struct{ Shown bool }
	if b, err := os.ReadFile(filepath.Join(machineDir, "..", "app", "internal", "contract", "agentprofiles", "gemini.json")); err != nil || json.Unmarshal(b, &gemini) != nil {
		t.Fatalf("the profile of Gemini CLI: %v", err)
	}
	if gemini.Shown { // else the hub does not add it
		kinds["gemini"] = "Gemini CLI"
	}
	for kind := range kinds {
		if err := r.Call("addAgent", map[string]any{"kind": kind}, nil); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Call("removeAgent", map[string]any{"kind": kind}, nil) })
	}
	list := ""
	poll(t, "the added agents are here", 10*time.Minute, func() (bool, error) {
		out, err := docker("exec", name, "lunafold", "agent", "list")
		list = out
		for _, title := range kinds {
			if !strings.Contains(out, title+", ready") && !strings.Contains(out, title+", sign in with") {
				return false, err
			}
		}
		return true, nil
	})
	t.Logf("agents:\n%s", list)
	who := mustDocker(t, "exec", name, "sort", "-u", "/tmp/who")
	for kind := range kinds {
		ran := false
		for _, line := range strings.Split(strings.TrimSpace(who), "\n") {
			if strings.Contains(line, "/data/agents/"+kind+"/") {
				ran = true
				if !strings.HasPrefix(line, "luna ") {
					t.Errorf("not as luna: %s", line)
				}
			}
		}
		if !ran {
			t.Errorf("nobody saw %s run:\n%s", kind, who)
		}
		if out := mustDocker(t, "exec", name, "find", "/data/agents/"+kind, "!", "-type", "l", "(", "!", "-user", "root", "-o", "-perm", "/022", ")"); out != "" {
			t.Errorf("another than root can write:\n%s", out)
		}
		if out, err := docker("exec", "-u", "1000:1000", name, "sh", "-c", "touch /data/agents/x || touch /data/agents/"+kind+"/x || rm -r /data/agents/"+kind); err == nil {
			t.Errorf("luna changed her copy of %s: %s", kind, out)
		}
	}
	if out, err := docker("exec", "-u", "1000:1000", name, "ls", "/data/keys"); err == nil {
		t.Errorf("luna reads the folder of the keys: %s", out)
	}

	if err := r.Call("removeAgent", map[string]any{"kind": "glm"}, nil); err != nil {
		t.Fatal(err)
	}
	poll(t, "the copy goes with the agent", time.Minute, func() (bool, error) {
		out, err := docker("exec", name, "sh", "-c", "ls /data/agents; lunafold agent list")
		return !strings.Contains(out, "glm") && strings.Contains(out, "Gemini CLI") == gemini.Shown, err
	})
}
