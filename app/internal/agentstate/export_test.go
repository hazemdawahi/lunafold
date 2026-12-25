package agentstate

import "testing"

// TraceDisk calls f at each step of diskTrace until the test ends.
func TraceDisk(t *testing.T, f func(op, path string)) {
	diskTrace = f
	t.Cleanup(func() { diskTrace = nil })
}

// NoSpread takes this device's own part of the time after a used-up day away, so that tests know the second.
func (s *Sync) NoSpread() { s.spread = 0 }

// DevRewrite is devRewrite.
func (s *Sync) DevRewrite(dp string, data []byte, cause error) error {
	return s.devRewrite(dp, data, cause)
}

// OlderDayMax sets how much of its older sessions this device sends a day.
func (s *Sync) OlderDayMax(n int64) { s.older.dayMax = n }

// ShowDisk makes diskRoom say free and whole until the test ends.
func ShowDisk(t *testing.T, free, whole int64) {
	before := diskRoom
	diskRoom = func(string) (int64, int64, error) { return free, whole, nil }
	t.Cleanup(func() { diskRoom = before })
}
