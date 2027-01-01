package contract

// HereKind is one thing that the owner may allow on this computer alone (trust.md §5.1).
type HereKind string

const (
	HereReview    HereKind = "review"       // a change that waits here, since something on this computer acts on the file (state.md §10.4)
	HereSyncAgain HereKind = "sync-again"   // a private project goes to all machines (keep-here.md §7)
	HereJobsOn    HereKind = "jobs-on"      // other computers may start commands here (config.md §1, runJobs)
	HereSecret    HereKind = "allow-secret" // files that look like secrets go to the hub (config.md §1, neverSyncOverrides)
	HereOpenPage  HereKind = "open-page"    // a browser that is not signed in makes a passkey for the page of the hub (auth.md §13.1)
	HereChanges   HereKind = "take-changes" // many changes of a server, which the hub holds, go to all machines (state.md §9)
	HereValues    HereKind = "bring-values" // the .env values come to a computer that others can read (values.md §12.4)
)

// HereAsk names the thing: the body of POST /v1/here and /v1/here/no of the control socket (config.md §3).
type HereAsk struct {
	Kind    HereKind `json:"kind"`
	SpaceID string   `json:"spaceId,omitempty"`
	Path    string   `json:"path,omitempty"`    // of a review the file, of sync-again the project
	Pattern string   `json:"pattern,omitempty"` // of allow-secret: one line as in a .gitignore
}

// HereText is what the owner says yes to: purpose "here", for exactly this one thing, and it never leaves the computer. Lunafold's
// program makes it.
type HereText struct {
	HereAsk
	From string `json:"from,omitempty"` // of a review who wrote it, of sync-again the other computer that keeps the project, of take-changes the server
	// Count is the number of files, of take-changes.
	Count int64 `json:"count,omitempty"`
	// Of a review the change that waits. A file from before --recover has neither: nobody signed it.
	ContentID string `json:"contentId,omitempty"`
	Stamp     int64  `json:"stamp,omitempty"`
	Gone      bool   `json:"gone,omitempty"` // the change deletes the file, or the files
	// Nonce is 16 random bytes, base64url. The program that gave them out takes them once, so an older yes says nothing.
	Nonce string `json:"nonce"`
}

// HereQuestion is the answer to POST /v1/here: the text exactly as it has to be signed.
type HereQuestion struct {
	Text string `json:"text"`
}

// HereWaits is GET /v1/here: the questions that somebody asked and nobody answered, the oldest first.
type HereWaits struct {
	Waits []HereText `json:"waits"`
}

// RuleNeedsYes is the rule in a forbidden error of the control socket: only the person can allow this.
const RuleNeedsYes = "needs_yes"
