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
