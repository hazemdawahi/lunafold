package contract

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The list of agents (agent-profiles.md §11, D-728 to D-733): contracts/agent-list.json, of which agentlist/ holds a copy
// that a test keeps equal. It changes with a release, and nothing downloads one.

// AgentListFile is contracts/agent-list.json.
type AgentListFile struct {
	Registry string          `json:"registry"`
	Day      string          `json:"day"`
	LeftOut  []UnlistedAgent `json:"leftOut"`
	Agents   []ListedAgent   `json:"agents"`
}

// UnlistedAgent is an agent of the registry that is not in the list, and why. No screen shows it.
type UnlistedAgent struct {
	RegistryID string `json:"registryId"`
	Why        string `json:"why"`
	Page       string `json:"page,omitempty"`
}

// ListedAgent is one agent of the list. One of Npm and Archives is set.
type ListedAgent struct {
	Kind       string `json:"kind"`
	RegistryID string `json:"registryId"`
	Name       string `json:"name"`
	// PickerName is its name in a list, "" where Name is.
	PickerName string `json:"pickerName,omitempty"`
	Maker      string `json:"maker"`
	About      string `json:"about"`
	Page       string `json:"page"`
	License    string `json:"license"`
	Terms      string `json:"terms"`
	Version    string `json:"version"`
	// Says is the version that the agent names at its hello, "" where that is Version or none.
	Says     string                   `json:"says,omitempty"`
	Npm      *ListedNpm               `json:"npm,omitempty"`
	Archives map[string]ListedArchive `json:"archives,omitempty"` // by AgentSystem
	Args     []string                 `json:"args"`
	Env      map[string]string        `json:"env,omitempty"`
	// Systems are where this version passed the test. With none it is known, and offered nowhere.
	Systems []string `json:"systems"`
	// Modes are as the agent named them, the one it starts in by itself first. With none it has no modes.
	Modes  []ListedMode   `json:"modes"`
	SignIn []ListedSignIn `json:"signIn"`
	Job    *ListedJob     `json:"job,omitempty"`
}

// ListedNpm is one exact npm package. Its lockfile is agents/agentlist/locks/<kind>.json.
type ListedNpm struct {
	Package   string      `json:"package"`
	Integrity string      `json:"integrity"`
	Entry     string      `json:"entry"`
	Node      *ListedNode `json:"node,omitempty"`
}

// ListedNode are the versions of Node.js that run a package: Min and later, before Before when that is set.
type ListedNode struct {
	Min    string `json:"min"`
	Before string `json:"before,omitempty"`
}

// ListedArchive is one system's download: a .tar.gz, .tgz, .tar.bz2, .tbz2 or .zip by the end of the address's path, else
// the program itself, which is saved as Entry.
type ListedArchive struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Entry  string `json:"entry"`
}

// ListedMode is one mode. Asks is what the real job saw with this version, or, for a mode that asks less than before each
// change, what somebody read at its maker. Else it is "".
type ListedMode struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Asks ModeAsks `json:"asks,omitempty"`
}

const (
	// SignInAgent is signed in through ACP's authenticate.
	SignInAgent = "agent"
	// SignInTerminal is the agent's own program in a terminal, with Args behind its own and with Env. authenticate is never
	// sent for it.
	SignInTerminal = "terminal"
	// SignInCommand is the agent's own program in a terminal, with Args alone. The agent names no such way: somebody wrote it.
	SignInCommand = "command"
)

// ListedSignIn is a way to sign in.
type ListedSignIn struct {
	ID   string            `json:"id"`
	Name string            `json:"name"`
	Type string            `json:"type"`
	Args []string          `json:"args,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
}

// ListedJob is the last real job that passed.
type ListedJob struct {
	Day     string `json:"day"`
	Version string `json:"version"`
}

//go:embed agentlist/agent-list.json
var agentListFile []byte

var knownAgents = sync.OnceValue(func() []ListedAgent {
	var f AgentListFile
	if err := json.Unmarshal(agentListFile, &f); err != nil {
		panic("contract: agentlist/agent-list.json: " + err.Error())
	}
	return f.Agents
})

// AgentList are the agents of the list that passed the test on some system, in the order of lists. The slice is the
// caller's, its values are not.
func AgentList() []ListedAgent {
	return slices.DeleteFunc(slices.Clone(knownAgents()), func(a ListedAgent) bool { return len(a.Systems) == 0 })
}

// ListedAgentOf returns the agent of a kind, also one that passes the test nowhere now: its sessions keep their name.
func ListedAgentOf(kind string) (ListedAgent, bool) {
	i := slices.IndexFunc(knownAgents(), func(a ListedAgent) bool { return a.Kind == kind })
	if i < 0 {
		return ListedAgent{}, false
	}
	return knownAgents()[i], true
}

// AgentSystem is a computer's system in the list, from Go's GOOS and GOARCH.
func AgentSystem(goos, goarch string) string {
	if goarch == "amd64" {
		goarch = "x64"
	}
	return goos + "-" + goarch
}

// ofSystem is the end of a program's name that says what system it is for.
var ofSystem = regexp.MustCompile(`(-(linux|darwin|macos|windows)-(arm64|aarch64|x64|amd64|x86_64))?(\.exe)?$`)

// Command is what a person sees of how the agent is started, the same on every device and in every version.
func (a ListedAgent) Command() string {
	program := ""
	if a.Npm != nil {
		program = a.Npm.Package
	}
	for _, system := range []string{"linux-arm64", "linux-x64", "darwin-arm64", "darwin-x64", "windows-x64", "windows-arm64"} {
		if pin, ok := a.Archives[system]; ok && program == "" {
			program = ofSystem.ReplaceAllString(path.Base(pin.Entry), "")
		}
	}
	return strings.Join(append([]string{program}, a.Args...), " ")
}

var versionNumber = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?`)

