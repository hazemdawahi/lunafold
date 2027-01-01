package contract

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// What machines sign and the list of machines (trust.md §1 to §3, DECISIONS.md §127). The shapes and the bytes are here,
// the keys and the checks in internal/signing. contracts/ts/src/signed.ts has the same names, and both sides check
// contracts/examples/trust/SignedVectors.json. Keys, signatures and random numbers travel as base64url without padding.

// SignedFormat is the format of everything that is signed. A reader that meets another one says "Update Lunafold", uses
// nothing of it, and deletes and empties nothing.
const SignedFormat = 1

// SignedPrefix and the format number are the first part of the signed bytes.
const SignedPrefix = "lunafold/signed/"

// ByRecovery stands in SignedHead.By when the recovery key signed.
const ByRecovery = "recovery"

// SignedPurpose says what a signature is for. One for one purpose is good for no other.
type SignedPurpose string

const (
	// PurposeList is a list of machines, one part: the JSON text of a MachineList.
	PurposeList SignedPurpose = "list"
	// PurposeToken asks the hub for a token (trust.md §10.2).
	PurposeToken SignedPurpose = "token"
	// PurposeChange is one change of one path; its bytes are SignedChange.Bytes.
	PurposeChange SignedPurpose = "change"
	// PurposeStart and PurposeStop order a command, PurposeAnswer answers one question, PurposeJobs is what a machine
	// reports by itself (jobs.md §15).
	PurposeStart  SignedPurpose = "start"
	PurposeStop   SignedPurpose = "stop"
	PurposeAnswer SignedPurpose = "answer"
	PurposeJobs   SignedPurpose = "jobs"
	// PurposeValues is one sealed copy of an environment file (values.md §12.2).
	PurposeValues SignedPurpose = "values"
	// The steps of a join (trust.md §4.2). The first two are hashed and not signed.
	PurposeJoinCommit SignedPurpose = "join-commit"
	PurposeJoinNumber SignedPurpose = "join-number"
	PurposeJoinReady  SignedPurpose = "join-ready"
	// These two never leave the computer: the owner's yes to many deletes that its own guard holds (state.md §18), and
	// the additional data of the box that locks a yes key (trust.md §13.4).
	PurposeDeletes SignedPurpose = "deletes"
	PurposeYesKey  SignedPurpose = "yes-key"
	// PurposeHere is the owner's yes to one thing on this computer (HereText). It never leaves it either.
	PurposeHere SignedPurpose = "here"
)

// SignedPurposes are all of them, in the order of trust.md §2.2.
var SignedPurposes = []SignedPurpose{
	PurposeList, PurposeToken, PurposeChange, PurposeStart, PurposeStop, PurposeAnswer, PurposeJobs, PurposeValues,
	PurposeJoinCommit, PurposeJoinNumber, PurposeJoinReady, PurposeDeletes, PurposeYesKey, PurposeHere,
}

// SignedWith says which key of a machine signed.
type SignedWith string

const (
	WithDay      SignedWith = "day"
	WithYes      SignedWith = "yes"
	WithRecovery SignedWith = "recovery"
)

// SignedHead is what the signed bytes say before the parts.
type SignedHead struct {
	Format int    `json:"format"` // SignedFormat
	Key    int    `json:"key"`    // 0: the contents are not encrypted
	By     string `json:"by"`     // the machine that signs, or ByRecovery
	List   int64  `json:"list"`   // the newest list of the signer that the hub has taken
	// Chain is ListChain of that list's hash, so two machines with different lists of one number notice it. "" in a list, whose
	// Before says it, in the steps of a join and in the box of a yes key.
	Chain string `json:"chain,omitempty"`
}

// ListChain is what SignedHead.Chain says of a list: the first 16 letters of its hash.
func ListChain(hash string) string { return hash[:min(16, len(hash))] }

// Signed is a text on the wire. The place where it stands gives its purpose.
type Signed struct {
	SignedHead
	With SignedWith `json:"with"`
	Text string     `json:"text"`
	// Sig is an Ed25519 signature, 64 bytes. With Yes, a passkey's, it is by the day key of the same computer: a passkey can
	// travel to another computer and any page on localhost can ask for it, the day key does neither.
	Sig string      `json:"sig"`
	Yes *PasskeyYes `json:"yes,omitempty"`
	// RecoverySig stands on a list that brings another recovery key: the new key's signature over the same bytes.
	RecoverySig string `json:"recoverySig,omitempty"`
}

// PasskeyYes is what the browser gives back. Its challenge is the SHA-256 of the signed bytes.
type PasskeyYes struct {
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
}

// ChangeSigned stands as "signed" on an entry and on a change (state.md §18).
type ChangeSigned struct {
	SignedHead
	Before int64  `json:"before"`
	Stamp  int64  `json:"stamp"`
	Sig    string `json:"sig"`
}

// SignedChangeKind is what a change makes of its path.
type SignedChangeKind string

const (
	ChangeFile    SignedChangeKind = "file"
	ChangeSymlink SignedChangeKind = "symlink"
	ChangeDir     SignedChangeKind = "dir"
	ChangeGone    SignedChangeKind = "gone"
)

