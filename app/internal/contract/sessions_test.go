package contract

import "testing"

// Exactly "on" turns sessions of our own on, and the first entry counts (config.md §3, D-1080).
func TestSessionsOn(t *testing.T) {
	for _, tc := range []struct {
		environ []string
		on      bool
	}{
		{nil, false},
		{[]string{"PATH=/bin", "LUNAFOLD_SESSIONS=on"}, true},
		{[]string{"LUNAFOLD_SESSIONS=on", "LUNAFOLD_SESSIONS=off"}, true},
		{[]string{"LUNAFOLD_SESSIONS=off", "LUNAFOLD_SESSIONS=on"}, false},
		{[]string{"LUNAFOLD_SESSIONS="}, false},
		{[]string{"LUNAFOLD_SESSIONS"}, false},
		{[]string{"LUNAFOLD_SESSIONS=ON"}, false},
		{[]string{"LUNAFOLD_SESSIONS= on"}, false},
		{[]string{"LUNAFOLD_SESSIONS=true"}, false},
		{[]string{"LUNAFOLD_SESSIONS=1"}, false},
		{[]string{"LUNAFOLD_SESSIONS_X=on"}, false},
	} {
		if got := SessionsOn(tc.environ); got != tc.on {
			t.Errorf("%q: %v", tc.environ, got)
		}
	}
}
