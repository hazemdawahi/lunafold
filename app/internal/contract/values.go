package contract

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Types of contracts/schema/values.json (values.md): a project's environment files, sealed for the machines the owner
// allows. The router holds names and sealed bytes, never a value.

// IsValuesFile reports whether a path names an environment file: .env, .env.<anything> but the example files, or
// .dev.vars. Each of them is never synced (IsNeverSynced), so none travels through the file sync. The example names count
// in any case: a space that does not tell cases apart syncs those.
func IsValuesFile(p string) bool {
	base := p[strings.LastIndexByte(p, '/')+1:]
	if base == ".env" || base == ".dev.vars" {
		return true
	}
	rest, ok := strings.CutPrefix(base, ".env.")
	return ok && rest != "" && !slices.Contains(NeverSyncedExceptions, strings.ToLower(base))
}

// IsValueName reports whether a name may reach the router: a variable's name in the usual form, at most
// ValueNameMaxChars. A line of a key that was pasted without quotes is mostly none.
func IsValueName(s string) bool {
	if s == "" || len(s) > ValueNameMaxChars || '0' <= s[0] && s[0] <= '9' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '_' && !('A' <= c && c <= 'Z') && !('a' <= c && c <= 'z') && !('0' <= c && c <= '9') {
			return false
		}
	}
	return true
}

// ValuesProject names a project by its folder: the space and the path there ("" for the space's own folder).
type ValuesProject struct {
	SpaceID string `json:"spaceId"`
	Root    string `json:"root"`
}

// ValuesFileRef names an environment file: its project and its path there.
type ValuesFileRef struct {
	ValuesProject
	Name string `json:"name"`
}

// EnvSealContext is the context an environment file is sealed with for a machine (values.md §2.2).
func EnvSealContext(deploymentID, deviceID string, f ValuesFileRef, version int64) SealContext {
	return SealContext{Kind: SealKindEnv, DeploymentID: deploymentID, To: deviceID, SpaceID: f.SpaceID, Root: f.Root, Name: f.Name, Version: version}
}

// SealedCopy is an environment file sealed for one holder of a key. A computer sends Signed and Replaces, and the router reads
// the rest out of the signed text (values.md §12.2). The other fields are the form of before the list of machines.
type SealedCopy struct {
	// To is a device, or the passkey whose owner's key it is.
	To string `json:"to,omitempty"`
	// SealKey is the public key it is sealed for.
	SealKey string `json:"sealKey,omitempty"`
	// Version is above the version that the copy replaces; it is part of the seal.
	Version int64 `json:"version,omitempty"`
	// Replaces is the version of the router's copy that it replaces, 0 for none: any other one held answers stale.
	Replaces int64  `json:"replaces"`
	Sealed   string `json:"sealed,omitempty"`
	// Signed has a ValuesText, with PurposeValues.
	Signed *Signed `json:"signed,omitempty"`
}

// ToRecovery is whom a copy is for that only the recovery code opens (values.md §12.3).
const ToRecovery = "recovery"

// ValuesText is the text of a Signed with PurposeValues: one sealed copy, by the computer that sealed it (values.md §12.2).
type ValuesText struct {
	To string `json:"to"` // a machine of the list, or ToRecovery
	ValuesFileRef
	Version int64 `json:"version"`
	Edited  int64 `json:"edited"`
	// Out are the names that the file had there and that were taken out. Only these leave a file that came from other
	// computers: the router's word takes no name out.
	Out []string `json:"out,omitempty"`
	// Found: the signer found this text and saw no edit of it. One from after the copy that is there was sealed never goes over that.
	Found bool `json:"found,omitempty"`
	// Was is the computer that sealed it, when that one is about to be removed and another one signs its copy again.
	Was    string `json:"was,omitempty"`
	Sealed string `json:"sealed"`
}

// RecoveryCopies is GET /v1/values/recovery: one copy of each file, for the recovery code. Next asks for the ones after it.
type RecoveryCopies struct {
	Copies []Signed `json:"copies"`
	Next   string   `json:"next,omitempty"`
}

