package contract

import (
	"cmp"
	"embed"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Agent profiles (agent-profiles.md, D-460 to D-479): everything Lunafold knows about an agent that is data. The files
// are contracts/agent-profiles/<kind>.json; agentprofiles/ holds their copies, which a test keeps equal.

// AgentLevel is the most a kind may reach (agent-profiles.md §3).
type AgentLevel string

const (
	// AgentLevelFull moves the agent's own session files.
	AgentLevelFull AgentLevel = "full"
	// AgentLevelBasic keeps Lunafold's own record of a session and moves it as text.
	AgentLevelBasic AgentLevel = "basic"
)

// ModeAsks is what an agent asks the owner before, in one of its modes (agent-profiles.md §4).
type ModeAsks string

const (
	// ModeAsksChanges asks before it changes a file or runs a command that can change something.
	ModeAsksChanges ModeAsks = "changes"
	// ModeAsksCommands edits the folder's files with no question and asks before a command.
	ModeAsksCommands ModeAsks = "commands"
	// ModeAsksSandbox edits and runs commands inside the agent's own sandbox and asks before it leaves it.
	ModeAsksSandbox ModeAsks = "sandbox"
	// ModeAsksPlan changes no file; a command asks or is refused.
	ModeAsksPlan ModeAsks = "plan"
	// ModeAsksModel lets a model answer in the owner's place.
	ModeAsksModel ModeAsks = "model"
	// ModeAsksNever asks nothing.
	ModeAsksNever ModeAsks = "never"
)

// Owner reports whether the owner answers what the agent asks in such a mode; an unknown value does not count.
func (a ModeAsks) Owner() bool {
	return a == ModeAsksChanges || a == ModeAsksCommands || a == ModeAsksSandbox || a == ModeAsksPlan
}

// AgentProfile is contracts/agent-profiles/<kind>.json, an agent the person added (Own is then set), or one of the list
// (Listed is then set).
type AgentProfile struct {
	Kind         string              `json:"kind"`
	Name         string              `json:"name"`
	PickerName   string              `json:"pickerName"`
	Maker        string              `json:"maker"`
	About        string              `json:"about"`             // one line, in Lunafold's words
	Page         string              `json:"page"`              // the maker's
	Systems      []string            `json:"systems,omitempty"` // where it runs; none: on every system
	Note         string              `json:"note,omitempty"`
	Models       string              `json:"models"` // whose: "maker", or "any" that the person chose in it
	Order        int64               `json:"order"`
	Level        AgentLevel          `json:"level"`
	Shown        bool                `json:"shown"`
	Find         ProfileFind         `json:"find"`
	ACP          ProfileACP          `json:"acp"`
	Install      ProfileInstall      `json:"install"`
	SignIn       ProfileSignIn       `json:"signIn"`
	ToolServer   *ProfileToolServer  `json:"toolServer,omitempty"`
	Home         ProfileHome         `json:"home"`
	Settings     *ProfileSettings    `json:"settings,omitempty"`
	Modes        []ProfileMode       `json:"modes"`
	Phone        ProfilePhone        `json:"phone"`
	Sessions     ProfileSessions     `json:"sessions"`
	Instructions ProfileInstructions `json:"instructions"`
	Skills       ProfileSkills       `json:"skills"`
	ReadsMcpJSON bool                `json:"readsMcpJson"`
	ProjectFiles ProfileProjectFiles `json:"projectFiles"`
	Trust        *ProfileTrust       `json:"trust,omitempty"`
	ToolPathKeys []string            `json:"toolPathKeys"`
	Cost         string              `json:"cost"`
	Sources      []ProfileSource     `json:"sources"`
	NotProved    []ProfileGap        `json:"notProved"`

	Own    *OwnAgentProfile `json:"-"`
	Listed *ListedAgent     `json:"-"`
}

// ProfileFind is how a device finds the agent's own program and which versions it takes.
type ProfileFind struct {
	Commands []string `json:"commands"`
	// Folders are where the maker's own installer puts the program; they count after the PATH.
	Folders     []string `json:"folders,omitempty"`
	VersionArgs []string `json:"versionArgs"`
	MinVersion  string   `json:"minVersion"`
	TestedUpTo  string   `json:"testedUpTo"`
}

// ProfileACP is how the agent is started as an ACP agent.
type ProfileACP struct {
	Args       []string          `json:"args"`
	Adapter    *ProfileNpmPin    `json:"adapter,omitempty"`
	CLIEnv     string            `json:"cliEnv,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	MachineEnv map[string]string `json:"machineEnv,omitempty"`
	NeverSet   []string          `json:"neverSet,omitempty"`
}

// ProfileNpmPin is one exact npm package. Lockfile is the repository's folder that pins it, "" until it is committed.
type ProfileNpmPin struct {
	Package   string `json:"package"`
	Version   string `json:"version"`
	Integrity string `json:"integrity"`
	Entry     string `json:"entry"`
	Lockfile  string `json:"lockfile,omitempty"`
}

// ProfileInstall is how the agent gets on a laptop and on a machine.
type ProfileInstall struct {
	Laptop  ProfileLaptopInstall  `json:"laptop"`
	Machine ProfileMachineInstall `json:"machine"`
}

// ProfileLaptopInstall is the maker's own install command per system and its page. Archives are Lunafold's own copy on a
// computer, by AgentSystem; a Linux computer takes that of a machine.
type ProfileLaptopInstall struct {
	Unix     string                       `json:"unix"`
	Windows  *string                      `json:"windows"`
	Docs     string                       `json:"docs"`
	Archives map[string]ProfileArchivePin `json:"archives,omitempty"`
}

// ProfileMachineInstall is the pinned copy a machine installs: one of Npm and Archives.
type ProfileMachineInstall struct {
	Version  string           `json:"version"`
	Npm      *ProfileNpmPin   `json:"npm,omitempty"`
	Archives *ProfileArchives `json:"archives,omitempty"`
}

// ProfileArchives are the archives per processor.
type ProfileArchives struct {
	AMD64 ProfileArchivePin `json:"amd64"`
	ARM64 ProfileArchivePin `json:"arm64"`
}

// ProfileArchivePin is one archive with its checksum.
type ProfileArchivePin struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Entry  string `json:"entry"`
}

// ProfileSignIn is how the agent signs in. Status nil: signed in when Lunafold holds a key for one of Ways.
type ProfileSignIn struct {
	Status           *ProfileStatusCommand `json:"status"`
	Ways             []ProfileSignInWay    `json:"ways"`
	SecretEnv        []string              `json:"secretEnv"`
	RefusedProviders []string              `json:"refusedProviders,omitempty"`
}

// ProfileStatusCommand is the agent's own status command. SignedIn is "exit_0" or "lists_model".
type ProfileStatusCommand struct {
	Args     []string `json:"args"`
	SignedIn string   `json:"signedIn"`
}

// ProfileSignInWay is one way to sign in: "own_login" with Args, or "api_key" with Env. Note is what the person must know
// before he signs in like this, shown beside it.
type ProfileSignInWay struct {
	Way    string       `json:"way"`
	On     []DeviceKind `json:"on"`
	Args   []string     `json:"args,omitempty"`
	Env    string       `json:"env,omitempty"`
	Prefix string       `json:"prefix,omitempty"`
	Refuse []string     `json:"refuse,omitempty"`
	Note   string       `json:"note,omitempty"`
	Terms  string       `json:"terms"`
}

// keyForm is what every maker's keys are made of. So nothing that a paste brings along, such as a space, a quote or NAME=,
// can hide how a value starts.
var keyForm = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+$`)

// Takes reports whether a pasted value can be a key for this way: it starts as the maker's keys do, and not as another's.
func (w ProfileSignInWay) Takes(key string) bool {
	return w.Way == "api_key" && keyForm.MatchString(key) && strings.HasPrefix(key, w.Prefix) &&
		!slices.ContainsFunc(w.Refuse, func(start string) bool { return strings.HasPrefix(key, start) })
}

// ProfileToolServer is how the agent's own command takes a tool server and gives it back: the words before the server's name
// (config.md §7).
type ProfileToolServer struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
}

