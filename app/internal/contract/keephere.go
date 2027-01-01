package contract

// A project that is kept on one computer only (contracts/keep-here.md). A kept folder counts as outside the linked folder,
// for everything: whoever has a LocalSpace or a PathProfile asks it, and nobody has a second rule.

// KeepState is how far the click is, for a folder and for a path in it.
type KeepState string

const (
	KeepNone     KeepState = ""         // it syncs
	KeepStopping KeepState = "stopping" // nothing goes up, what is missing here still comes
	KeepKept     KeepState = "kept"     // nothing goes up and nothing comes down
	KeepRefused  KeepState = "refused"  // only in a KeepAnswer: nothing changed
)

// KeepReason is why a folder cannot be closed now.
type KeepReason string

const (
	KeepReasonSession KeepReason = "session" // a session works in it on another device
	KeepReasonCommand KeepReason = "command" // a command that Lunafold started there still runs
	KeepReasonResults KeepReason = "results" // its results are not home yet
	KeepReasonReview  KeepReason = "review"  // a change in it waits for the owner on this computer
)

// KeptWork is a folder that a line of a session names, and when its newest line there was written.
type KeptWork struct {
	SpaceID, Root, Rel string
	At                 int64
}

// KeptFolders are the folders of this device that are kept on one computer; *keephere.Store is the one that does it. It is an
// interface and no func: layouts are compared with reflect.DeepEqual, and a func equals nothing. Root is the folder of the
// space on this disk, rel a slash-separated path in it.
type KeptFolders interface {
	// Outside says whether rel is a kept folder or lies in one, in any state.
	Outside(spaceID, root, rel string) bool
	// Look is Outside for one pass, with the state: it asks the disk for each folder at most once. dir: rel is a folder.
	Look(spaceID, root string) func(rel string, dir bool) KeepState
	// Private is rule 2 of keep-here.md §2: a line of the session was written in a kept folder since the click. A yes for a
	// folder that is kept stays, whatever the session does next.
	Private(sessionID string, worked []KeptWork) bool
}

// Outside says whether a path of the space counts as outside it since its folder is kept on one computer.
func (s LocalSpace) Outside(rel string) bool {
	return s.Kept != nil && s.Kept.Outside(s.SpaceID, s.Path, rel)
}

// Look is KeptFolders.Look of this space.
func (s LocalSpace) Look() func(rel string, dir bool) KeepState {
	if s.Kept == nil {
		return func(string, bool) KeepState { return KeepNone }
	}
	return s.Kept.Look(s.SpaceID, s.Path)
}

// Outside is LocalSpace.Outside for a space of the profile.
func (p PathProfile) Outside(spaceID, rel string) bool {
	return p.Kept != nil && p.Kept.Outside(spaceID, p.Spaces[spaceID], rel)
}

// Lift is what Syncer.Lift is told about a rule that is to go (keep-here.md §7).
type Lift struct {
	Path    string // the folder on this disk, relative to the space
	HubPath string // the one that the router had closed; "" when it never had the folder
	Own     bool   // this very click opened the folder: what is gone here is its owner's delete
	// Opened is the folder at the router whose signature says that it syncs again (keep-here.md §10); "": the router never had it.
	Opened string
	// Theirs is when this device wrote the entry of another computer that kept the folder: only a later signature of a computer ends it.
	// 0: the owner said "Sync again" on this device, which signs that.
	Theirs int64
	// Accepted: an earlier try found that signature, and stopped. Accept writes that down before anything of the folder comes: from
	// then on the signature is this device's newest one there, and looks like one from before the folder was closed.
	Accepted bool
	Accept   func() error
	// Was are the other places of the folder since the click, without Path and HubPath. What is gone here below one of them
	// comes again and is never a delete, but in a worktree of the folder's repository that is there.
	Was []string
	// Still says whether another entry keeps the path all the same.
	Still func(rel string) bool
	// Drop takes the marks and the entry away. It is called once, after the comparison and before anything syncs.
	Drop func() error
}