// PutValuesFileRequest is PUT /v1/values/files: the names of a file's values and a sealed copy per machine (none: only
// the names).
type PutValuesFileRequest struct {
	ValuesFileRef
	Names  []string     `json:"names"`
	Copies []SealedCopy `json:"copies"`
	// Edited is when the file got its present text on this computer (values.md §4.4): the later edit wins between two
	// computers, and 0 gives way to every other one. nil from an older computer.
	Edited *int64 `json:"edited,omitempty"`
	// Left is why the file, which is there, is not sent (values.md §4.1: tracked, too_large, not_text, link, unreadable or
	// too_many); then Names and Copies are empty.
	Left string `json:"left,omitempty"`
}

// CopyStatus is what became of one copy of a PutValuesFileRequest.
type CopyStatus string

const (
	// CopyStored: the router holds this copy now.
	CopyStored CopyStatus = "stored"
	// CopyStale: another copy came first; read its version and seal again.
	CopyStale CopyStatus = "stale"
	// CopyNoKey: the device or the owner's key is unknown or removed, or it has another key than the one it was sealed for.
	CopyNoKey CopyStatus = "no_key"
)

// CopyResult answers one copy; Version is what the router holds now, 0 for none.
type CopyResult struct {
	To      string     `json:"to"`
	Status  CopyStatus `json:"status"`
	Version int64      `json:"version"`
}

// PutValuesFileResponse answers PutValuesFileRequest, in the order of its copies.
type PutValuesFileResponse struct {
	Copies []CopyResult `json:"copies"`
}

// ValuesCopy is what GET /v1/values shows of a copy, never its bytes. SealKey is nil when the router holds none for the
// machine's key any more; the version goes on from there.
type ValuesCopy struct {
	To      string  `json:"to"`
	Version int64   `json:"version"`
	SealKey *string `json:"sealKey"`
	By      string  `json:"by"`
	At      int64   `json:"at"`
	// Edited is that of the request that brought it; nil from an older router or computer.
	Edited *int64 `json:"edited,omitempty"`
	// Was is the computer that made it, of a copy for the recovery code that another one signed again (values.md §12.6).
	Was string `json:"was,omitempty"`
}

// ValuesFile is what the router knows of an environment file. By is the computer whose names these are; without names no
// computer has the file any more, or none that it sends.
type ValuesFile struct {
	ValuesFileRef
	Names []string `json:"names"`
	By    string   `json:"by"`
	At    int64    `json:"at"`
	// Edited is that of the request that brought the names; nil when it had none, and from an older router.
	Edited *int64 `json:"edited,omitempty"`
	// Left is why the computer By has the file and does not send it; then there are no names.
	Left   string       `json:"left,omitempty"`
	Copies []ValuesCopy `json:"copies"`
	// On are the computers that said what they have of this file (values.md §10.5).
	On []ValuesOn `json:"on,omitempty"`
}

// ValuesOn is a computer that has the file since At: what another one changes in its own after that stays there. Edited is
// the latest one of the copies that it took, or compared its own file with; nil: it compared that with none yet. Lacks are
// the names in the other computers' files that this one never had (§10.5).
type ValuesOn struct {
	DeviceID string   `json:"deviceId"`
	At       int64    `json:"at"`
	Edited   *int64   `json:"edited,omitempty"`
	Lacks    []string `json:"lacks,omitempty"`
	// AsIs: its file stays as it is, so nothing comes for it. That it lacks nothing says not that a name was taken out there.
	AsIs bool `json:"asIs,omitempty"`
}

// ValuesView is GET /v1/values.
type ValuesView struct {
	Files []ValuesFile `json:"files"`
	Yeses []ValuesYes  `json:"yeses"`
	// Now is the router's clock, by which a computer puts the times of its files right (values.md §4.4).
	Now *int64 `json:"now,omitempty"`
	// Computers are the owner's that are not removed (values.md §10); nil from an older router.
	Computers []ValuesComputer `json:"computers,omitempty"`
	// OwnerKeys are those that computers seal for (values.md §11).
	OwnerKeys []OwnerKey `json:"ownerKeys,omitempty"`
}

