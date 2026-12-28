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
	// State is empty from a device without CapabilityAgents: OK then says all that is known (agents.md §3.12).
	State AgentState `json:"state,omitempty"`
	// Problem is why it is failed or unsupported, or why the last sign-in did not work: never words of the agent.
	Problem AgentProblem `json:"problem,omitempty"`
	// Modes are the modes the agent has on this device; nil while they are not known.
	Modes []AgentModeName `json:"modes,omitempty"`
	// PhoneModes are the modes in which a web page may start it here, a session's first one first; empty: from no page.
	PhoneModes []string `json:"phoneModes,omitzero"`
	// SignIn are the ways to sign in that work on this device.
	SignIn []AgentSignInMethod `json:"signIn,omitempty"`
	// SigningIn: a sign-in runs and waits for the person. nil: none does.
	SigningIn *bool `json:"signingIn,omitempty"`
	// Name is the name of an agent the person added with a file (agent-profiles.md §8); empty for any other.
	Name string `json:"name,omitempty"`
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

// AgentState is where an agent stands on a device. A reader takes a value it does not know as AgentFailed.
type AgentState string

const (
	AgentInstalling  AgentState = "installing"
	AgentReady       AgentState = "ready"
	AgentNeedsSignIn AgentState = "sign_in"
	AgentFailed      AgentState = "failed"
	AgentUnsupported AgentState = "unsupported"
)

// AgentProblem is why an agent cannot be used on a device (agents.md §3.12). A reader takes one it does not know as
// ProblemOther.
type AgentProblem string

const (
	ProblemNoBuild        AgentProblem = "no_build"
	ProblemOutdated       AgentProblem = "outdated"
	ProblemNodeMissing    AgentProblem = "node_missing"
	ProblemDiskFull       AgentProblem = "disk_full"
	ProblemDownloadFailed AgentProblem = "download_failed"
	ProblemNoAnswer       AgentProblem = "no_answer"
	ProblemWrongVersion   AgentProblem = "wrong_version"
	ProblemProgramTooOld  AgentProblem = "program_too_old"
	ProblemProgramTooNew  AgentProblem = "program_too_new"
	ProblemNoMode         AgentProblem = "no_mode"
	ProblemOwnFileWrong   AgentProblem = "own_file_wrong"
	ProblemSignInFailed   AgentProblem = "sign_in_failed"
	ProblemOther          AgentProblem = "other"
)

// AgentModeName is a mode of an agent, with the name people read.
type AgentModeName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AgentSignInMethod is one way to sign in to an agent on a device; its ID is the methodId of AgentSignInMsg.
type AgentSignInMethod struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Where is OpensHere or OpensTerminal.
	Where string `json:"where"`
}

const (
	OpensHere     = "here"     // the agent opens the maker's page on that computer by itself
	OpensTerminal = "terminal" // it asks in a terminal window
)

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
	// What a new computer gets ready with (environment.md §11.1, §11.2, §11.7). Homebrew is nil on a computer without it.
	Homebrew  *HomebrewList    `json:"homebrew,omitempty"`
	Runtimes  []Runtime        `json:"runtimes,omitempty"`
	Installed []InstalledLock  `json:"installed,omitempty"`
	Databases []ListedDatabase `json:"databases,omitempty"`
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
