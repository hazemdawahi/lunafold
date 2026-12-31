package contract

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
)

// What machines sign about files besides the changes themselves (state.md §18.7, §18.10, files-api.md §8.10).

// HeldDeletesText is what the owner says yes to when many deletes wait on this computer: purpose "deletes", and it never leaves
// the computer.
type HeldDeletesText struct {
	SpaceID string `json:"spaceId"`
	Count   int64  `json:"count"` // the files among them
	// SHA256 is that of the lines "<K> <path>" and a line feed, in the byte order of the paths.
	SHA256 string `json:"sha256"`
}

// HeldDeletes are the deletes of one space that wait on this device for its owner (GET /v1/sync/deletes of the control socket,
// config.md §3): the text that he says yes to, the folder that all of the files are in, "" for more than one, and some of the paths.
type HeldDeletes struct {
	Text  HeldDeletesText `json:"text"`
	Place string          `json:"place"`
	// Folders are the first two folders right in the space that have some, and FolderCount says of how many: without a Place.
	Folders     []string `json:"folders,omitempty"`
	FolderCount int64    `json:"folderCount,omitempty"`
	Paths       []string `json:"paths"`
}

// HeldDeletesResponse has one for each space where some wait.
type HeldDeletesResponse struct {
	Deletes []HeldDeletes `json:"deletes"`
}

// HeldDeletesAnswer is the owner's: Yes, signed for exactly those that wait, or nil: bring them back.
type HeldDeletesAnswer struct {
	SpaceID string  `json:"spaceId"`
	Yes     *Signed `json:"yes,omitempty"`
}

// HeldDeletesDone says how many files the answer was about.
type HeldDeletesDone struct {
	Files int64 `json:"files"`
}

// DeletesHolder is a Syncer that keeps many deletes back until its owner answered (state.md §18.7).
type DeletesHolder interface {
	HeldDeletes(ctx context.Context) ([]HeldDeletes, error)
	// ConfirmDeletes takes the owner's yes of this computer, and RejectDeletes brings the files back.
	ConfirmDeletes(ctx context.Context, ns string, yes Signed) error
	RejectDeletes(ctx context.Context, ns string) (files int64, err error)
}

// ChangeReader is a Syncer that can read what the hub has without the pieces: what checks out counts here from then on, also when
// its machine leaves the list (state.md §18.8, 1). An error: not all of it was read.
type ChangeReader interface {
	ReadChanges(ctx context.Context, ns string) error
}

// Seer is a Syncer that keeps a file which a change took from the folder until the person has seen the line about it (state.md §18.5).
type Seer interface {
	Seen()
}

// Comparer is a Syncer that answers another machine's question which stamps it knows (state.md §18.10).
type Comparer interface {
	CompareAnswer(q CompareRequest) (Signed, error)
}

// ListsFollower is a Syncer that goes by the signed list of machines: ListsChanged says that there is a newer one.
type ListsFollower interface{ ListsChanged() }

// BringBackFile is the request of `lunafold sync reject` on a server, where home is that of its commands: an empty file, gone once
// the runner, which looks every bringBackLookMs, has brought back what waited.
func BringBackFile(home string) string { return filepath.Join(home, ".lunafold", "bring-back") }

// RecoveredFile says that the person took over what lies in the cloud copy (trust.md §16.4): it has the hash of the first list of the
// new chain, and `--recover` writes it before that list. stateDir is SyncDeps.StateDir.
func RecoveredFile(stateDir string) string { return filepath.Join(stateDir, "recovered") }

// OfCompare says that an answer belongs to the question of state.md §18.10. The answer has no job.
const OfCompare = "compare"

// CompareRequest asks another machine which stamps it knows (POST /v1/devices/{deviceId}/compare).
type CompareRequest struct {
	SpaceID string `json:"spaceId"`
	Ask     string `json:"ask"`             // 16 random bytes, base64url
	After   string `json:"after,omitempty"` // a path: go on behind it
}

// StateCompareMsg passes another machine's question on to this device. The ack has a SignedAnswer.
type StateCompareMsg struct {
	Envelope
	CompareRequest
}

// CompareAnswer is the text of the answer, purpose "answer". It repeats the question, so that nobody can hand it out as the
// answer to another one.
type CompareAnswer struct {
	Ask     string        `json:"ask"`
	Of      string        `json:"of"` // OfCompare
	SpaceID string        `json:"spaceId"`
	After   string        `json:"after"`
	At      int64         `json:"at"` // the clock of the machine that answers
	Result  CompareResult `json:"result"`
}

// CompareResult is the result in the answer: the paths behind After that the machine has a stamp of, in byte order.
type CompareResult struct {
	Lines []CompareLine `json:"lines"`
	More  bool          `json:"more"`
}

// CompareLine is [path, stamp], and [path, stamp, "gone"] for a delete.
type CompareLine struct {
	Path  string
	Stamp int64
	Gone  bool
}

func (l CompareLine) MarshalJSON() ([]byte, error) {
	if l.Gone {
		return json.Marshal([]any{l.Path, l.Stamp, ChangeGone})
	}
	return json.Marshal([]any{l.Path, l.Stamp})
}

func (l *CompareLine) UnmarshalJSON(b []byte) error {
	var parts []json.RawMessage
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}
	bad := errors.New("a line of a comparison is [path, stamp] or [path, stamp, \"gone\"]")
	if len(parts) != 2 && len(parts) != 3 {
		return bad
	}
	var gone SignedChangeKind
	if json.Unmarshal(parts[0], &l.Path) != nil || json.Unmarshal(parts[1], &l.Stamp) != nil || l.Stamp < 1 ||
		len(parts) == 3 && (json.Unmarshal(parts[2], &gone) != nil || gone != ChangeGone) {
		return bad
	}
	l.Gone = gone == ChangeGone
	return nil
}
