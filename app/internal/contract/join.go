package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

// A new computer joins (auth.md §4.7): the bodies of its routes, and the text that the owner's passkey signs for it.
// contracts/ts/src/join.ts is the TypeScript side, which the router, the web app and setup use.

// JoinVia says why a request may ask: the owner's Cloudflare account, or a line from the web app.
type JoinVia string

const (
	JoinViaAccount JoinVia = "account"
	JoinViaLine    JoinVia = "line"
)

// JoinDoorResponse answers POST /v1/join-doors: the line for the new computer, shown this once.
type JoinDoorResponse struct {
	Code      string `json:"code"`
	Command   string `json:"command"`
	ExpiresAt int64  `json:"expiresAt"`
}

// CreateJoinRequest is the body of POST /v1/join-requests, with exactly one of Door and AccountProof.
type CreateJoinRequest struct {
	Name       string `json:"name"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	AppVersion string `json:"appVersion"`
	// ClaimSha256 is the SHA-256 of the claim.
	ClaimSha256 string `json:"claimSha256"`
	// NumberSha256 is the SHA-256 of JoinNumberText(claim, number).
	NumberSha256 string `json:"numberSha256"`
	// RoomBytes is what the disk can take, less what stays free; nil when the computer cannot tell.
	RoomBytes *int64 `json:"roomBytes,omitempty"`
	// SealKey is the public half of the key that the computer made for this request (values.md §10.1).
	SealKey      string `json:"sealKey,omitempty"`
	Door         string `json:"door,omitempty"`
	AccountProof string `json:"accountProof,omitempty"`
}

// JoinOpenResponse is the 201 of POST /v1/join-requests, and the answer of POST /v1/join-requests/{id}/again.
type JoinOpenResponse struct {
	RequestID string `json:"requestId"`
	// Host is the router's own, which the owner's passkey signs for.
	Host      string `json:"host"`
	ExpiresAt int64  `json:"expiresAt"`
	// DeploymentID and DeviceID, the id that a list will name, are there with a list of machines (trust.md §15.1).
	DeploymentID string `json:"deploymentId,omitempty"`
	DeviceID     string `json:"deviceId,omitempty"`
}

// JoinWaitState is how a request stands for the computer that asked.
type JoinWaitState string

const (
	JoinWaitAsks     JoinWaitState = "asks"
	JoinWaitApproved JoinWaitState = "approved"
	JoinWaitDenied   JoinWaitState = "denied"
	// JoinWaitEnded: the time is over, the numbers are used up, or the computer is in.
	JoinWaitEnded JoinWaitState = "ended"
)

// JoinWaitResponse answers GET /v1/join-requests/{id}. Yes and Passkeys are there while State is JoinWaitApproved.
type JoinWaitResponse struct {
	State     JoinWaitState  `json:"state"`
	ExpiresAt int64          `json:"expiresAt"`
	Yes       *JoinYes       `json:"yes,omitempty"`
	Passkeys  []OwnerPasskey `json:"passkeys,omitempty"`
}

// JoinAgainRequest asks for another number in the same request. Claim is the one of the number before.
type JoinAgainRequest struct {
	Claim        string `json:"claim"`
	ClaimSha256  string `json:"claimSha256"`
	NumberSha256 string `json:"numberSha256"`
}

// JoinDeviceRequest is sent only once the computer has checked the yes itself.
type JoinDeviceRequest struct {
	Claim string `json:"claim"`
	// OldTokenSha256 is the hash of the device token that this computer has from before: the device that it was goes in the
	// same step.
	OldTokenSha256 string `json:"oldTokenSha256,omitempty"`
}

// JoinWithdrawRequest takes the request back: the computer stopped before it was in.
type JoinWithdrawRequest struct {
	Claim string `json:"claim"`
}

// JoinDeviceResponse makes the computer a device.
type JoinDeviceResponse struct {
	DeploymentID string `json:"deploymentId"`
	Device       Device `json:"device"`
	Token        string `json:"token"`
	Space        Space  `json:"space"`
	// Place is where the space lies on the computer that made the deployment, below its home folder; nil when it is not
	// in there.
	Place *string `json:"place"`
	Plan  Plan    `json:"plan"`
	// MadeOn is the name of the computer that made the deployment, at MadeAt.
	MadeOn string `json:"madeOn"`
	MadeAt int64  `json:"madeAt"`
}

// JoinYesOptionsRequest is the body of POST /v1/join-requests/{id}/yes/options: the number as the owner typed it.
type JoinYesOptionsRequest struct {
	Number string `json:"number"`
	// OwnerKey is the public half of a key that the page has just made for the asked passkey (values.md §11.2).
	OwnerKey string `json:"ownerKey,omitempty"`
}

// JoinState is how a request stands for the owner.
type JoinState string

const (
	JoinAsks JoinState = "asks"
	// JoinApproved: the owner signed, and the computer has not come for its key yet.
	JoinApproved JoinState = "approved"
	// JoinJoined: it has, and has not said hello yet.
	JoinJoined JoinState = "joined"
	// JoinWrongNumber: it was another number, and the request is over.
	JoinWrongNumber JoinState = "wrong_number"
)

// JoinRequest is a computer that asks (DeploymentStatus.Joins). It never holds a number, a claim, a code or a proof.
type JoinRequest struct {
	RequestID string    `json:"requestId"`
	Via       JoinVia   `json:"via"`
	State     JoinState `json:"state"`
	Name      string    `json:"name"`
	OS        string    `json:"os"`
	Arch      string    `json:"arch"`
	// WrongNumbers is how many numbers were typed that were not the computer's; nil for none.
	WrongNumbers *int `json:"wrongNumbers,omitempty"`
	// LineUsedTwice: another computer showed the line that let this one ask.
	LineUsedTwice bool `json:"lineUsedTwice,omitempty"`
	// Values: the yes gives it the values of the owner's projects too.
	Values bool `json:"values,omitempty"`
	// DeviceID is there while State is JoinJoined.
	DeviceID  string `json:"deviceId,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt"`
}

// JoinStatement is what the owner's passkey signs, parsed. Text writes its one form.
type JoinStatement struct {
	Lunafold string `json:"lunafold"`
	// V is 2 with NumberSha256 and SealKey and 1 without: for a computer that sent no key.
	V            int    `json:"v"`
	DeploymentID string `json:"deploymentId"`
	Host         string `json:"host"`
	RequestID    string `json:"requestId"`
	ClaimSha256  string `json:"claimSha256"`
	// NumberSha256 is that of the request. With the claim it says that Number was the one on the new computer's screen
	// (values.md §10.2).
	NumberSha256 string `json:"numberSha256,omitempty"`
	// SealKey is the new computer's: the owner's other computers seal their values for it on this word (values.md §10.2).
	SealKey   string `json:"sealKey,omitempty"`
	Name      string `json:"name"`
	Number    string `json:"number"`
	PasskeyID string `json:"passkeyId"`
	At        int64  `json:"at"`
	Nonce     string `json:"nonce"`
}

// JoinYes is the statement as it was signed, and the parts of the WebAuthn assertion over its hash (base64url).
type JoinYes struct {
	Statement         string `json:"statement"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
}

