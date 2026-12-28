package claude

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A terminal in a folder that is kept on one computer works as if Lunafold were not there (keep-here.md §2).

// private: the session stays on this computer. cwd is the folder that a hook named, which the transcript may not have yet.
func (h *HookHandler) private(ctx context.Context, sid, cwd string) bool {
	p := h.d.Profile()
	if p.Kept == nil {
		return false
	}
	if cwd != "" && agentstate.Private(p, contract.LocalSession{SessionID: sid, CwdAbs: cwd}) {
		return true
	}
	ls, err := h.d.Adapter.LocalSession(ctx, sid)
	if contract.IsCode(err, contract.CodeNotFound) {
		return false // nothing is written yet
	}
	return err != nil || agentstate.Private(p, ls)
}

// leave forgets the terminals of a private session. A lease that a reply holds when its folder is closed goes back at once.
func (h *HookHandler) leave(sid string) {
	h.resolveAsks(sid)
	h.d.Adapter.SetAttachment(sid, nil)
	epoch := h.epochNow(sid)
	h.mu.Lock()
	delete(h.sessions, sid)
	if ts := h.typed[sid]; ts != nil {
		clear(ts.terminals)
		h.forgetTypedLocked(sid, ts)
	}
	h.mu.Unlock()
	if epoch > 0 {
		h.release(sid, epoch)
	}
}
