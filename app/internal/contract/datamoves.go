package contract

import (
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Big files between devices (data-moves.md, contracts/schema/data-moves.json): what a device and the router tell each other,
// and what the page gets.

// The messages of data-moves.md §3 and §7.
const (
	DataMsgSay         = "data.say"
	DataMsgHold        = "data.hold"
	DataMsgReport      = "data.report"
	DataMsgMoved       = "data.moved"
	DataMsgChanged     = "data.changed"
	DataMsgTransfer    = "data.transfer"
	DataMsgCancel      = "data.cancel"
	DataMsgOnly        = "data.only"
	DataMsgViewChanged = "data.view_changed"
)

// DataStoppedDatabasesTravel: whether the folder of a stopped database below an ignored data folder is data as any other, and
// travels (data-moves.md §11). The one switch for it.
const DataStoppedDatabasesTravel = false

// Why a file of a data folder stays on its device, as the warning invalid_name says it, beside the rules for names.
const (
	DataLeftDatabase     = "database"      // the folder of a stopped database
	DataLeftDatabaseOpen = "database_open" // changes of it are still in a file beside it (DatabasePart)
	DataLeftUnreadable   = "unreadable"
)

// DatabaseHeader is how every SQLite database begins (https://www.sqlite.org/fileformat2.html).
const DatabaseHeader = "SQLite format 3\x00"

// IsDatabase reports whether the file that r reads from its start is a SQLite database. It reads those 16 bytes.
func IsDatabase(r io.Reader) bool {
	head := make([]byte, len(DatabaseHeader))
	_, err := io.ReadFull(r, head)
	return err == nil && string(head) == DatabaseHeader
}

// databaseParts are what SQLite adds to the name of a database for the files that are a part of it (https://sqlite.org/tempfiles.html).
var databaseParts = []string{"-wal", "-journal", "-shm"}

// DatabasePart returns the database that the file at p is a part of, by its name. It is one only while a file db is beside it.
func DatabasePart(p string) (db string, ok bool) {
	for _, end := range databaseParts {
		if db, ok = strings.CutSuffix(p, end); ok && db != "" && !strings.HasSuffix(db, "/") {
			return db, true
		}
	}
	return "", false
}

// DatabaseParts are the files that can be a part of a database at p. The first two hold changes that the database itself lacks
// while they are not empty; the last one can always be made again.
func DatabaseParts(p string) (changes []string, rest string) {
	return []string{p + databaseParts[0], p + databaseParts[1]}, p + databaseParts[2]
}

// IsDatabaseFolder reports whether a folder with these names in it is the data folder of a database: PostgreSQL, MySQL or
// MariaDB, MongoDB, Redis. A dump.rdb alone is none: Redis renames it into place whole.
func IsDatabaseFolder(names []string) bool {
	has := func(name string) bool { return slices.Contains(names, name) }
	return has("PG_VERSION") && has("base") || has("ibdata1") || has("WiredTiger") || has("appendonlydir")
}

// ---------------------------------------------------------------------------------------------
// From a device
// ---------------------------------------------------------------------------------------------

// DataSay is data.say: at most dataSayMax changes, in the order in which they happened.
type DataSay struct {
	Changes []DataChange `json:"changes"`
}

// DataSaid is its answer: one for each change, in the same order.
type DataSaid struct {
	Answers []DataAnswer `json:"answers"`
}

// DataAnswer is the answer to one change (data-moves.md §3.2).
type DataAnswer struct {
	// Set is the record after the change, also with an error; nil when there is none.
	Set *DataSet `json:"set,omitzero"`
	// Held: the change waits for the owner under this id. It is not done, and the device says it again after each look.
	Held string `json:"held,omitempty"`
	// Rejected: the owner said no. The device brings its copy of Set back.
	Rejected bool `json:"rejected,omitempty"`
	// Older, with conflict: the file here is an older version of the same file. The current one takes its place, and no
	// conflict copy is made (data-moves.md §4.5).
	Older bool             `json:"older,omitempty"`
	Error *DataAnswerError `json:"error,omitzero"`
	// Waits is DataWhyNoPath or "": nothing was done, and the file stays where it is, since no device that has it or wants it
	// could fetch this version. The device says it again later (data-moves.md §4.4).
	Waits DataWhy `json:"waits,omitempty"`
}

// DataAnswerError says why a change was refused.
type DataAnswerError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

// DataHeldVersion is a data set that a device has in place.
type DataHeldVersion struct {
	Path    string `json:"path"`
	Version int64  `json:"version"`
	// ManifestID says which bytes: the router can have given the number twice, once before its storage went back to an older state.
	ManifestID string `json:"manifestId"`
}

// DataHold is data.hold (data-moves.md §3.3): what a device holds in a space, or a page of it.
type DataHold struct {
	SpaceID string `json:"spaceId"`
	Count   int64  `json:"count"`
	// Digest is DataHoldDigest of all of them.
	Digest string            `json:"digest"`
	Held   []DataHeldVersion `json:"held,omitzero"`
	// After is the path behind which the page begins; "": at the first.
	After string `json:"after,omitempty"`
	Last  bool   `json:"last,omitempty"`
}

// DataHoldResult is its answer.
type DataHoldResult struct {
	// More: the router wants the pages, or the next one.
	More bool `json:"more"`
	// Unknown are paths of the page that the device says again as a put, with the version that it holds as base.
	Unknown []string `json:"unknown,omitzero"`
}

// DataHoldDigest is the digest of DataHold. held are in the byte order of their paths.
func DataHoldDigest(held []DataHeldVersion) string {
	var b strings.Builder
	for _, h := range held {
		b.WriteString(strconv.FormatInt(h.Version, 10) + " " + h.ManifestID + " " + h.Path + "\n")
	}
	return SHA256Hex([]byte(b.String()))
}

// DataDisk is the room of a disk with spaces on it (data.md §5.5), in bytes.
type DataDisk struct {
	SpaceIDs []string `json:"spaceIds"`
	Free     int64    `json:"free"`
	Total    int64    `json:"total"`
	Reserve  int64    `json:"reserve"`
	Promised int64    `json:"promised"`
	Trash    int64    `json:"trash"`
	// Yields is the part of Trash at most that gives way when a version needs the room (data.md §5.6).
	Yields int64 `json:"yields"`
}

// DataReach is a machine that a laptop has a key for. OwnNetwork: no provider counts the bytes between them.
type DataReach struct {
	DeviceID   string `json:"deviceId"`
	OwnNetwork bool   `json:"ownNetwork"`
}

// DataProject is a project's folder; Root is "" for the space itself.
type DataProject struct {
	SpaceID string `json:"spaceId"`
	Root    string `json:"root"`
}

// DataReport is data.report (data-moves.md §3.4). No list is nil.
type DataReport struct {
	Disks []DataDisk  `json:"disks"`
	Reach []DataReach `json:"reach"`
	// Busy are the projects where something works now.
	Busy   []DataProject `json:"busy"`
	Costly bool          `json:"costly"`
	// Transfers are all that this process knows: one that it took and that is not here has ended.
	Transfers []string `json:"transfers"`
	// Paused are the workspaces that the owner paused on this device: it takes no order there, and sorted.
	Paused []string `json:"paused,omitempty"`
	// NoReach: no server can fetch from this computer, whatever its owner does (a Windows PC).
	NoReach bool `json:"noReach,omitempty"`
}

// DataMoveState is how a transfer goes.
type DataMoveState string

const (
	DataMoving DataMoveState = "moving"
	DataWhole  DataMoveState = "whole"  // every byte is here and checked
	DataPlaced DataMoveState = "placed" // in place: over
	DataFailed DataMoveState = "failed" // over
	DataLater  DataMoveState = "later"  // whole, and a program uses the copy that it replaces
)

// DataMoved is data.moved (data-moves.md §3.5). Only the receiver says moving, whole, placed and later.
type DataMoved struct {
	TransferID string        `json:"transferId"`
	State      DataMoveState `json:"state"`
	// Pieces and Bytes came over the line for this transfer; Left is still to come.
	Pieces int64     `json:"pieces"`
	Bytes  int64     `json:"bytes"`
	Left   int64     `json:"left"`
	Code   ErrorCode `json:"code,omitempty"` // failed and later
}

// ---------------------------------------------------------------------------------------------
// From the router
// ---------------------------------------------------------------------------------------------

// DataChanged is data.changed: deletes and moves that this device's copies have not followed, at most dataSayMax.
type DataChanged struct {
	Sets []DataNews `json:"sets"`
}

// DataNews is a record; From is where this device's copy of a moved data set is.
type DataNews struct {
	Set  DataSet `json:"set"`
	From string  `json:"from,omitempty"`
}

// DataTransferOrder is data.transfer. Never log it: Transfer has the secret.
type DataTransferOrder struct {
	Transfer DataTransfer `json:"transfer"`
	// Background: nobody waits for it.
	Background bool `json:"background"`
	// Asked: the owner asked for it, so it goes on where the laptop's network costs money.
	Asked bool `json:"asked,omitempty"`
	// Relay: between two computers, through the router's tunnel (data-moves.md §5.8).
	Relay    bool          `json:"relay,omitempty"`
	Together *DataTogether `json:"together,omitzero"`
}

// DataTogether is the folder that a data set appears with (data-moves.md §6): ID is DataTogetherID, Count the number of data
// sets that belong to it.
type DataTogether struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Count int64  `json:"count"`
}

