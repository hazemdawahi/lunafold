package contract

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// launchRows are the rows of a section of launch.md: the cells of each, without the backticks, below the table's head.
func launchRows(t *testing.T, section string) [][]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(contractsDir, "launch.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, text, ok := strings.Cut(string(raw), "\n## "+section)
	if !ok {
		t.Fatalf("launch.md has no section %q", section)
	}
	text, _, _ = strings.Cut(text, "\n## ")
	var rows [][]string
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		var cells []string
		for _, c := range strings.Split(strings.Trim(line, "|"), "|") {
			cells = append(cells, strings.Trim(strings.TrimSpace(c), "`"))
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 {
		t.Fatalf("section %q has no rows", section)
	}
	return rows
}

// The contract, its schema and the lists of the program say the same.
func TestLaunchTables(t *testing.T) {
	var features []string
	for _, r := range launchRows(t, "1. ") {
		features = append(features, r[0])
	}
	var here []string
	for _, f := range Features {
		here = append(here, string(f))
	}
	if !slices.Equal(features, here) {
		t.Errorf("launch.md §1 has %v, Features %v", features, here)
	}
	if got := enumOf(t, schemas(t).def("common/SleepingFeature")); !slices.Equal(got, here) {
		t.Errorf("the schema has %v, Features %v", got, here)
	}
	messages := launchRows(t, "4. ")
	for _, r := range messages {
		if got := SleepingMessages[r[0]]; string(got) != r[2] {
			t.Errorf("%s: %q, launch.md §4 %q", r[0], got, r[2])
		}
	}
	if len(messages) != len(SleepingMessages) {
		t.Errorf("launch.md §4 has %d messages, SleepingMessages %d", len(messages), len(SleepingMessages))
	}
	caps := launchRows(t, "5. ")
	for _, r := range caps {
		if got := SleepingCapabilities[Capability(r[0])]; string(got) != r[1] {
			t.Errorf("%s: %q, launch.md §5 %q", r[0], got, r[1])
		}
	}
	if len(caps) != len(SleepingCapabilities) {
		t.Errorf("launch.md §5 has %d capabilities, SleepingCapabilities %d", len(caps), len(SleepingCapabilities))
	}
}

func TestSleepingIn(t *testing.T) {
	awake := func(environ ...string) (names []string) {
		s := SleepingIn(environ)
		for _, f := range Features {
			if s.Awake(f) {
				names = append(names, string(f))
			}
		}
		return names
	}
	var all []string
	for _, f := range Features[1:] { // without sessions, which have a variable of their own
		all = append(all, string(f))
	}
	const hooks = "LUNAFOLD_TEST_HOOKS=1"
	for name, c := range map[string]struct{ got, want []string }{
		"nothing":                  {awake(), nil},
		"no test":                  {awake("LUNAFOLD_AWAKE=all"), nil},
		"hooks that are off":       {awake("LUNAFOLD_TEST_HOOKS=0", "LUNAFOLD_AWAKE=all"), nil},
		"a test that wakes none":   {awake(hooks), nil},
		"an empty list":            {awake(hooks, "LUNAFOLD_AWAKE="), nil},
		"a name that nobody knows": {awake(hooks, "LUNAFOLD_AWAKE=Power,power stop"), nil},
		"two names":                {awake(hooks, "LUNAFOLD_AWAKE=ports,power"), []string{"power", "ports"}},
		"all":                      {awake(hooks, "LUNAFOLD_AWAKE=all"), all},
		"sessions by name":         {awake(hooks, "LUNAFOLD_AWAKE=sessions"), nil},
		"sessions by their own":    {awake(hooks, "LUNAFOLD_SESSIONS=on"), []string{"sessions"}},
		"sessions, and no test":    {awake("LUNAFOLD_SESSIONS=on"), nil},
		"the first entry counts":   {awake(hooks, "LUNAFOLD_AWAKE=", "LUNAFOLD_AWAKE=all"), nil},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: %v is awake, want %v", name, c.got, c.want)
		}
	}
	for _, f := range Features {
		if !(Sleeping(nil)).Awake(f) {
			t.Errorf("%s sleeps in the zero value", f)
		}
	}
}

func TestSleepingRefusal(t *testing.T) {
	s := SleepingIn(nil)
	for _, m := range []string{TypeMachinePower, TypeDevicePoweroff, TypeForwardsChanged, TypeLeaseRevoke, TypeSessionCreate} {
		if err := s.Refuses(m); err == nil || err.Code != CodeNotSupported || err.Message != NotInThisVersion || err.Details["reason"] != ReasonNotInThisVersion {
			t.Errorf("%s: %v", m, err)
		}
		if err := (Sleeping(nil)).Refuses(m); err != nil {
			t.Errorf("%s, awake: %v", m, err)
		}
	}
	for _, m := range []string{TypeSyncHead, TypeJobStart, TypeJobStop, TypeValuesChanged, TypeFolderKept, TypeSettingsChanged, "future.thing"} {
		if err := s.Refuses(m); err != nil {
			t.Errorf("%s is in this version: %v", m, err)
		}
	}
	caps := []Capability{CapabilityTUIHooks, CapabilityValues, CapabilityPower, CapabilityJobs, CapabilityForwards, CapabilityJobStart, CapabilityKeepHere}
	if got, want := s.Capabilities(caps), []Capability{CapabilityValues, CapabilityJobs, CapabilityJobStart, CapabilityKeepHere}; !slices.Equal(got, want) {
		t.Errorf("capabilities %v, want %v", got, want)
	}
	if got := (Sleeping(nil)).Capabilities(caps); !slices.Equal(got, caps) {
		t.Errorf("awake: capabilities %v, want %v", got, caps)
	}
}
