package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type exitCoder int

func (e exitCoder) Error() string { return "exit status" }
func (e exitCoder) ExitCode() int { return int(e) }

// `lunafold setup` runs this version's wizard with the terminal and passes its exit code on; a
// development build runs nothing.
func TestSetupRunsTheWizardOfThisVersion(t *testing.T) {
	r := newRig(t, false)
	var argv []string
	r.runInput = func(_ context.Context, _ io.Reader, _, _ io.Writer, name string, args ...string) error {
		argv = append([]string{name}, args...)
		return exitCoder(3)
	}
	e, _, _ := r.env("", "setup", "--recover")
	e.Version = "1.2.3"
	if code := Run(context.Background(), e); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if want := []string{"npx", "--yes", "lunafold@1.2.3", "init", "--recover"}; !slices.Equal(argv, want) {
		t.Fatalf("argv %q", argv)
	}
	argv = nil
	e, _, errOut := r.env("", "setup")
	e.Version = devVersion
	if code := Run(context.Background(), e); code != 2 || argv != nil ||
		errOut.String() != "lunafold setup: development build; run setup from the repository (setup/)\n" {
		t.Fatalf("dev build: %d %q %q", code, argv, errOut)
	}
	e, _, errOut = r.env("", "help", "--all")
	if Run(context.Background(), e); !strings.Contains(errOut.String(), "lunafold setup [setup options]") {
		t.Fatalf("usage: %q", errOut)
	}
}

// harness.md N5: `version --json` lists the test switches only under LUNAFOLD_TEST_HOOKS=1.
func TestVersionJSON(t *testing.T) {
	r := newRig(t, false)
	for env, want := range map[string]string{
		"LUNAFOLD_TEST_HOOKS=1": `{"version":"0.1.0","testHooks":["power","network","secrets_dir","ca_file","no_power_source","local_runner","boot_id","idle_pull","project_url","data","values_apart"]}` + "\n",
		"LUNAFOLD_TEST_HOOKS=0": `{"version":"0.1.0","testHooks":[]}` + "\n",
	} {
		e, out, _ := r.env("", "version", "--json")
		e.Environ = []string{env}
		if code := Run(context.Background(), e); code != 0 || out.String() != want {
			t.Fatalf("%s: %d %q", env, code, out)
		}
	}
	if code, out, _ := r.run(t, "", "version"); code != 0 || out != "lunafold 0.1.0\n" {
		t.Fatalf("plain: %d %q", code, out)
	}
}

// machine.md §3: --now recreates the container whatever compose's change detection does, after
// checking that the host has docker compose.
func TestOwnScriptChecksComposeFirst(t *testing.T) {
	s := ownScript("", ownKey, true)
	check := `$docker compose version > /dev/null 2>&1 || { echo "lunafold: this host has no docker compose; re-run lunafold setup" >&2; exit 1; }`
	up := `$docker compose --project-directory "$dir" -f "$dir/compose.yaml" up -d --force-recreate`
	if i, j := strings.Index(s, check), strings.Index(s, up); i < 0 || j < i {
		t.Fatalf("script:\n%s", s)
	}
	home := t.TempDir()
	dir := filepath.Join(home, "m")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine.env"), []byte("LUNAFOLD_PROVIDER=own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\n[ \"$1\" != info ] || exit 0\necho \"$@\" >> \"$HOME/docker-args\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-s")
	cmd.Stdin = strings.NewReader(ownScript(dir, ownKey, true))
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home}
	out, err := cmd.CombinedOutput()
	if args, _ := os.ReadFile(filepath.Join(home, "docker-args")); err == nil || !strings.Contains(string(out), "this host has no docker compose") ||
		string(args) != "compose version\n" {
		t.Fatalf("no compose: %v %s, docker %q", err, out, args)
	}
}