// ProfileHome is the agent's own folder and the files with its credentials (a path, or a pattern with *).
type ProfileHome struct {
	Dir             string   `json:"dir"`
	DirEnv          string   `json:"dirEnv,omitempty"`
	CredentialFiles []string `json:"credentialFiles"`
}

// ProfileSettings is what Lunafold gives the agent at every start, never written into the person's files. CheckArgs make
// the agent print the rules in force, with which a laptop proves that a version takes these settings. Rules is the text of
// a second file, in the agent's own language: what it asks before, whatever a project says.
type ProfileSettings struct {
	Value     json.RawMessage       `json:"value"`
	CheckArgs []string              `json:"checkArgs,omitempty"`
	Rules     string                `json:"rules,omitempty"`
	Laptop    ProfileDeviceSettings `json:"laptop"`
	Machine   ProfileDeviceSettings `json:"machine"`
}

// ProfileDeviceSettings is how one kind of device hands the settings over: the text of Env, or a File, with the Rules in
// RulesFile. StateEnv are variables that name a file of the agent's own in Lunafold's folder for it, by the file's name.
type ProfileDeviceSettings struct {
	Env       string            `json:"env,omitempty"`
	HomeEnv   string            `json:"homeEnv,omitempty"`
	File      string            `json:"file,omitempty"`
	RulesFile string            `json:"rulesFile,omitempty"`
	Links     []string          `json:"links,omitempty"`
	StateEnv  map[string]string `json:"stateEnv,omitempty"`
	Add       json.RawMessage   `json:"add,omitempty"`
}