// OtherVersion is the version number in what the agent says of itself, "" when it is the one that Lunafold installed or
// when there is none. With another one it is not that program: it changed itself, or it was a loader.
func (a ListedAgent) OtherVersion(said string) string {
	v := versionNumber.FindString(said)
	if v == cmp.Or(a.Says, versionNumber.FindString(a.Version)) {
		return ""
	}
	return v
}

// movesTheProgram are the variables that change which program runs, what it loads, where it writes or whom it trusts.
var movesTheProgram = regexp.MustCompile(`(?i)^((LD|DYLD|NODE|NPM|BUN|DENO|GIT|SSL|OPENSSL|XDG|LUNAFOLD)_.*|(PYTHON|PERL5|RUBY).*|.*JAVA_(TOOL_)?OPTIONS|.*_CA_.*|` +
	`(BASH_)?ENV|ZDOTDIR|(.*_)?(PATH|PATHEXT|HOME|USERPROFILE|DIR|TMPDIR|BIN|SHELL|BROWSER|EDITOR|VISUAL|PAGER|PROXY|URL|URI|HOST|ENDPOINT))$`)

// MovesTheProgram reports whether a variable is one that no row of the list and no way to sign in may set
// (https://agentclientprotocol.com/protocol/v1/authentication, "Launch safety").
func MovesTheProgram(name string) bool { return movesTheProgram.MatchString(name) }

// saysNothingAsks matches the name of a mode that may ask nobody. It is wider than asksNobody: what a listed agent's mode
// does is not proven.
var saysNothingAsks = regexp.MustCompile(`(?i)auto|unrestricted|unsafe|danger|skip`)

// offered reports whether a person may start a session in this mode: he answers what it asks, or nobody knows what it asks
// and nothing in its name says that it asks nobody.
func (m ListedMode) offered() bool {
	if m.Asks != "" {
		return m.Asks.Owner()
	}
	return !slices.ContainsFunc([]string{m.ID, m.Name}, func(s string) bool { return saysNothingAsks.MatchString(s) || knownNotToAsk(s) })
}

// Profile is what the general adapter runs the agent by (agent-profiles.md §11.3): basic, without settings and without a
// table for folder trust, so its first start in each folder waits for one yes.
func (a ListedAgent) Profile() AgentProfile {
	i := slices.IndexFunc(knownAgents(), func(k ListedAgent) bool { return k.Kind == a.Kind })
	p := AgentProfile{
		Kind: a.Kind, Name: a.Name, PickerName: a.PickerName, Maker: a.Maker, Order: 100 + int64(i), Level: AgentLevelBasic, Shown: true,
		ACP: ProfileACP{Args: a.Args, Env: a.Env}, Listed: &a,
	}
	if p.PickerName == "" {
		p.PickerName = a.Name
	}
	var ids []string
	for _, turn := range [][]ModeAsks{{ModeAsksChanges}, {""}, {ModeAsksCommands, ModeAsksSandbox, ModeAsksPlan}} { // one that is known to ask first
		for _, m := range a.Modes {
			if slices.Contains(turn, m.Asks) && m.offered() {
				name := m.Name
				if m.Asks == ModeAsksChanges && len(p.Modes) == 0 { // the agent's own word for it, "approve", reads as its opposite
					name = SessionModeName(DefaultSessionMode)
				}
				p.Modes = append(p.Modes, ProfileMode{ID: m.ID, Name: name, Asks: m.Asks})
				ids = append(ids, m.ID)
			}
		}
	}
	p.Phone = ProfilePhone{Laptop: ids, Machine: ids}
	return p
}

// WithoutModes reports whether the agent has no modes at all: its sessions start without one. That is another thing than an
// empty list of PhoneModes, which lets no session start.
func (p AgentProfile) WithoutModes() bool { return p.Listed != nil && len(p.Listed.Modes) == 0 }
