package contract

// What another device has and this one does not, although nothing of it is on its way: mostly a name that this system can never
// hold. It holds up no command, and each one that starts here says it first (jobs.md §13.4).

// NotHere is one such file or folder. Of a folder with such a name only the folder is named.
type NotHere struct {
	Path string // space path
	// Rule is that of its unsafe_path warning, such as windows_reserved, name_collision or symlink_unsupported; "": a folder above it
	// is a link here. RuleReview: it waits for the owner's word on this computer.
	Rule string
	// Link is the space path of that link, with Rule "".
	Link string
}

// RuleReview is the Rule of a change that waits for `lunafold review` (state.md §10.4).
const RuleReview = "review"

// SyncerNotHere is implemented by a Syncer that knows them. It is asked for by a type assertion.
type SyncerNotHere interface {
	// NotHereIn are those at, below or above folder, sorted by path. None of them is one of RefusedIn.
	NotHereIn(ns, folder string) []NotHere
}

// SyncerWaiting is implemented by a Syncer that knows all that SyncerHold.WaitsIn names only the first of.
type SyncerWaiting interface {
	// WaitingIn are the names that wait for a command in the project around folder, sorted. An index of git's is not named.
	WaitingIn(ns, folder string) []string
}