// ProfileMode is one of the agent's modes.
type ProfileMode struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Asks ModeAsks `json:"asks"`
}

// ProfilePhone lists the modes a web page may start a session in or pick, the default first.
type ProfilePhone struct {
	Laptop  []string `json:"laptop"`
	Machine []string `json:"machine"`
}

// ProfileSessions is how the agent keeps its sessions, and whether Lunafold moves those files.
type ProfileSessions struct {
	Store    string `json:"store"`
	Portable bool   `json:"portable"`
}

// ProfileInstructions are the instruction files the agent reads.
type ProfileInstructions struct {
	Project  []string `json:"project"`
	Fallback []string `json:"fallback,omitempty"`
	User     string   `json:"user"`
}

// ProfileSkills are the skill folders the agent reads.
type ProfileSkills struct {
	Project []string `json:"project"`
	User    []string `json:"user"`
}

// ProfileProjectFiles are the agent's files in a project: synced even when git ignores them, and protected.
type ProfileProjectFiles struct {
	ForceInclude []string `json:"forceInclude"`
	Protect      []string `json:"protect"`
}

// ProfileTrust is what a basic agent's folder trust list is made of (agent-profiles.md §5).
type ProfileTrust struct {
	Files        []ProfileTrustFiles  `json:"files"`
	WithoutItems *ProfileWithoutItems `json:"withoutItems,omitempty"`
	Grant        *ProfileTrustGrant   `json:"grant,omitempty"`
}

// ProfileWithoutItems is how the agent starts in a folder whose files list nothing: Env turns the project's settings off.
// Instructions and Skills are the keys of the settings that then take the paths of the project's instruction files and of
// its skill folders.
type ProfileWithoutItems struct {
	Env          map[string]string `json:"env"`
	Instructions string            `json:"instructions,omitempty"`
	Skills       string            `json:"skills,omitempty"`
}

// ProfileTrustFiles are project files that can make the agent run something: Group, or Keys and Skip, or Env. A key of Keys
// or Skip is one of the file's, or key.entry.
type ProfileTrustFiles struct {
	Paths []string              `json:"paths"`
	Up    bool                  `json:"up,omitempty"`
	Group TrustGroup            `json:"group,omitempty"`
	Keys  map[string]TrustGroup `json:"keys,omitempty"`
	Skip  []string              `json:"skip,omitempty"`
	Env   bool                  `json:"env,omitempty"`
}

