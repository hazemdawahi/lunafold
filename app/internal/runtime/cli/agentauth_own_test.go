package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const ownCred = "sk-ant-oat01-FAKE-credential-value"

// runScript runs a generated remote script with sh, a fake docker on PATH and HOME in a temp dir.
func runScript(t *testing.T, script, home string) (string, error) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := "#!/bin/sh\necho \"$@\" > \"$HOME/docker-args\"\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-s")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func TestAgentAuthSetOnOwnMachine(t *testing.T) {
	r := newRig(t, false)
	var argv []string
	var script string
	r.runInput = func(_ context.Context, stdin io.Reader, _, _ io.Writer, name string, args ...string) error {
		data, err := io.ReadAll(stdin)
		script, argv = string(data), append([]string{name}, args...)
		return err
	}
	home := t.TempDir()
	dir := filepath.Join(home, ".lunafold")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(dir, "machine.env")
	old := "LUNAFOLD_ROUTER_URL=https://r.example\nLUNAFOLD_MACHINE_TOKEN=lfd_FAKE-machine\nANTHROPIC_API_KEY=sk-ant-api03-FAKE-old\n" +
		"LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1\nLUNAFOLD_PROVIDER=own\n"
	if err := os.WriteFile(env, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := r.run(t, ownCred+"\n", "agent", "auth", "set", "--ssh", "sam@box.example")
	if code != 0 || strings.Contains(out+errOut, "FAKE") || !strings.Contains(out, "--now") {
		t.Fatalf("set: %d %q %q", code, out, errOut)
	}
	if strings.Join(argv, " ") != "ssh -T -- sam@box.example sh -s" || strings.Contains(strings.Join(argv, " "), "FAKE") {
		t.Fatalf("ssh argv %q", argv)
	}
	if res, err := runScript(t, script, home); err != nil {
		t.Fatalf("script: %v %s", err, res)
	}
	data, _ := os.ReadFile(env)
	got := string(data)
	if !strings.Contains(got, "CLAUDE_CODE_OAUTH_TOKEN="+ownCred+"\n") || strings.Contains(got, "ANTHROPIC_API_KEY") ||
		strings.Contains(got, "SET_AT=1\n") || !strings.Contains(got, "LUNAFOLD_MACHINE_TOKEN=lfd_FAKE-machine\n") ||
		strings.Count(got, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=") != 1 {
		t.Fatalf("machine.env:\n%s", got)
	}
	if st, _ := os.Stat(env); st.Mode().Perm() != 0o600 {
		t.Fatalf("machine.env mode %v", st.Mode())
	}
	if _, err := os.Stat(filepath.Join(home, "docker-args")); err == nil {
		t.Fatal("restarted without --now")
	}

	code, _, _ = r.run(t, "sk-ant-api03-FAKE-new-key-value\n", "agent", "auth", "set", "--ssh", "box", "--dir", dir, "--now")
	if code != 0 {
		t.Fatalf("--now: %d", code)
	}
	other := t.TempDir() // --dir, not $HOME/.lunafold
	if res, err := runScript(t, script, other); err != nil {
		t.Fatalf("script --now: %v %s", err, res)
	}
	data, _ = os.ReadFile(env)
	if !strings.Contains(string(data), "ANTHROPIC_API_KEY=sk-ant-api03-FAKE-new-key-value\n") || strings.Contains(string(data), "OAUTH") {
		t.Fatalf("machine.env after --now:\n%s", data)
	}
	if args, _ := os.ReadFile(filepath.Join(other, "docker-args")); !strings.HasPrefix(string(args), "compose --project-directory "+dir+" ") {
		t.Fatalf("docker %q", args)
	}

	missing := t.TempDir()
	if res, err := runScript(t, ownScript("", "CLAUDE_CODE_OAUTH_TOKEN", ownCred, "2", true), missing); err == nil ||
		!strings.Contains(res, "no machine.env") {
		t.Fatalf("missing machine.env: %v %s", err, res)
	}

	for _, bad := range [][]string{
		{"--ssh", "-oProxyCommand=x"},
		{"--ssh", "box", "--app", "lf-app"},
		{"--ssh", "box", "--dir", "relative"},
		{"--ssh", "box", "--dir", "/a/../b"},
		{"--ssh", "box", "--dir", "/a b"},
		{"--app", "lf-app", "--machine", "m1", "--dir", "/x"},
	} {
		if code, _, _ := r.run(t, ownCred+"\n", append([]string{"agent", "auth", "set"}, bad...)...); code != exitUsage {
			t.Fatalf("%v: exit %d", bad, code)
		}
	}
	if code, _, errOut := r.run(t, "sk-ant-oat01-FAKE'$(x)\n", "agent", "auth", "set", "--ssh", "box"); code != exitError || strings.Contains(errOut, "$(x)") {
		t.Fatalf("unsafe credential: %d %q", code, errOut)
	}
}

func TestOwnScriptRestartsWithCompose(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "m")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine.env"), []byte("LUNAFOLD_PROVIDER=own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := runScript(t, ownScript(dir, "CLAUDE_CODE_OAUTH_TOKEN", ownCred, "5", true), home); err != nil {
		t.Fatalf("script: %v %s", err, res)
	}
	args, _ := os.ReadFile(filepath.Join(home, "docker-args"))
	if want := "compose --project-directory " + dir + " -f " + dir + "/compose.yaml up -d --force-recreate\n"; string(args) != want {
		t.Fatalf("docker %q, want %q", args, want)
	}
}