// ValuesApart says why a computer takes no values by itself (values.md §10.4).
type ValuesApart string

const (
	// ValuesManaged: a company manages it.
	ValuesManaged ValuesApart = "managed"
	// ValuesShared: another person has admin rights there.
	ValuesShared ValuesApart = "shared"
)

// ValuesWaitWhy says why a project's values are not on a computer yet, by a computer that has what is missing.
type ValuesWaitWhy string

const (
	// ValuesComing: that computer is on and sends them.
	ValuesComing ValuesWaitWhy = "coming"
	// ValuesOff: it is off or asleep.
	ValuesOff ValuesWaitWhy = "off"
	// ValuesOld: its Lunafold is older.
	ValuesOld ValuesWaitWhy = "old"
	// ValuesGone: it was removed.
	ValuesGone ValuesWaitWhy = "gone"
	// ValuesLater: a name came there after this computer got its values. No copy brings it.
	ValuesLater ValuesWaitWhy = "later"
	// ValuesStays: a file stays there, as one that git tracks (values.md §4.1). No copy brings it.
	ValuesStays ValuesWaitWhy = "left"
)

// ComputerWait counts the projects that wait for the computer By, or lack something of it. Name is its name once it is
// removed.
type ComputerWait struct {
	Why      ValuesWaitWhy `json:"why"`
	By       string        `json:"by"`
	Name     string        `json:"name,omitempty"`
	Projects int64         `json:"projects"`
}

// ValuesComputer is what the router knows of the values on one of the owner's computers (values.md §10.6): numbers, never a
// name of a value.
type ValuesComputer struct {
	DeviceID string `json:"deviceId"`
	// SealKey is nil when its Lunafold is older and has no key.
	SealKey *string `json:"sealKey"`
	// Yes names SealKey: ComputerYesKey reads and Record.Check checks it. nil while there is none for this key, before the
	// first hello, and after Stop.
	Yes *ComputerYes `json:"yes,omitempty"`
	// HeldUntil: its values wait until then, since the place is new to the owner's computers (§10.3).
	HeldUntil *int64      `json:"heldUntil,omitempty"`
	Apart     ValuesApart `json:"apart,omitempty"`
	// RefusedBy are the computers that could not check Yes.
	RefusedBy []string `json:"refusedBy,omitempty"`
	// Projects are those with values, Here those of which this computer lacks nothing. Waits are the others.
	Projects int64          `json:"projects"`
	Here     int64          `json:"here"`
	Waits    []ComputerWait `json:"waits"`
	// Openable is how many of those that wait an owner's key can open now (§11.4); nil for none.
	Openable *int64 `json:"openable,omitempty"`
}

// ValuesHaveRequest is POST /v1/values/mine/have: these files are on the disk of the computer that asks. Ended are those of
// MyValuesResponse.Ended that it is done with.
type ValuesHaveRequest struct {
	Files []ValuesHere    `json:"files"`
	Ended []ValuesFileRef `json:"ended,omitempty"`
}

// ValuesHere is a file on that disk. Version is the copy that it took, or compared its own file with; nil: it compared that
// with none yet. Names are those in the file, with those of that copy that were to come; nil: the file stays there as it is,
// whatever the others have. Edited is when the file got its present text there, as in PutValuesFileRequest: with the time of
// that copy it is the copy's text.
type ValuesHere struct {
	ValuesFileRef
	Version *int64   `json:"version,omitempty"`
	Names   []string `json:"names,omitzero"`
	Edited  *int64   `json:"edited,omitempty"`
}

// ValuesRefusedRequest is POST /v1/values/refused: the computer that asks cannot check the yes that names this key.
type ValuesRefusedRequest struct {
	DeviceID string `json:"deviceId"`
	SealKey  string `json:"sealKey"`
}

// ValuesHoldEndRequest is POST /v1/values/hold/end: another of the owner's computers says that this one is his (§10.3).
type ValuesHoldEndRequest struct {
	DeviceID string `json:"deviceId"`
}