// ProfileTrustGrant is the agent's own list of trusted folders, which Lunafold fills after its gate.
type ProfileTrustGrant struct {
	Env   string `json:"env"`
	Value string `json:"value"`
}

// ProfileSource is where the values of Fields come from.
type ProfileSource struct {
	Fields []string `json:"fields"`
	URL    string   `json:"url"`
	Read   string   `json:"read"`
	How    string   `json:"how"`
}

// ProfileGap is a field nobody proved yet, and what settles it.
type ProfileGap struct {
	Field string `json:"field"`
	Check string `json:"check"`
}

// OwnAgentProfile is ~/.lunafold/agents/<name>.json: an agent the person added on this laptop (agent-profiles.md §8).
type OwnAgentProfile struct {
	Name          string            `json:"name"`
	Command       []string          `json:"command"`
	ModesThatAsk  []string          `json:"modesThatAsk"`
	Login         []string          `json:"login,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	SettingsFiles []string          `json:"settingsFiles,omitempty"`
}

//go:embed agentprofiles/*.json
var agentProfileFiles embed.FS

var shippedProfiles = sync.OnceValue(func() []AgentProfile {
	files, err := agentProfileFiles.ReadDir("agentprofiles")
	if err != nil {
		panic(err)
	}
	var out []AgentProfile
	for _, f := range files {
		raw, err := agentProfileFiles.ReadFile("agentprofiles/" + f.Name())
		if err != nil {
			panic(err)
		}
		var p AgentProfile
		if err := json.Unmarshal(raw, &p); err != nil {
			panic(fmt.Sprintf("contract: agentprofiles/%s: %v", f.Name(), err))
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b AgentProfile) int { return int(a.Order - b.Order) })
	return out
})

// AgentProfiles are the profiles this release ships, in the order of lists. The slice is the caller's, its values are not.
func AgentProfiles() []AgentProfile { return slices.Clone(shippedProfiles()) }

// AgentProfileOf returns the shipped profile of kind.
func AgentProfileOf(kind string) (AgentProfile, bool) {
	ps := shippedProfiles()
	i := slices.IndexFunc(ps, func(p AgentProfile) bool { return p.Kind == kind })
	if i < 0 {
		return AgentProfile{}, false
	}
	return ps[i], true
}

// AgentName is an agent's name in a sentence; a kind this release does not know is its own name.
func AgentName(kind string) string {
	if p, ok := AgentProfileOf(kind); ok {
		return p.Name
	}
	if a, ok := ListedAgentOf(kind); ok {
		return a.Name
	}
	return kind
}

// HeldByAgent is what a terminal of the agent own says when err, a lease_held, names the agent that has its conversation now
// (agents.md §4.4), "" for any other error.
func HeldByAgent(err error, own string) string {
	e, ok := errors.AsType[*Error](err)
	if !ok || e.Code != CodeLeaseHeld {
		return ""
	}
	agent, _ := e.Details["agent"].(string)
	next, _ := e.Details["sessionId"].(string)
	return GoesOnWith(own, agent, next)
}

// GoesOnWith is that text for agent, "" without one. next is the session that goes on, when the router said it.
func GoesOnWith(own, agent, next string) string {
	switch {
	case agent == "":
		return ""
	case agent == own && next != "" && !strings.HasPrefix(next, IDPrefixSessionRequest):
		return fmt.Sprintf(`Lunafold: this session goes on in another one. Exit, then run "lunafold %s --resume %s" to continue here.`, own, next)
	}
	return fmt.Sprintf("Lunafold: you picked %s for this session. To write with %s again, pick it in the app.", PickedName(agent), PickedName(own))
}

// PickedName is an agent's name as the app's lists show it; a kind this release does not know is its own name.
func PickedName(kind string) string {
	if p, ok := AgentProfileOf(kind); ok {
		return p.PickerName
	}
	if a, ok := ListedAgentOf(kind); ok {
		return a.Profile().PickerName
	}
	return kind
}

// On reports an agent that works without an Add, so setup looks for it (agent-profiles.md §1): a shipped one that every
// machine has, and one of the person's own file.
func (p AgentProfile) On() bool { return p.Shown && (p.Level == AgentLevelFull || p.Own != nil) }

// Mode returns the profile's mode id; ok is false for a mode the profile does not list, which is never offered.
func (p AgentProfile) Mode(id string) (m ProfileMode, ok bool) {
	i := slices.IndexFunc(p.Modes, func(m ProfileMode) bool { return m.ID == id })
	if i < 0 {
		return ProfileMode{}, false
	}
	return p.Modes[i], true
}

// PhoneModes are the modes a web page may use on such a device, the default first; none: no session from there.
func (p AgentProfile) PhoneModes(on DeviceKind) []string {
	if on == DeviceMachine {
		return p.Phone.Machine
	}
	return p.Phone.Laptop
}

// SettingsFor returns how such a device hands Lunafold's settings to the agent, and their JSON text; ok is false for an
// agent without settings.
func (p AgentProfile) SettingsFor(on DeviceKind) (d ProfileDeviceSettings, text []byte, ok bool) {
	if p.Settings == nil {
		return d, nil, false
	}
	if d = p.Settings.Laptop; on == DeviceMachine {
		d = p.Settings.Machine
	}
	var value, add map[string]json.RawMessage
	if json.Unmarshal(p.Settings.Value, &value) != nil || (len(d.Add) > 0 && json.Unmarshal(d.Add, &add) != nil) {
		return d, nil, false
	}
	maps.Copy(value, add)
	text, err := Marshal(value)
	return d, text, err == nil
}

// SettingsFiles are the files that hold Lunafold's settings on such a device, by their path: below the home folder that a
// laptop makes for the agent, root's own on a machine.
func (p AgentProfile) SettingsFiles(on DeviceKind) map[string][]byte {
	files := map[string][]byte{}
	if d, text, ok := p.SettingsFor(on); ok && d.File != "" {
		files[d.File] = text
		if d.RulesFile != "" {
			files[d.RulesFile] = []byte(p.Settings.Rules)
		}
	}
	return files
}

// OwnAgentPrefix starts the kind of every agent the person added, so it never meets a shipped one.
const OwnAgentPrefix = "my"

var (
	ownAgentFile = regexp.MustCompile(`^([a-z0-9]{1,30})\.json$`)
	ownAgentName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9 ._-]{0,62}[A-Za-z0-9._-])?$`)
	// otherSpeaker is a name that a screen or a handover gives to somebody else, also with a digit or "_" beside it.
	otherSpeaker = regexp.MustCompile(`(?i)(^|[^a-z])(user|lunafold)([^a-z]|$)`)
	envName      = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	secretName   = regexp.MustCompile(`KEY$|TOKEN|SECRET|PASSW(OR)?D|CREDENTIAL|AUTH|COOKIE`)
	// asksNobody is how agents name a mode that asks nothing.
	asksNobody = regexp.MustCompile(`(?i)yolo|bypass|full.?access|dont.?ask|(auto|always).?approve`)
	windowsAbs = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

