package contract

// Types of contracts/schema/agents.json (agents.md).

// AuthKind (agents.json AuthKind, agents.md §3.6).
type AuthKind string

const (
	AuthSubscription  AuthKind = "subscription"
	AuthAPIKey        AuthKind = "api_key"
	AuthCloudProvider AuthKind = "cloud_provider"
	AuthOther         AuthKind = "other"
	AuthNone          AuthKind = "none"
)

// AgentAuthStatus (agents.md §3.6).
type AgentAuthStatus struct {
	Agent           string        `json:"agent"`
	Kind            AuthKind      `json:"kind"`
	Method          *string       `json:"method"`
	OK              bool          `json:"ok"`
	CLIVersion      *string       `json:"cliVersion"`
	AdapterVersion  *string       `json:"adapterVersion"`
	CredentialSetAt *int64        `json:"credentialSetAt"`
	LoginExpiresAt  *int64        `json:"loginExpiresAt"`
	Warnings        []WarningCode `json:"warnings"`
	CheckedAt       int64         `json:"checkedAt"`
}

// NpmPackage is one global npm package in the tooling manifest.
type NpmPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ToolingNode is the Node.js version in the tooling manifest.
type ToolingNode struct {
	Version string `json:"version"`
}

// ToolingManifest is tooling/manifest.json (agents.md §5).
type ToolingManifest struct {
	GeneratedAt       int64        `json:"generatedAt"`
	ClaudeCodeVersion *string      `json:"claudeCodeVersion"`
	Node              ToolingNode  `json:"node"`
	NpmGlobals        []NpmPackage `json:"npmGlobals"`
}

// AcpClientInfo is ACP clientInfo.
type AcpClientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

// AcpFSCapabilities is ACP clientCapabilities.fs.
type AcpFSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

// AcpAuthCapabilities is ACP clientCapabilities.auth.
type AcpAuthCapabilities struct {
	Terminal bool `json:"terminal"`
}

// AcpElicitationCapabilities is ACP clientCapabilities.elicitation (form mode only).
type AcpElicitationCapabilities struct {
	Form struct{} `json:"form"`
}

// AcpSessionCapabilities is ACP clientCapabilities.session.
type AcpSessionCapabilities struct {
	Compaction struct{} `json:"compaction"`
	Notices    struct{} `json:"notices"`
}

// AcpClientCapabilities is exactly what Lunafold advertises (agents.md §2.4).
type AcpClientCapabilities struct {
	FS          AcpFSCapabilities          `json:"fs"`
	Terminal    bool                       `json:"terminal"`
	Auth        AcpAuthCapabilities        `json:"auth"`
	Elicitation AcpElicitationCapabilities `json:"elicitation"`
	Session     AcpSessionCapabilities     `json:"session"`
}

// AcpInitializeParams is the ACP initialize request Lunafold sends (agents.md §2.4).
type AcpInitializeParams struct {
	ProtocolVersion    int                   `json:"protocolVersion"`
	ClientInfo         AcpClientInfo         `json:"clientInfo"`
	ClientCapabilities AcpClientCapabilities `json:"clientCapabilities"`
}

// NewAcpInitializeParams returns the initialize params for this Lunafold version.
func NewAcpInitializeParams(version string) AcpInitializeParams {
	return AcpInitializeParams{
		ProtocolVersion:    AcpProtocolVersion,
		ClientInfo:         AcpClientInfo{Name: ACPClientName, Title: ACPClientTitle, Version: version},
		ClientCapabilities: AcpClientCapabilities{},
	}
}
