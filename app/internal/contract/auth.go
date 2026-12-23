package contract

import (
	"encoding/json"
	"errors"
)

// Types of contracts/schema/auth.json (auth.md).

// Passkey (auth.md §3).
type Passkey struct {
	PasskeyID  string   `json:"passkeyId"`
	Name       string   `json:"name"`
	CreatedAt  int64    `json:"createdAt"`
	LastUsedAt *int64   `json:"lastUsedAt"`
	BackedUp   bool     `json:"backedUp"`
	DeviceType string   `json:"deviceType"` // "singleDevice" or "multiDevice"
	Transports []string `json:"transports"`
}

// WebSession (auth.md §3).
type WebSession struct {
	WebSessionID string `json:"webSessionId"`
	CreatedAt    int64  `json:"createdAt"`
	LastUsedAt   int64  `json:"lastUsedAt"`
	ExpiresAt    int64  `json:"expiresAt"`
	PasskeyID    string `json:"passkeyId"`
	UserAgent    string `json:"userAgent"`
	Current      bool   `json:"current"`
	// StepUpAt is the last step-up passkey assertion in this session (auth.md §4.4).
	StepUpAt *int64 `json:"stepUpAt,omitempty"`
}

// AppPassword (auth.md §5). Spaces is nil (null) for all spaces.
type AppPassword struct {
	AppPasswordID string   `json:"appPasswordId"`
	Name          string   `json:"name"`
	Hint          string   `json:"hint"`
	Spaces        []string `json:"spaces"`
	ReadOnly      bool     `json:"readOnly"`
	CreatedAt     int64    `json:"createdAt"`
	LastUsedAt    *int64   `json:"lastUsedAt"`
}

// OwnerYesStatement is what the owner's passkey signs, parsed (auth.md §4.5, D-371). Text writes its one form.
type OwnerYesStatement struct {
	Lunafold     string `json:"lunafold"` // "owner-yes"
	V            int    `json:"v"`        // 1
	DeploymentID string `json:"deploymentId"`
	// PasskeyID is the passkey that signs.
	PasskeyID string `json:"passkeyId"`
	// Modes maps an agent kind to the permission modes the yes covers.
	Modes map[string][]string `json:"modes"`
	// At is epoch ms: a yes that was taken back, and every older one, never counts again.
	At int64 `json:"at"`
	// Nonce is 32 random bytes, base64url.
	Nonce string `json:"nonce"`
}

// Text is the statement's one written form: compact JSON in the order of the fields, agents sorted by name. The WebAuthn
// challenge is the SHA-256 of its bytes.
func (s OwnerYesStatement) Text() string {
	b, _ := Marshal(s) // strings, numbers and maps of them always encode
	return string(b)
}

// ParseOwnerYesStatement reads a statement and refuses a text that Text does not write again byte for byte: another kind
// or version, a repeated or unknown key, a key in another case, other spacing.
func ParseOwnerYesStatement(text string) (OwnerYesStatement, error) {
	var s OwnerYesStatement
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		return OwnerYesStatement{}, err
	}
	if s.Lunafold != "owner-yes" || s.V != 1 || s.Text() != text {
		return OwnerYesStatement{}, errors.New("not the owner's yes in its one form")
	}
	return s, nil
}

// OwnerYes is the owner's yes to OwnerYesModes: the statement as it was signed, and the parts of the WebAuthn assertion
// over its hash, base64url (auth.md §4.5).
type OwnerYes struct {
	Statement         string `json:"statement"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
}

// OwnerPasskey is a passkey's public key as SubjectPublicKeyInfo (DER), base64url: P-256, Ed25519 or RSA.
type OwnerPasskey struct {
	PasskeyID string `json:"passkeyId"`
	PublicKey string `json:"publicKey"`
}

// OwnerProof is what a device needs to check the owner's yes itself (auth.md §4.5, D-372, D-373).
type OwnerProof struct {
	// Passkeys are the deployment's, and the one that signed the yes that stands.
	Passkeys []OwnerPasskey `json:"passkeys"`
	// Yes is nil when none was given or the owner took it back.
	Yes *OwnerYes `json:"yes"`
	// EndedAt comes while Yes is nil: no yes given at or before that time (its statement's At) counts any more. Nil from
	// a router that does not say.
	EndedAt *int64 `json:"endedAt,omitzero"`
}

// PublicKeyCredentialRpEntity is WebAuthn rp.
type PublicKeyCredentialRpEntity struct {
	Name string `json:"name"`
	ID   string `json:"id,omitempty"`
}

// PublicKeyCredentialUserEntityJSON is WebAuthn user (base64url id).
type PublicKeyCredentialUserEntityJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

// PublicKeyCredentialParameters is one WebAuthn pubKeyCredParams item.
type PublicKeyCredentialParameters struct {
	Alg  int64  `json:"alg"`
	Type string `json:"type"` // "public-key"
}

// PublicKeyCredentialCreationOptionsJSON is the WebAuthn registration options JSON.
type PublicKeyCredentialCreationOptionsJSON struct {
	RP                     PublicKeyCredentialRpEntity       `json:"rp"`
	User                   PublicKeyCredentialUserEntityJSON `json:"user"`
	Challenge              string                            `json:"challenge"`
	PubKeyCredParams       []PublicKeyCredentialParameters   `json:"pubKeyCredParams"`
	Timeout                *int64                            `json:"timeout,omitzero"`
	ExcludeCredentials     []json.RawMessage                 `json:"excludeCredentials,omitzero"`
	AuthenticatorSelection json.RawMessage                   `json:"authenticatorSelection,omitzero"`
	Attestation            string                            `json:"attestation,omitempty"`
}

// PublicKeyCredentialRequestOptionsJSON is the WebAuthn authentication options JSON.
type PublicKeyCredentialRequestOptionsJSON struct {
	Challenge        string            `json:"challenge"`
	Timeout          *int64            `json:"timeout,omitzero"`
	RPID             string            `json:"rpId,omitempty"`
	AllowCredentials []json.RawMessage `json:"allowCredentials,omitzero"`
	UserVerification string            `json:"userVerification,omitempty"`
}

// RegistrationResponseJSON is the WebAuthn registration response JSON.
type RegistrationResponseJSON struct {
	ID                      string          `json:"id"`
	RawID                   string          `json:"rawId"`
	Response                json.RawMessage `json:"response"`
	Type                    string          `json:"type"` // "public-key"
	ClientExtensionResults  json.RawMessage `json:"clientExtensionResults"`
	AuthenticatorAttachment string          `json:"authenticatorAttachment,omitempty"`
}

// AuthenticationResponseJSON is the WebAuthn authentication response JSON.
type AuthenticationResponseJSON struct {
	ID                      string          `json:"id"`
	RawID                   string          `json:"rawId"`
	Response                json.RawMessage `json:"response"`
	Type                    string          `json:"type"` // "public-key"
	ClientExtensionResults  json.RawMessage `json:"clientExtensionResults"`
	AuthenticatorAttachment string          `json:"authenticatorAttachment,omitempty"`
}