// ComputerYesKey is the key of the computer deviceID that a yes names, with the passkey that signed it (values.md §10.2):
// in a join's statement of version 2, or in a yes to values for this computer and every project. Any other text is an
// error, and so is a yes for every machine: a computer is no machine. A join counts only for the device that came of its
// request, and only with the claim, which says that the owner typed that computer's number and no other one. The signature
// is the caller's to check.
func ComputerYesKey(yes ComputerYes, deviceID string) (sealKey, passkeyID string, err error) {
	if j, err := ParseJoinStatement(yes.Statement); err == nil {
		switch {
		case j.V != 2:
			return "", "", errors.New("the yes to the join names no key")
		case j.RequestID == "" || deviceID != JoinedDeviceID(j.RequestID):
			return "", "", errors.New("the yes is for another computer")
		case hashText(yes.Claim) != j.ClaimSha256 || hashText(JoinNumberText(yes.Claim, j.Number)) != j.NumberSha256:
			return "", "", errors.New("the owner typed another number than this computer's")
		}
		return j.SealKey, j.PasskeyID, nil
	}
	v, err := ParseValuesYesStatement(yes.Statement)
	if err != nil {
		return "", "", err
	}
	if v.Project != nil || v.DeviceID == nil || *v.DeviceID != deviceID || len(v.Keys) != 1 || v.Keys[0].DeviceID != deviceID || !IsSealKey(v.Keys[0].SealKey) {
		return "", "", errors.New("the yes is not for this computer")
	}
	return v.Keys[0].SealKey, v.PasskeyID, nil
}

// OwnerKeyAsk is what the page does about the asked passkey's owner's key (values.md §11.2): "offer", "keep" or "open".
type OwnerKeyAsk struct {
	Do      string `json:"do"`
	Mix     string `json:"mix,omitempty"`
	SealKey string `json:"sealKey,omitempty"`
	Wrapped string `json:"wrapped,omitempty"`
}

