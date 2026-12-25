package netcost

import (
	"slices"
	"testing"
)

// Each change is told once, in order, and only to those who still want to hear.
func TestChanges(t *testing.T) {
	before := Costly()
	t.Cleanup(func() { says(before) })
	says(false)
	var a, b []bool
	stopA := OnChange(func(now bool) {
		if Costly() != now {
			t.Errorf("told %v, and Costly says %v", now, !now)
		}
		a = append(a, now)
	})
	stopB := OnChange(func(now bool) { b = append(b, now) })
	for _, now := range []bool{false, true, true, false} {
		says(now)
	}
	stopA()
	says(true)
	stopB()
	says(false)
	if !slices.Equal(a, []bool{true, false}) || !slices.Equal(b, []bool{true, false, true}) {
		t.Errorf("heard %v and %v", a, b)
	}
}
