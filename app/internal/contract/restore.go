package contract

import (
	"context"
	"time"
)

// RestoreState is how far a computer that joined is (state.md §13.8).
type RestoreState string

const (
	RestoreComing     RestoreState = "coming"
	RestoreGoOn       RestoreState = "go_on"      // the owner can go on now
	RestoreWorkHere   RestoreState = "work_here"  // his work is here
	RestoreEverything RestoreState = "everything" // everything is back
)

// RestoreCount is how many are here, of how many, and the bytes still to come.
type RestoreCount struct {
	Here  int64 `json:"here"`
	All   int64 `json:"all"`
	Bytes int64 `json:"bytes"`
}

// RestoreLast is the session to go on with: the newest one that can come. Here: what it needs to go on is on the disk.
type RestoreLast struct {
	SessionID string `json:"sessionId"`
	Here      bool   `json:"here,omitempty"`
}

// RestoreReport is what is back on a computer that joined (stream.md §7.6). It has no counts until the router's lists
// were read.
type RestoreReport struct {
	State    RestoreState  `json:"state"`
	Projects *RestoreCount `json:"projects,omitempty"`
	// Sessions are those that do not run on another machine.
	Sessions *RestoreCount `json:"sessions,omitempty"`
	Setup    *RestoreCount `json:"setup,omitempty"`
	Tools    *RestoreCount `json:"tools,omitempty"`
	// Ready are the projects in use whose tools and packages are here (environment.md §11.6).
	Ready *RestoreCount `json:"ready,omitempty"`
	// RestBytes are subagent files still to come. LeftMs is the time until everything is back, nil without a steady speed.
	RestBytes *int64       `json:"restBytes,omitempty"`
	LeftMs    *int64       `json:"leftMs,omitempty"`
	Last      *RestoreLast `json:"last,omitempty"`
	// Cannot: something stays away, which `lunafold back` names.
	Cannot bool `json:"cannot,omitempty"`
}

// ProjectRestore is one project of a space on this computer, counted from the router's index.
type ProjectRestore struct {
	SpaceID string
	Path    string // the project's folder in the space; "" for the files outside every project
	Files   int64  // files that are stored and that this computer takes
	Here    int64  // those of them on this disk
	Left    int64  // bytes of the others
	Used    int64  // ms: the newest change of a file in it
	// Refused are the files and folders of the whole space that this disk can never hold (state.md §8.1). They are in no count,
	// and only the project "" has them.
	Refused []string
}

// RestoreTeller is implemented by a Syncer that counts what is back. listed is false until the index of every space was
// read. A file that waits for the owner's review counts as here.
type RestoreTeller interface {
	RestoreProjects() (projects []ProjectRestore, listed bool)
}

// DeviceLister is implemented by a Storage that can ask the router for its devices, the revoked ones included.
type DeviceLister interface {
	Devices(ctx context.Context) ([]Device, error)
}

// SessionSweeper is implemented by an adapter whose agent deletes conversations by their age (state.md §13.3).
type SessionSweeper interface {
	// KeepsFor is the age at which the agent on this device deletes a conversation; 0: never.
	KeepsFor(ctx context.Context) (time.Duration, error)
}

// ToolListsDir holds the tool lists of the other computers on a device, one <deviceId>.json each, below ~/.lunafold
// (state.md §13.2).
const ToolListsDir = "tooling/devices"