// OwnerKey is an owner's key as computers check it: the statement whose nonce names it, as that passkey signed it
// (values.md §11.3).
type OwnerKey struct {
	PasskeyID         string `json:"passkeyId"`
	SealKey           string `json:"sealKey"`
	Mix               string `json:"mix"`
	Statement         string `json:"statement"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
}

// OwnerKeyText is the text whose SHA-256, base64url, is the nonce of a statement that names an owner's key.
func OwnerKeyText(sealKey, mix string) string {
	return "lunafold/owner-key/v1\x00" + sealKey + "\x00" + mix
}

// Named reports whether the statement, of any kind that the owner signs and in its one form, names this key and passkey.
// The signature is the caller's to check.
func (k OwnerKey) Named() bool {
	var passkeyID, nonce string
	if s, err := ParseOwnerKeyStatement(k.Statement); err == nil {
		passkeyID, nonce = s.PasskeyID, s.Nonce
	} else if s, err := ParseOwnerYesStatement(k.Statement); err == nil {
		passkeyID, nonce = s.PasskeyID, s.Nonce
	} else if s, err := ParseValuesYesStatement(k.Statement); err == nil {
		passkeyID, nonce = s.PasskeyID, s.Nonce
	} else if s, err := ParseJoinStatement(k.Statement); err == nil {
		passkeyID, nonce = s.PasskeyID, s.Nonce
	}
	sum := sha256.Sum256([]byte(OwnerKeyText(k.SealKey, k.Mix)))
	return IsSealKey(k.SealKey) && len(k.Mix) == 43 && passkeyID == k.PasskeyID && nonce == base64.RawURLEncoding.EncodeToString(sum[:])
}

// OwnerKeyStatement is what the passkey signs at a step-up that names an owner's key and says yes to nothing else.
type OwnerKeyStatement struct {
	Lunafold     string `json:"lunafold"` // "owner-key"
	V            int    `json:"v"`        // 1
	DeploymentID string `json:"deploymentId"`
	PasskeyID    string `json:"passkeyId"`
	At           int64  `json:"at"`
	Nonce        string `json:"nonce"`
}

// Text is the statement's one written form.
func (s OwnerKeyStatement) Text() string {
	b, _ := Marshal(s) // strings and numbers always encode
	return string(b)
}

// ParseOwnerKeyStatement reads a statement and refuses a text that Text does not write again byte for byte.
func ParseOwnerKeyStatement(text string) (OwnerKeyStatement, error) {
	var s OwnerKeyStatement
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		return OwnerKeyStatement{}, err
	}
	if s.Lunafold != "owner-key" || s.V != 1 || s.Text() != text {
		return OwnerKeyStatement{}, errors.New("not a statement about an owner's key in its one form")
	}
	return s, nil
}

// OwnerCopy is an owner's copy that a computer still lacks. Next and Replaces are for the copy that the page makes of it.
type OwnerCopy struct {
	ValuesFileRef
	Version  int64  `json:"version"`
	Sealed   string `json:"sealed"`
	Next     int64  `json:"next"`
	Replaces int64  `json:"replaces"`
}

// OwnerCopiesResponse is GET /v1/values/owner/copies (values.md §11.4). Only the web page asks.
type OwnerCopiesResponse struct {
	SealKey string      `json:"sealKey"`
	Files   []OwnerCopy `json:"files"`
}

// OpenedCopy is what the page sealed for the computer from the owner's copy of version From.
type OpenedCopy struct {
	ValuesFileRef
	From     int64  `json:"from"`
	Version  int64  `json:"version"`
	Replaces int64  `json:"replaces"`
	Sealed   string `json:"sealed"`
}

// PutOwnerCopiesRequest is POST /v1/values/owner/copies; PutValuesFileResponse answers it.
type PutOwnerCopiesRequest struct {
	DeviceID  string       `json:"deviceId"`
	PasskeyID string       `json:"passkeyId"`
	SealKey   string       `json:"sealKey"`
	Copies    []OpenedCopy `json:"copies"`
}

// MyValuesFile is a file the router has a copy of for the machine that asks.
type MyValuesFile struct {
	ValuesFileRef
	Version int64 `json:"version"`
	// Again is when the owner asked for the computer's values in place of the machine's own ones, nil for never (§6.6). A
	// machine does it once for each time.
	Again *int64 `json:"again,omitempty"`
}

// MyValuesResponse is GET /v1/values/mine: the copies for this machine that a yes covers, the yeses that cover them, and
// the files whose yes the owner took back or whose project moved away (§5.4). A file in neither list changes nothing. For a
// computer Ended has only the second (§10.5).
type MyValuesResponse struct {
	Files []MyValuesFile  `json:"files"`
	Ended []ValuesFileRef `json:"ended"`
	Yeses []ValuesYes     `json:"yeses"`
	// Asks are the projects with values that the owner has not decided for this machine (§6.1).
	Asks []ValuesAsk `json:"asks,omitempty"`
	// Waiting are the projects of which a yes covers files that have no copy for the machine's present key yet (§6.5).
	Waiting []ValuesWait `json:"waiting,omitempty"`
}

// ValuesWait is a project whose values the machine may have and that are not all sealed for it: how many files, and Soon
// when the computer that sent their names is connected and seals them now.
type ValuesWait struct {
	ValuesProject
	Files int64 `json:"files"`
	Soon  bool  `json:"soon"`
}

// ValuesAsk is a project with values that a machine may ask the owner for: how many files have one, and how many names
// they hold. Never a name.
type ValuesAsk struct {
	ValuesProject
	Files int64 `json:"files"`
	Names int64 `json:"names"`
}

// ValuesAgainRequest is POST /v1/values/again: the machine writes the computer's values over its own ones (§6.6).
type ValuesAgainRequest struct {
	DeviceID string `json:"deviceId"`
	ValuesProject
}

// MyValuesCopy is GET /v1/values/mine/copy?spaceId&root&name: the bytes. The reader opens them with the place it asked
// for, never with one from an answer.
type MyValuesCopy struct {
	Version int64  `json:"version,omitempty"`
	Sealed  string `json:"sealed,omitempty"`
	// Signed is the copy as its computer signed it, a ValuesText. A device takes no other one (values.md §12.2).
	Signed *Signed `json:"signed,omitempty"`
}

// ValuesYesOptionsRequest is POST /v1/values/yes/options. A nil Project means every project, a nil DeviceID every machine,
// also one that is added later.
type ValuesYesOptionsRequest struct {
	Project  *ValuesProject `json:"project"`
	DeviceID *string        `json:"deviceId"`
	// OwnerKey is the public half of a key that the page has just made for the asked passkey (values.md §11.2).
	OwnerKey string `json:"ownerKey,omitempty"`
}

// ValuesYesOptionsResponse carries the WebAuthn options whose challenge is the SHA-256 of Statement. LoginVerifyRequest
// answers it (POST /v1/values/yes).
type ValuesYesOptionsResponse struct {
	CeremonyID  string                                `json:"ceremonyId"`
	OptionsJSON PublicKeyCredentialRequestOptionsJSON `json:"optionsJSON"`
	Statement   string                                `json:"statement"`
	OwnerKey    *OwnerKeyAsk                          `json:"ownerKey,omitempty"`
}

// ValuesYes is a yes of the owner: the statement as his passkey signed it and the parts of that WebAuthn assertion,
// base64url (values.md §5). What it covers stands in the statement only.
type ValuesYes struct {
	YesID             string `json:"yesId"`
	Statement         string `json:"statement"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
}