// OwnAgent reads the file of an agent the person added and returns its profile (agent-profiles.md §8). file is the name of
// the file; the kind is OwnAgentPrefix and that name. The file can only say what this function takes: another field, a mode
// known not to ask, a credential or a path out of the project makes the whole file count as wrong. A person reads such a file
// before he adds it, so it must not hold more than one sees: a field that comes twice or in another case is wrong too.
func OwnAgent(file string, data []byte) (AgentProfile, error) {
	m := ownAgentFile.FindStringSubmatch(file)
	if m == nil {
		return AgentProfile{}, ownAgentError("the file's name must be small letters and digits, then .json")
	}
	if len(data) > OwnAgentFileMaxBytes {
		return AgentProfile{}, ownAgentError(fmt.Sprintf("the file is over %d bytes", OwnAgentFileMaxBytes))
	}
	var o OwnAgentProfile
	if err := jsonv2.Unmarshal(data, &o, jsonv2.RejectUnknownMembers(true)); err != nil {
		var value *jsonv2.SemanticError
		var syntax *jsontext.SyntacticError
		switch errors.As(err, &value); {
		case errors.Is(err, jsonv2.ErrUnknownName):
			return AgentProfile{}, ownAgentError(fmt.Sprintf("unknown field %q", value.JSONPointer.LastToken()))
		case value != nil:
			field, _, _ := strings.Cut(strings.TrimPrefix(string(value.JSONPointer), "/"), "/")
			return AgentProfile{}, ownAgentError(cmp.Or(field, "the file") + " has the wrong kind of value")
		case errors.As(err, &syntax) && errors.Is(err, jsontext.ErrDuplicateName):
			return AgentProfile{}, ownAgentError(syntax.JSONPointer.LastToken() + " is there twice")
		}
		return AgentProfile{}, ownAgentError(strings.TrimPrefix(err.Error(), "jsontext: "))
	}
	if err := o.check(); err != "" {
		return AgentProfile{}, ownAgentError(err)
	}
	p := AgentProfile{
		Kind: OwnAgentPrefix + m[1], Name: o.Name, PickerName: o.Name, Order: 1000, Level: AgentLevelBasic, Shown: true,
		Find: ProfileFind{Commands: o.Command[:1]}, ACP: ProfileACP{Args: o.Command[1:], Env: o.Env},
		Phone: ProfilePhone{Laptop: o.ModesThatAsk}, Trust: &ProfileTrust{}, Own: &o,
	}
	for _, id := range o.ModesThatAsk {
		p.Modes = append(p.Modes, ProfileMode{ID: id, Name: id, Asks: ModeAsksChanges})
	}
	if len(o.SettingsFiles) > 0 {
		p.Trust.Files = []ProfileTrustFiles{{Paths: o.SettingsFiles, Group: TrustApprovals}}
	}
	return p, nil
}

