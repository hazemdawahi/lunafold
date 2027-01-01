package sync

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const shareEnv = "LUNAFOLD_TEST_SHARE"

// takeShare leaves this program one share of the tests: "2/10" is every tenth one, from the second on. So several machines run the package, and
// a new test is in one of the shares by itself. Tests that stand side by side take about as long, so the shares do too. With -test.list the
// program names its share.
func takeShare(share string) error {
	if share == "" {
		return nil
	}
	var k, n int
	if _, err := fmt.Sscanf(share, "%d/%d", &k, &n); err != nil || k < 1 || k > n {
		return fmt.Errorf("%s is %q, and not like 2/10", shareEnv, share)
	}
	os.Unsetenv(shareEnv) // a test that starts this program again wants one test of it
	self, err := os.Executable()
	if err != nil {
		return err
	}
	out, err := exec.Command(self, "-test.list=.").Output()
	if err != nil {
		return fmt.Errorf("the names of the tests: %w", err)
	}
	all := slices.DeleteFunc(strings.Fields(string(out)), func(name string) bool { return strings.HasPrefix(name, "Benchmark") })
	var mine []string
	for i := k - 1; i < len(all); i += n {
		mine = append(mine, all[i])
	}
	flag.Parse()
	which := "test.run"
	if flag.Lookup("test.list").Value.String() != "" {
		which = "test.list"
	}
	return flag.Set(which, "^("+strings.Join(mine, "|")+")$")
}

func TestEveryTestIsInOneShare(t *testing.T) {
	names := func(share string) []string {
		cmd := exec.Command(os.Args[0], "-test.list=.")
		cmd.Env = append(os.Environ(), shareEnv+"="+share)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("the share %q: %v", share, err)
		}
		return slices.DeleteFunc(strings.Fields(string(out)), func(name string) bool { return strings.HasPrefix(name, "Benchmark") })
	}
	all, shared := names(""), []string{}
	for _, share := range []string{"1/3", "2/3", "3/3"} {
		part := names(share)
		if len(part) < len(all)/3 {
			t.Errorf("the share %s has %d of %d tests", share, len(part), len(all))
		}
		shared = append(shared, part...)
	}
	slices.Sort(all)
	slices.Sort(shared)
	if !slices.Equal(all, shared) {
		t.Errorf("three shares have %d tests, and there are %d", len(shared), len(all))
	}
	for _, wrong := range []string{"0/3", "4/3", "x"} {
		if takeShare(wrong) == nil {
			t.Errorf("%q is taken for a share", wrong)
		}
	}
}