// JoinNumberText is the text whose SHA-256 is NumberSha256. A claim has no colon.
func JoinNumberText(claim, number string) string { return claim + ":" + number }

// JoinedDeviceID is the id of the device that comes of a request (auth.md §4.7).
func JoinedDeviceID(requestID string) string { return "dev_" + strings.TrimPrefix(requestID, "jrq_") }

// hashText is the SHA-256 of a text in hex, as ClaimSha256 and NumberSha256 have it.
func hashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Text is the statement's one written form: compact JSON in the order of the fields. The WebAuthn challenge is the
// SHA-256 of its bytes.
func (s JoinStatement) Text() string {
	b, _ := Marshal(s) // strings and numbers always encode
	return string(b)
}

// ParseJoinStatement reads a statement and refuses a text that Text does not write again byte for byte.
func ParseJoinStatement(text string) (JoinStatement, error) {
	var s JoinStatement
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		return JoinStatement{}, err
	}
	version := s.V == 1 && s.SealKey+s.NumberSha256 == "" || s.V == 2 && IsSealKey(s.SealKey) && len(s.NumberSha256) == 2*sha256.Size
	if s.Lunafold != "join" || !version || s.Text() != text {
		return JoinStatement{}, errors.New("not a yes for a new computer in its one form")
	}
	return s, nil
}
