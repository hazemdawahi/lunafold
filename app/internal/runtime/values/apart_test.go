package values

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// values.md §10.4: who else can read what comes here, by the files of the system.
func TestOtherAdmins(t *testing.T) {
	const users = "_spotlight 89\nroot 0\nmia 501\nben 502\nguest 201\n"
	for name, tc := range map[string]struct {
		group string
		want  bool
	}{
		"me alone":          {"GroupMembership: root mia\n", false},
		"another person":    {"GroupMembership: root mia ben\n", true},
		"a system account":  {"GroupMembership: root mia _spotlight guest\n", false},
		"one that is gone":  {"GroupMembership: root mia zoe\n", false},
		"no answer":         {"", false},
		"on lines below it": {"GroupMembership:\n root mia ben\n", true},
	} {
		if got := macAdmins(tc.group, users, 501); got != tc.want {
			t.Errorf("a Mac, %s: %v", name, got)
		}
	}
	const passwd = "root:x:0:0::/root:/bin/bash\nmia:x:1000:1000::/home/mia:/bin/zsh\nben:x:1001:27::/home/ben:/bin/bash\n" +
		"zoe:x:1002:1002::/home/zoe:/bin/bash\nbot:x:1003:1003::/srv/bot:/usr/sbin/nologin\nnobody:x:65534:65534::/:/bin/sh\n"
	for name, tc := range map[string]struct {
		group string
		want  bool
	}{
		"me alone":              {"sudo:x:900:mia\n", false},
		"another person":        {"users:x:100:ben\nsudo:x:900:mia,zoe\n", true},
		"in wheel":              {"wheel:x:900:zoe\n", true},
		"by his own group":      {"sudo:x:27:mia\n", true},
		"one that cannot enter": {"sudo:x:900:mia,bot,nobody\n", false},
		"another group":         {"docker:x:900:zoe\n", false},
		"no file":               {"", false},
	} {
		if got := linuxAdmins(tc.group, passwd, 1000); got != tc.want {
			t.Errorf("Linux, %s: %v", name, got)
		}
	}
}

// The programs of the system themselves, with stand-ins first on PATH.
func TestApartAsksTheSystem(t *testing.T) {
	stand := func(t *testing.T, programs map[string]string) {
		dir := t.TempDir()
		for name, says := range programs {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+says+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+"/bin")
	}
	if runtime.GOOS != "darwin" {
		// The answer of dsregcmd is read here, since a shell script is no program on Windows.
		const joined = "  AzureAdJoined : NO\r\n  EnterpriseJoined : NO\r\n  DomainJoined : YES\r\n"
		if !saysYes(joined, "azureadjoined", "enterprisejoined", "domainjoined") || saysYes(joined, "azureadjoined") || saysYes("", "domainjoined") {
			t.Error("the lines of dsregcmd are not read")
		}
		return
	}
	const alone = `case "$*" in *GroupMembership*) echo "GroupMembership: root";; *) echo "root 0";; esac`
	const two = `case "$*" in *GroupMembership*) echo "GroupMembership: root other";; *) echo "other 54321";; esac`
	const private = `printf 'Enrolled via DEP: No\nMDM enrollment: No\n'`
	for name, tc := range map[string]struct {
		profiles, dscl string
		want           contract.ValuesApart
	}{
		"my own":                    {private, alone, ""},
		"enrolled by hand":          {`printf 'Enrolled via DEP: No\nMDM enrollment: Yes (User Approved)\n'`, alone, contract.ValuesManaged},
		"enrolled by the company":   {`printf 'Enrolled via DEP: Yes\nMDM enrollment: Yes\n'`, two, contract.ValuesManaged},
		"another admin":             {private, two, contract.ValuesShared},
		"programs that say nothing": {"exit 1", "exit 1", ""},
		"one that hangs":            {"exec sleep 60", two, contract.ValuesShared},
	} {
		t.Run(name, func(t *testing.T) {
			stand(t, map[string]string{"profiles": tc.profiles, "dscl": tc.dscl})
			limit := 30 * time.Second
			if name == "one that hangs" {
				limit = 5 * time.Second // as the hello gives it
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			began := time.Now()
			if got := Apart(ctx); got != tc.want {
				t.Errorf("%q, want %q", got, tc.want)
			}
			if took := time.Since(began); took > limit+20*time.Second {
				t.Errorf("took %s", took)
			}
		})
	}
	t.Setenv("PATH", t.TempDir())
	if got := Apart(context.Background()); got != "" {
		t.Errorf("without the programs: %q", got)
	}
}