// SignedChange is what the signature of one change covers (trust.md §2.3).
type SignedChange struct {
	Namespace string
	Path      string
	Kind      SignedChangeKind
	Before    int64
	Stamp     int64
	Content   string // the contentId; "" for dir and gone
	Exec      bool
	MtimeMs   int64
	BytesFrom string
	Override  bool
	Result    bool // Entry.Result
	Cut       bool // Entry.Cut, only with Result
	Wal       bool // Entry.Wal, only of a file
}

// Bytes are the signed bytes of the change, with its parts in the order of trust.md §2.3.
func (c SignedChange) Bytes(workspace string, h SignedHead) ([]byte, error) {
	if c.Before < 0 || c.Stamp < 0 || c.MtimeMs < 0 {
		return nil, errors.New("signed: a number below 0")
	}
	if c.Cut && !c.Result {
		return nil, errors.New("signed: only a result can be cut off")
	}
	result := signedFlag(c.Result)
	if c.Cut {
		result = "2"
	}
	return SignedBytes(PurposeChange, workspace, h,
		c.Namespace, c.Path, string(c.Kind), strconv.FormatInt(c.Before, 10), strconv.FormatInt(c.Stamp, 10), c.Content,
		signedFlag(c.Exec), strconv.FormatInt(c.MtimeMs, 10), c.BytesFrom, signedFlag(c.Override),
		result, signedFlag(c.Wal))
}

func signedFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

var chainForm = regexp.MustCompile(`^[0-9a-f]{16}$`)

// SignedBytes are the bytes that a signature covers: parts of text, joined by one NUL. A part that holds a NUL or is not
// UTF-8 is refused, so two different things never give the same bytes.
func SignedBytes(purpose SignedPurpose, workspace string, h SignedHead, parts ...string) ([]byte, error) {
	if h.Format != SignedFormat {
		return nil, fmt.Errorf("signed: format %d is not known", h.Format)
	}
	if h.Key < 0 || h.List < 0 {
		return nil, errors.New("signed: a number below 0")
	}
	list := strconv.FormatInt(h.List, 10)
	if h.Chain != "" {
		if !chainForm.MatchString(h.Chain) {
			return nil, errors.New("signed: the hash of the list has another form")
		}
		list += "." + h.Chain
	}
	all := append([]string{
		SignedPrefix + strconv.Itoa(h.Format), string(purpose), workspace, strconv.Itoa(h.Key), h.By, list,
	}, parts...)
	for _, p := range all {
		if strings.ContainsRune(p, 0) || !utf8.ValidString(p) {
			return nil, errors.New("signed: a part holds a NUL or is not UTF-8")
		}
	}
	return []byte(strings.Join(all, "\x00")), nil
}

// MachineList says which machines belong to the workspace and what each may do (trust.md §3.1). It is the text of a
// Signed with PurposeList.
type MachineList struct {
	N int64 `json:"n"`
	// Before is the hash of the list that it follows: the SHA-256 of its signed bytes, hex. "" for a first one.
	Before   string       `json:"before,omitempty"`
	At       int64        `json:"at"` // epoch milliseconds
	Spaces   []ListSpace  `json:"spaces"`
	Recovery RecoveryKeys `json:"recovery"`
	Machines []Machine    `json:"machines"`
	// Lost are the ids of the machines that this list takes off since the person lost them: what they wrote until then counts (LostSince).
	// Only a list of the recovery code says it, and only for itself: the next one does not have it.
	Lost []string `json:"lost,omitempty"`
}

// ListSpace is a linked folder.
type ListSpace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// RecoveryKeys are the public halves of the two keys that come out of the recovery code (trust.md §4.3).
type RecoveryKeys struct {
	Sign string `json:"sign"` // Ed25519
	Seal string `json:"seal"` // as SealKey
}

// MachineKind is the kind of a machine in the list.
type MachineKind string

const (
	KindComputer MachineKind = "computer"
	KindServer   MachineKind = "server"
)

// FilesAll is the one value of Machine.Files.
const FilesAll = "all"

// Machine is one machine of the list, with its keys and its rights.
type Machine struct {
	ID    string      `json:"id"`
	Name  string      `json:"name"`
	Kind  MachineKind `json:"kind"`
	Since int64       `json:"since"` // epoch milliseconds
	Day   string      `json:"day"`   // Ed25519, 32 bytes
	Seal  string      `json:"seal"`  // as SealKey
	// Yes and Folders are a computer's alone: its key for the owner's yes, and where it has each space.
	Yes     *MachineYes       `json:"yes,omitempty"`
	Folders map[string]string `json:"folders,omitempty"`
	// Files is FilesAll on a server that has the whole folder, without what stays on one computer. Absent on a server: it
	// gets no file, and no change of it counts. A computer has none: it always has everything.
	Files  string      `json:"files,omitempty"`
	Values ValuesScope `json:"values"`
}

// MachineYes is the public half of a computer's yes key.
type MachineYes struct {
	Kind string `json:"kind"`         // passkey, password
	ID   string `json:"id,omitempty"` // the passkey's id
	Key  string `json:"key"`          // passkey: SPKI; password: Ed25519, 32 bytes
}

const (
	YesPasskey  = "passkey"
	YesPassword = "password"
)

// ValuesScope says of which projects a machine may have the .env values: of all, or only of these. It has one of the two.
type ValuesScope struct {
	All  bool            `json:"all,omitempty"`
	Only []ValuesProject `json:"only,omitzero"`
}