// DataTogetherID names the members of a folder that appears whole. sets are in the byte order of their paths.
func DataTogetherID(sets []DataSet) string {
	var b strings.Builder
	for _, s := range sets {
		b.WriteString(s.ManifestID + " " + s.Path + "\n")
	}
	return SHA256Hex([]byte(b.String()))
}

// DataTransferResult is the answer to data.transfer. Whole: the receiver has all of it already, so there is no transfer.
type DataTransferResult struct {
	Whole bool `json:"whole,omitempty"`
}

// DataCancel is data.cancel. What came stays.
type DataCancel struct {
	TransferID string `json:"transferId"`
}

// IsDeviceID reports whether id is the id of a device. On a laptop one names the folder with the key and the settings of ssh for a
// machine (data.md §6.2), so an id that came from the router is checked before it is used.
func IsDeviceID(id string) bool {
	ulid, ok := strings.CutPrefix(id, IDPrefixDevice)
	return ok && IsULID(ulid)
}

// DataFolderIn is the data folder of data.md §2.2 that the data set at a path belongs to: the outermost folder with a data name
// below the project's folder root, or the pack's own. "" for none.
func DataFolderIn(root string, s DataSet) string {
	rel := s.Path
	if root != "" {
		rel = strings.TrimPrefix(rel, root+"/")
	}
	at := strings.TrimSuffix(s.Path, rel)
	segs := strings.Split(rel, "/")
	if s.Kind == DataFileSet {
		segs = segs[:len(segs)-1]
	}
	for i, seg := range segs {
		if IsDataFolder(seg) {
			return at + path.Join(segs[:i+1]...)
		}
	}
	return ""
}