// KeptFolder is a folder that the router has closed (files-api.md §6.2).
type KeptFolder struct {
	ID         string `json:"id"`
	SpaceID    string `json:"spaceId"`
	Path       string `json:"path"`
	Name       string `json:"name"` // the last part of Path
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Since      int64  `json:"since"` // when it was closed
}

// KeptList are all closed folders for this device; Rev only grows (keep-here.md §6).
type KeptList struct {
	Rev     int64        `json:"rev"`
	Folders []KeptFolder `json:"folders"`
}

// KeepRequest is PUT /v1/ns/{ns}/keep/{id}.
type KeepRequest struct {
	Path    string `json:"path"`
	SeenSeq int64  `json:"seenSeq"`
}

// KeepResponse answers a KeepRequest and DELETE of the same route.
type KeepResponse struct {
	Rev int64 `json:"rev"`
}

// KeepProjectRequest is POST /v1/projects/{projectId}/keep, from a page.
type KeepProjectRequest struct {
	DeviceID string `json:"deviceId"`
}

// KeepAnswer is this computer's word on a click (keep-here.md §4), for the control socket and for folder.keep.
type KeepAnswer struct {
	State KeepState `json:"state"`
	// Reason comes with refused, and with stopping when that is why it is not at its end.
	Reason     KeepReason `json:"reason,omitempty"`
	DeviceName string     `json:"deviceName,omitempty"` // the device of the reason
	HubCopy    bool       `json:"hubCopy,omitempty"`    // the router has something of the folder
	Others     bool       `json:"others,omitempty"`     // another device of the owner has the space
}

// ProjectPlace is where a project goes (keep-here.md §8).
type ProjectPlace string

const (
	PlaceAll       ProjectPlace = "all"       // to all computers
	PlaceComing    ProjectPlace = "coming"    // its first copy is not whole at the router
	PlaceHere      ProjectPlace = "here"      // nowhere: kept on this computer
	PlaceElsewhere ProjectPlace = "elsewhere" // nowhere: another computer keeps it
)

// LocalProject is a project in this computer's own list (config.md §3).
type LocalProject struct {
	SpaceID        string       `json:"spaceId"`
	Path           string       `json:"path"`
	Name           string       `json:"name"`
	Place          ProjectPlace `json:"place"`
	LastActivityAt *int64       `json:"lastActivityAt"`
	Servers        []string     `json:"servers,omitempty"`    // with PlaceAll
	DeviceName     string       `json:"deviceName,omitempty"` // with PlaceElsewhere: the computer that keeps it
	Stopping       bool         `json:"stopping,omitempty"`   // the click is not at its end
	Reason         KeepReason   `json:"reason,omitempty"`
	ReasonDevice   string       `json:"reasonDevice,omitempty"`
	HubCopy        bool         `json:"hubCopy,omitempty"`
	SameName       bool         `json:"sameName,omitempty"` // another computer syncs a project of this path
	Missing        bool         `json:"missing,omitempty"`  // its folder is not on this disk
}

// LocalProjects is GET /v1/projects of the control socket.
type LocalProjects struct {
	Projects []LocalProject `json:"projects"`
}

// LocalProjectRequest is POST /v1/projects/keep and /v1/projects/sync-again of the control socket.
type LocalProjectRequest struct {
	SpaceID string  `json:"spaceId"`
	Path    string  `json:"path"`
	Yes     *Signed `json:"yes,omitempty"` // of sync-again: the owner's, purpose "here"
}

// FolderProject is a project of a folder that setup may link.
type FolderProject struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	LastUsedAt *int64 `json:"lastUsedAt"`
}

// FolderProjects is what `lunafold first-look --projects` prints; More counts those that are not in the list.
type FolderProjects struct {
	Projects []FolderProject `json:"projects"`
	More     int             `json:"more"`
	Complete bool            `json:"complete,omitempty"` // the look at the folder came to its end
}
