package contract

import "encoding/json"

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