// ---------------------------------------------------------------------------------------------
// For the page
// ---------------------------------------------------------------------------------------------

// DataWhy says what a file that somebody wants waits for (data-moves.md §5.4). A reader takes one it does not know for none.
type DataWhy string

const (
	DataWhyAsleep     DataWhy = "asleep"
	DataWhyNoPath     DataWhy = "no_path"
	DataWhyNoRoom     DataWhy = "no_room"
	DataWhyInUse      DataWhy = "in_use"
	DataWhyCostly     DataWhy = "costly"
	DataWhyPaced      DataWhy = "paced"
	DataWhyMonthLimit DataWhy = "month_limit"
	DataWhyPaused     DataWhy = "paused"
	// DataWhyDay: the router's free day has no messages left to pass bytes on.
	DataWhyDay DataWhy = "day"
	// DataWhyRefused: the device that wants it cannot keep it there, for its name or a link in the way. Waiting changes nothing.
	DataWhyRefused DataWhy = "refused"
)

// DataComingState is moving or waits.
type DataComingState string

const (
	DataComes DataComingState = "moving"
	DataWaits DataComingState = "waits"
)

// DataComing is a device that wants a file and does not have its current version.
type DataComing struct {
	To    string          `json:"to"`
	State DataComingState `json:"state"`
	Left  int64           `json:"left"`
	// SecondsLeft is nil while nobody knows.
	SecondsLeft *int64  `json:"secondsLeft,omitzero"`
	Why         DataWhy `json:"why,omitempty"`
	// Device is where it comes from, or the device that sleeps.
	Device string `json:"device,omitempty"`
}