func ownAgentError(message string) *Error { return NewError(CodeInvalidRequest, message) }

// check returns what is wrong with the file, "" for nothing.
func (o *OwnAgentProfile) check() string {
	if !ownAgentName.MatchString(o.Name) || otherSpeaker.MatchString(o.Name) {
		return "name must be 1 to 64 of the letters a to z, digits, spaces and . _ -, and must not say user or Lunafold"
	}
	for _, p := range shippedProfiles() {
		if name := lettersOf(o.Name); name == lettersOf(p.Name) || name == lettersOf(p.PickerName) {
			return "name is the name of an agent that Lunafold ships"
		}
	}
	if bad := argvProblem(o.Command); bad != "" {
		return "command " + bad
	}
	if name := shippedProgram(o.Command); name != "" {
		return "command starts " + name + ", which Lunafold ships: this file would start it without the settings that make it ask"
	}
	if bad := argvProblem(o.Login); o.Login != nil && bad != "" {
		return "login " + bad
	}
	if len(o.ModesThatAsk) == 0 || len(o.ModesThatAsk) > 8 {
		return "modesThatAsk must name 1 to 8 modes: an agent without one that asks you does not start from the phone"
	}
	for i, id := range o.ModesThatAsk {
		if id == "" || len(id) > 64 || slices.Contains(o.ModesThatAsk[:i], id) {
			return "modesThatAsk must hold different mode ids of 1 to 64 characters"
		}
		if knownNotToAsk(id) {
			return "modesThatAsk names " + id + ", a mode that does not ask you"
		}
	}
	if len(o.Env) > 32 {
		return "env holds over 32 variables"
	}
	for _, name := range slices.Sorted(maps.Keys(o.Env)) {
		switch {
		case !envName.MatchString(name) || strings.HasPrefix(name, "LUNAFOLD_"):
			return "env cannot set " + name
		case secretName.MatchString(name) || HoldsAgentCredential(name):
			return "env cannot hold a credential (" + name + "): sign in with the agent itself"
		case len(o.Env[name]) > 256 || strings.ContainsRune(o.Env[name], 0):
			return "the value of " + name + " is not plain text of at most 256 bytes"
		}
	}
	if len(o.SettingsFiles) > 32 {
		return "settingsFiles holds over 32 files"
	}
	for _, f := range o.SettingsFiles {
		if f == "" || len(f) > 256 || f[0] == '/' || f[0] == '~' || strings.ContainsAny(f, "\\\x00") || path.Clean(f) != f || f == ".." || strings.HasPrefix(f, "../") {
			return "settingsFiles must hold paths inside a project, such as .agent/settings.json"
		}
	}
	return ""
}

