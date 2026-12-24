package contract

import (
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

// SealedCopy is an environment file sealed for one machine.
type SealedCopy struct {
	To string `json:"to"`
	// SealKey is the public key it is sealed for.
	SealKey string `json:"sealKey"`
	// Version is above the version that the copy replaces; it is part of the seal.
	Version int64 `json:"version"`
	// Replaces is the version of the router's copy that it replaces, 0 for none: any other one held answers stale.
	Replaces int64  `json:"replaces"`
	Sealed   string `json:"sealed"`
}

// PutValuesFileRequest is PUT /v1/values/files: the names of a file's values and a sealed copy per machine (none: only
// the names).
type PutValuesFileRequest struct {
	ValuesFileRef
	Names  []string     `json:"names"`
	Copies []SealedCopy `json:"copies"`
}

// CopyStatus is what became of one copy of a PutValuesFileRequest.
type CopyStatus string

const (
	// CopyStored: the router holds this copy now.
	CopyStored CopyStatus = "stored"
	// CopyStale: another copy came first; read its version and seal again.
	CopyStale CopyStatus = "stale"
	// CopyNoKey: the device is unknown, removed or no machine, or has another key than the one it was sealed for.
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
}

// ValuesFile is what the router knows of an environment file. By is the computer whose names these are.
type ValuesFile struct {
	ValuesFileRef
	Names  []string     `json:"names"`
	By     string       `json:"by"`
	At     int64        `json:"at"`
	Copies []ValuesCopy `json:"copies"`
}

// ValuesView is GET /v1/values.
type ValuesView struct {
	Files []ValuesFile `json:"files"`
	Yeses []ValuesYes  `json:"yeses"`
}

// MyValuesFile is a file the router has a copy of for the machine that asks.
type MyValuesFile struct {
	ValuesFileRef
	Version int64 `json:"version"`
}

// MyValuesResponse is GET /v1/values/mine: the copies for this machine that a yes covers, the yeses that cover them, and
// the files whose yes the owner took back or whose project moved away (§5.4). A file in neither list changes nothing.
type MyValuesResponse struct {
	Files []MyValuesFile  `json:"files"`
	Ended []ValuesFileRef `json:"ended"`
	Yeses []ValuesYes     `json:"yeses"`
}

// MyValuesCopy is GET /v1/values/mine/copy?spaceId&root&name: the bytes. The reader opens them with the place it asked
// for, never with one from an answer.
type MyValuesCopy struct {
	Version int64  `json:"version"`
	Sealed  string `json:"sealed"`
}

// ValuesYesOptionsRequest is POST /v1/values/yes/options. A nil Project means every project, a nil DeviceID every machine,
// also one that is added later.
type ValuesYesOptionsRequest struct {
	Project  *ValuesProject `json:"project"`
	DeviceID *string        `json:"deviceId"`
}

// ValuesYesOptionsResponse carries the WebAuthn options whose challenge is the SHA-256 of Statement. LoginVerifyRequest
// answers it (POST /v1/values/yes).
type ValuesYesOptionsResponse struct {
	CeremonyID  string                                `json:"ceremonyId"`
	OptionsJSON PublicKeyCredentialRequestOptionsJSON `json:"optionsJSON"`
	Statement   string                                `json:"statement"`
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

// YesKey is a machine and the seal key that a yes was given for. No computer seals for a key on that word (values.md §3.3).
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
