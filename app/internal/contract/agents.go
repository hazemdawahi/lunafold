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

// AgentSignInWay is how a person signs an agent in on a machine (agents.md §3.11): a page in the browser of his computer,
// or a page anywhere and a short code.
type AgentSignInWay string

const (
	SignInBrowser AgentSignInWay = "browser"
	SignInCode    AgentSignInWay = "code"
)

// AgentSignInWhy is why a sign-in ended without a login. A reader takes a word it does not know as failed.
type AgentSignInWhy string

const (
	SignInLeft         AgentSignInWhy = "left"
	SignInRefused      AgentSignInWhy = "refused"
	SignInRanOut       AgentSignInWhy = "ran_out"
	SignInNoNetwork    AgentSignInWhy = "no_network"
	SignInCodeOff      AgentSignInWhy = "code_off"
	SignInNotInstalled AgentSignInWhy = "not_installed"
	SignInFailed       AgentSignInWhy = "failed"
)

// AgentSignInLineType is the t of an AgentSignInLine. A line with another one is left out.
type AgentSignInLineType string

const (
	SignInLineHello    AgentSignInLineType = "hello"    // from the computer, as the next two
	SignInLineAnswer   AgentSignInLineType = "answer"   //
	SignInLineCancel   AgentSignInLineType = "cancel"   //
	SignInLineOpen     AgentSignInLineType = "open"     // from the container, as all below
	SignInLineCode     AgentSignInLineType = "code"     //
	SignInLineAnswered AgentSignInLineType = "answered" //
	SignInLineDone     AgentSignInLineType = "done"     //
)

// AgentSignInLine is one line between the two halves of a sign-in on a machine (agents.md §3.11), the union of its types.
type AgentSignInLine struct {
	T      AgentSignInLineType `json:"t"`
	V      *int64              `json:"v,omitzero"`      // hello: 1
	Way    AgentSignInWay      `json:"way,omitempty"`   // hello
	Query  string              `json:"query,omitempty"` // answer
	URL    string              `json:"url,omitempty"`   // open, code
	Code   string              `json:"code,omitempty"`  // code
	EndsAt *int64              `json:"endsAt,omitzero"` // code, by the machine's clock
	Status *int64              `json:"status,omitzero"` // answered
	OK     *bool               `json:"ok,omitzero"`     // done
	Why    AgentSignInWhy      `json:"why,omitempty"`   // done without a login
}

// NpmPackage is one global npm package in the tooling manifest.
type NpmPackage struct {
	Name    string     `json:"name"`
	Version string     `json:"version"`
	Source  ToolSource `json:"source,omitempty"`
}

// ToolSource says whether a tool came from npm's public registry (agents.md §5.1); empty: not known.
type ToolSource string

const (
	ToolPublic ToolSource = "public"
	ToolOther  ToolSource = "other"
)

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
	Git               *GitAuthor   `json:"git,omitempty"`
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