// DataLine is a big file, or an input folder, as the page shows it.
type DataLine struct {
	Path       string       `json:"path"`
	Size       int64        `json:"size"`
	On         []string     `json:"on"` // the devices with the current version
	Coming     []DataComing `json:"coming"`
	ConflictOf *ConflictOf  `json:"conflictOf,omitzero"`
	// WasOn is the name of the device that had the only copy, and was removed.
	WasOn string `json:"wasOn,omitempty"`
}

// DataView is the answer of GET /v1/data: at most dataViewMax lines, and More when there are others.
type DataView struct {
	SpaceID string     `json:"spaceId"`
	Lines   []DataLine `json:"lines"`
	More    bool       `json:"more,omitempty"`
	// Ways are the machines to which some laptop has a straight path, also one that sleeps.
	Ways []string `json:"ways,omitempty"`
}

// DataForgetRequest is the body of POST /v1/data/forget: it takes away the line of a file that no device has any more.
type DataForgetRequest struct {
	SpaceID string `json:"spaceId"`
	Path    string `json:"path"`
}

// DataOnly is the ack of data.only, and the answer of GET /v1/data/only: the files whose current version no other device has, the
// largest first, at most dataViewMax, and More when there are others (data-moves.md §7).
type DataOnly struct {
	Files []DataOnlyFile `json:"files"`
	More  bool           `json:"more,omitempty"`
}

// DataOnlyFile is one of them. Coming: it is on its way to another device, or starts at once. Else Why says what it waits for;
// without one nobody asked for it.
type DataOnlyFile struct {
	SpaceID string  `json:"spaceId"`
	Path    string  `json:"path"`
	Size    int64   `json:"size"`
	Coming  bool    `json:"coming,omitempty"`
	Why     DataWhy `json:"why,omitempty"`
	// Device is the one that it waits for.
	Device string `json:"device,omitempty"`
}

// DataBringRequest is the body of POST /v1/data/bring; the answer is the DataLine of the path.
type DataBringRequest struct {
	SpaceID  string `json:"spaceId"`
	Path     string `json:"path"`
	DeviceID string `json:"deviceId"`
}

// DataViewChanged is data.view_changed, to a page.
type DataViewChanged struct {
	SpaceID string `json:"spaceId"`
}

// ---------------------------------------------------------------------------------------------
// The stories (examples/data-moves/DataStories*.json)
// ---------------------------------------------------------------------------------------------

// DataStories are lists of steps with the records after each. The router's code and the fakes both run them, so the two can
// never differ. Devices have the names mac and air (laptops), gpu and box (machines), and a manifest is a word.
type DataStories struct {
	Stories []DataStory `json:"stories"`
}

// DataStory starts without a record.
type DataStory struct {
	Name          string          `json:"name"`
	OrdinaryFiles *int64          `json:"ordinaryFiles,omitzero"`
	Steps         []DataStoryStep `json:"steps"`
}