// argvProblem says what is wrong with a program and its arguments: an absolute path or a bare name comes first, and nothing
// is read by a shell.
func argvProblem(argv []string) string {
	if len(argv) == 0 || len(argv) > 32 {
		return "must be a list of 1 to 32 strings, the program first"
	}
	for _, a := range argv {
		if a == "" || len(a) > 1024 || strings.ContainsRune(a, 0) {
			return "holds an argument that is empty or over 1024 bytes"
		}
	}
	if p := argv[0]; strings.ContainsAny(p, "/\\ ") && !path.IsAbs(p) && !windowsAbs.MatchString(p) {
		return "must start with a program's name or its whole path"
	}
	return ""
}

// lettersOf is a name's letters and digits, in small letters.
func lettersOf(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}

// shippedProgram returns the name of the shipped agent that a command starts: by its program, its adapter or its npm package,
// also one with a version behind it. "" for none.
func shippedProgram(argv []string) string {
	for i, arg := range argv {
		arg = strings.ToLower(arg)
		if at := strings.LastIndexByte(arg, '@'); at > 0 {
			arg = arg[:at]
		}
		program := strings.TrimSuffix(strings.TrimSuffix(arg[strings.LastIndexAny(arg, `/\`)+1:], ".exe"), ".cmd")
		for _, p := range shippedProfiles() {
			if i == 0 && slices.Contains(p.Find.Commands, program) {
				return p.Name
			}
			for _, pin := range []*ProfileNpmPin{p.ACP.Adapter, p.Install.Machine.Npm} {
				if pin != nil && (arg == pin.Package || i == 0 && program == path.Base(pin.Package)) {
					return p.Name
				}
			}
		}
	}
	return ""
}

// knownNotToAsk reports whether a mode's name says that it asks nobody, or is, by its letters and digits, one of
// NeverRemoteSessionModes or a mode in which a shipped agent by itself does not ask before each change: only Lunafold's
// settings make a kind with checkArgs ask.
func knownNotToAsk(id string) bool {
	same := func(other string) bool { return lettersOf(other) == lettersOf(id) }
	return asksNobody.MatchString(id) || slices.ContainsFunc(NeverRemoteSessionModes, same) || slices.ContainsFunc(shippedProfiles(), func(p AgentProfile) bool {
		return slices.ContainsFunc(p.Modes, func(m ProfileMode) bool {
			unasked := m.Asks == ModeAsksNever || m.Asks == ModeAsksCommands ||
				m.Asks == ModeAsksChanges && p.Settings != nil && len(p.Settings.CheckArgs) > 0
			return unasked && same(m.ID)
		})
	})
}

// soundsSecret are variables that only sound like a secret's: the way to the SSH agent, which hands out no key, the file of
// the X server, without which no page opens, and who writes a commit.
var soundsSecret = regexp.MustCompile(`^(SSH_AUTH_SOCK|XAUTHORITY|GIT_AUTHOR_(NAME|EMAIL|DATE))$`)

// NamesSecret reports whether a variable's name says that it holds a secret: one of several with a number too, and the
// headers of a request, where a key can be.
func NamesSecret(name string) bool {
	upper := strings.ToUpper(strings.TrimRight(name, "_0123456789"))
	return (secretName.MatchString(upper) || strings.HasSuffix(upper, "HEADERS")) && !soundsSecret.MatchString(name)
}

// HoldsAgentCredential reports whether a variable can hold a credential of a shipped agent.
func HoldsAgentCredential(name string) bool {
	return slices.ContainsFunc(shippedProfiles(), func(p AgentProfile) bool { return slices.Contains(p.SignIn.SecretEnv, name) })
}

// BasicPromptLine goes in front of a prompt that a basic agent would take for one of its own commands.
const BasicPromptLine = "The user's message:\n"

// ReadsAsCommand reports whether an agent may take a prompt's text for one of its own commands: its first visible character
// is "/" or "$". Such a command can run a project's shell lines with no question (agent-profiles.md §6.3).
func ReadsAsCommand(text string) bool {
	rest := strings.TrimLeftFunc(text, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsGraphic(r) })
	return strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "$")
}

// The types of an AgentRecordLine.
const (
	RecordSession  = "session"
	RecordPrompt   = "prompt"
	RecordUpdate   = "update"
	RecordEnd      = "end"
	RecordHandover = "handover"
)

// AgentRecordLine is one line of a basic session's record, sessions/<uuid>/transcript.jsonl of agt_<kind>
// (agent-profiles.md §6.2). Which fields it has depends on Type.
type AgentRecordLine struct {
	Type         string            `json:"type"`
	At           int64             `json:"at"`
	V            *int64            `json:"v,omitempty"`
	Agent        string            `json:"agent,omitempty"`
	AgentVersion string            `json:"agentVersion,omitempty"`
	Cwd          string            `json:"cwd,omitempty"`
	ID           string            `json:"id,omitempty"`
	Mode         string            `json:"mode,omitempty"`
	From         string            `json:"from,omitempty"`
	Content      []json.RawMessage `json:"content,omitempty"`
	Update       json.RawMessage   `json:"update,omitempty"`
	StopReason   string            `json:"stopReason,omitempty"`
	Form         HandoverForm      `json:"form,omitempty"`
	Bytes        *int64            `json:"bytes,omitempty"`
}

// HandoverStart begins every handover (agent-profiles.md §7): what starts with it in a transcript is not the owner's.
const HandoverStart = "Lunafold, the program that runs you here, hands you "

// HandoverForm is how much of a conversation a handover holds (agent-profiles.md §7).
type HandoverForm string

const (
	// HandoverWhole holds all of it.
	HandoverWhole HandoverForm = "whole"
	// HandoverDigest holds the agent's last summary, the user's messages cut to a length, and the latest part.
	HandoverDigest HandoverForm = "digest"
)

// HandoverInput is a conversation that another agent, or the same one on another device, goes on with.
type HandoverInput struct {
	// SessionID is Lunafold's id of the session. The text does not need it: a wrapper of BuildHandover does, to add what the
	// events do not hold, such as the agents before and the commands that still run.
	SessionID string
	// Agent is the name of the agent that had it (AgentName).
	Agent string
	// Events are the session's events in order, as that agent's adapter reads them from the whole transcript (Tail), with
	// this device's own paths, turned back by a tokenizer without secrets, and redacted as events are (stream.md §8.7).
	Events []CanonicalEventInput
	// Since is set when the agent that gets the text had the conversation before Events began, so they are only what
	// happened since its last reply.
	Since bool
	// Cut is set when the last reply was cut off.
	Cut bool
	// Old are files of the space whose latest changes this device may not have: the holder of the cut reply could not send
	// them (OldFilesText).
	Old []string
	// File is where the caller will write Handover.Whole; "" leaves the pointer to it out.
	File string
}

// Handover is the text the new agent session starts with.
type Handover struct {
	Form HandoverForm
	// Text is the first block of the new session's first prompt. Empty when nothing was said or done: nothing is sent.
	Text string
	// Whole is the whole conversation as text when Form is HandoverDigest, for HandoverInput.File.
	Whole string
}

// BuildHandover makes a Handover. It is a pure function of its input.
type BuildHandover func(HandoverInput) (Handover, error)
