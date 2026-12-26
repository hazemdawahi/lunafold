package node

import (
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Pause stops everything that a space sends and takes, its big files too, until that time (zero: no end) or Resume. The router
// hears it with the next status.
func (n *Node) Pause(spaceID, reason string, until time.Time) {
	n.Syncer.Pause(spaceID, reason, until)
	n.followPause(spaceID)
	n.Engine.RefreshStatus()
}

// Resume undoes Pause.
func (n *Node) Resume(spaceID string) {
	n.Syncer.Resume(spaceID)
	n.followPause(spaceID)
	n.Engine.RefreshStatus()
}

// followPause has the big files of a space do as the file sync does: that keeps the owner's pause over a restart and ends it at
// its time (D-681).
func (n *Node) followPause(spaceID string) {
	switch big := n.cfg.Data; {
	case big == nil:
	case n.Syncer.Paused(spaceID) == string(contract.SyncPauseUser):
		big.Pause(spaceID)
	default:
		big.Resume(spaceID)
	}
}

// movingBig is how many big files of a space go out and come in now, for the status of this device.
func (n *Node) movingBig(spaceID string) (up, down int) {
	if big := n.cfg.Data; big != nil && n.Syncer.Paused(spaceID) == "" {
		up, down = big.Moving(spaceID)
	}
	return up, down
}