// DataStoryStep is a change that By says (Op), a version that By placed (Placed), or the Owner's answer to what is held.
type DataStoryStep struct {
	By         string   `json:"by,omitempty"`
	Op         DataOp   `json:"op,omitempty"`
	Path       string   `json:"path,omitempty"`
	From       string   `json:"from,omitempty"`
	Kind       DataKind `json:"kind,omitempty"` // "": file
	Base       *int64   `json:"base,omitzero"`
	Manifest   string   `json:"manifest,omitempty"`
	Files      *int64   `json:"files,omitzero"` // nil: 1
	ConflictOf string   `json:"conflictOf,omitempty"`
	Placed     string   `json:"placed,omitempty"`
	Owner      string   `json:"owner,omitempty"` // confirms or rejects
	// Entry is, of a put, the version of the index entry that the device knows, and Same that the file has its bytes. Of Index,
	// a commit of a device that knows no big files, and Back, one with fromData or of a new file, it is the version it makes.
	Entry  *int64           `json:"entry,omitempty"`
	Same   bool             `json:"same,omitempty"`
	Index  string           `json:"index,omitempty"`
	Back   string           `json:"back,omitempty"`
	Is     EntryKind        `json:"is,omitempty"` // of Index and Back; "": a file
	Answer *DataStoryAnswer `json:"answer,omitzero"`
	// Records are those that the step changed, by path.
	Records map[string]DataStoryRecord `json:"records"`
	// Marked are all index entries that say data after the step; nil: as before.
	Marked []string `json:"marked,omitzero"`
}

// DataStoryAnswer is what the device is told. Says is conflict, not_found, held, rejected, older or
// invalid_state; "": it was done.
type DataStoryAnswer struct {
	Path    string `json:"path,omitempty"`
	Version *int64 `json:"version,omitzero"`
	Says    string `json:"says,omitempty"`
}

// DataStoryRecord is a record and who holds which version.
type DataStoryRecord struct {
	Version    int64            `json:"version"`
	Manifest   string           `json:"manifest,omitempty"`
	Files      *int64           `json:"files,omitzero"`
	Origin     string           `json:"origin"`
	Home       string           `json:"home"`
	GoneIn     int64            `json:"goneIn"`
	Deleted    bool             `json:"deleted,omitempty"`
	ConflictOf string           `json:"conflictOf,omitempty"`
	Entry      *int64           `json:"entry,omitempty"`
	Held       map[string]int64 `json:"held"`
}

// DataMissing is GET /v1/data/missing (data-moves.md §8.1): what a device still needs, or what of a job's results is not here
// yet. Folder, From, Why and AgainAt are those of the one that waits longest.
type DataMissing struct {
	Files  int64  `json:"files"`
	Bytes  int64  `json:"bytes"`
	Folder string `json:"folder,omitempty"` // an input or results folder, or the file itself; with DataWhyRefused always the file or its pack
	From   string `json:"from,omitempty"`   // the device that it comes from
	// Why it does not move, "" while it moves or waits for its turn. AgainAt is when it goes on, with DataWhyDay and DataWhyPaced.
	Why     DataWhy `json:"why,omitempty"`
	AgainAt *int64  `json:"againAt,omitempty"`
	// AtLeastDays is how many days a free router needs to pass Bytes on, when that is two or more.
	AtLeastDays *int64 `json:"atLeastDays,omitempty"`
	// Stays is what the device made in an input folder: it is not counted, and nobody brings it.
	Stays *DataMissingStays `json:"stays,omitempty"`
	// Elsewhere is what only devices without a path to this one have. It is not counted: a start does not wait for it.
	Elsewhere *DataMissingElsewhere `json:"elsewhere,omitempty"`
	// Seq is the last commit of the space at the answer. A file that is no big one any more came with a commit up to it.
	Seq *int64 `json:"seq,omitempty"`
}

// DataMissingStays is the largest input folder of DataMissing.Stays, and all of those bytes.
type DataMissingStays struct {
	Folder string `json:"folder"`
	Bytes  int64  `json:"bytes"`
}

// DataMissingElsewhere is all of DataMissing.Elsewhere: its largest folder, or the file itself, and the device that has that,
// "" when none has it any more.
type DataMissingElsewhere struct {
	Files  int64  `json:"files"`
	Bytes  int64  `json:"bytes"`
	Folder string `json:"folder"`
	From   string `json:"from,omitempty"`
}
