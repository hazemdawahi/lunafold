package contract

import "testing"

// Exactly "on" turns sessions of our own on, only with the test hooks, and the first entry counts (config.md §3, D-1080).
func TestSessionsOn(t *testing.T) {
	for _, tc := range []struct {
		environ []string
		on      bool
	}{
		{nil, false},
		{[]string{"PATH=/bin", "LUNAFOLD_SESSIONS=on"}, false}, // no person and no project wakes them by a setting
		{[]string{"LUNAFOLD_TEST_HOOKS=0", "LUNAFOLD_SESSIONS=on"}, false},
		{[]string{"PATH=/bin", "LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=on"}, true},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=on", "LUNAFOLD_SESSIONS=off"}, true},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=off", "LUNAFOLD_SESSIONS=on"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS="}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=ON"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS= on"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=true"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=1"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS_X=on"}, false},
	} {
		if got := SessionsOn(tc.environ); got != tc.on {
			t.Errorf("%q: %v", tc.environ, got)
		}
	}
}

func TestBigFilesOn(t *testing.T) {
	for _, c := range []struct {
		environ []string
		want    bool
	}{
		{nil, false},
		{[]string{"LUNAFOLD_BIG_FILES=on"}, false}, // no person wakes it by a setting
		{[]string{"LUNAFOLD_TEST_HOOKS=1"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_BIG_FILES=on"}, true},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_BIG_FILES=1"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_BIG_FILES=ON"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=true", "LUNAFOLD_BIG_FILES=on"}, false},
	} {
		if got := BigFilesOn(c.environ); got != c.want {
			t.Errorf("%q: %v", c.environ, got)
		}
	}
}
