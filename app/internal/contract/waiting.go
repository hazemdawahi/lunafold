package contract

// WaitingKind is what a question that waits is about (trust.md §12).
type WaitingKind string

const (
	WaitsJoin    WaitingKind = "join"    // a computer wants to join; ID is that of its request
	WaitsValues  WaitingKind = "values"  // a job that this computer started waits for .env values; ID is that of the job
	WaitsDeletes WaitingKind = "deletes" // many deletes that this computer holds back; ID is that of the space
	WaitsAgain   WaitingKind = "again"   // a machine that was removed here is on the newest list all the same; ID is the machine's
	WaitsHere    WaitingKind = "here"    // something for this computer alone (trust.md §2.2)
	WaitsNews    WaitingKind = "news"    // what another computer changed in the list, and nobody saw it here yet: no question
)

// WaitingYes is one thing that waits for the person at this computer. The daemon makes it here, from its own list, its own files
// and its own starts. `lunafold yes` asks.
type WaitingYes struct {
	Kind  WaitingKind `json:"kind"`
	ID    string      `json:"id,omitempty"`
	Since int64       `json:"since"` // when this computer heard of it
	Text  string      `json:"text"`  // whole sentences, without a command that answers it
}
