package agentstate

import "context"

// SplitOff is splitOff.
func (s *Sync) SplitOff(ctx context.Context, sid, path string, copied, own []byte) (bool, error) {
	return s.splitOff(ctx, sid, path, copied, own)
}