// ComputerYes is the yes for a computer (values.md §10.2): one to values for it and every project, or that to its join, with
// the claim that the computer proved its number with.
type ComputerYes struct {
	ValuesYes
	Claim string `json:"claim,omitempty"`
}

// YesKey is a machine and the seal key that a yes was given for. A pinned key wins over it (values.md §3.3).
type YesKey struct {
	DeviceID string `json:"deviceId"`
	SealKey  string `json:"sealKey"`
}

// ValuesYesStatement is what the passkey signs, parsed (values.md §5.1). Text writes its one form.
type ValuesYesStatement struct {
	Lunafold     string `json:"lunafold"` // "values-yes"
	V            int    `json:"v"`        // 1
	DeploymentID string `json:"deploymentId"`
	PasskeyID    string `json:"passkeyId"`
	// Project is nil for every project.
	Project *ValuesProject `json:"project"`
	// DeviceID is nil for every machine, also one that is added later.
	DeviceID *string `json:"deviceId"`
	// Keys are the keys it was given for: that machine's, or those of every machine there was.
	Keys  []YesKey `json:"keys"`
	At    int64    `json:"at"`
	Nonce string   `json:"nonce"`
}

// Text is the statement's one written form: compact JSON in the order of the fields, the keys sorted by device. The
// WebAuthn challenge is the SHA-256 of its bytes.
func (s ValuesYesStatement) Text() string {
	keys := append([]YesKey{}, s.Keys...)
	slices.SortFunc(keys, func(a, b YesKey) int { return strings.Compare(a.DeviceID, b.DeviceID) })
	s.Keys = keys
	b, _ := Marshal(s) // strings, numbers and lists of them always encode
	return string(b)
}

// ParseValuesYesStatement reads a statement and refuses a text that Text does not write again byte for byte: another kind
// or version, a repeated or unknown key, a key in another case, other spacing or order.
func ParseValuesYesStatement(text string) (ValuesYesStatement, error) {
	var s ValuesYesStatement
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		return ValuesYesStatement{}, err
	}
	if s.Lunafold != "values-yes" || s.V != 1 || s.Text() != text {
		return ValuesYesStatement{}, errors.New("not a yes for values in its one form")
	}
	return s, nil
}

// Covers reports whether the yes lets the machine with this key have the project's values (values.md §5.3). A yes for one
// machine holds for the key it names only.
func (s ValuesYesStatement) Covers(p ValuesProject, deviceID, sealKey string) bool {
	if s.Project != nil && *s.Project != p {
		return false
	}
	return s.DeviceID == nil || *s.DeviceID == deviceID && slices.Contains(s.Keys, YesKey{deviceID, sealKey})
}
