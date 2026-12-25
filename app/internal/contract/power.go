package contract

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Power: stopping and starting an own machine (power.md). The types of contracts/schema/power.json, the normative
// tables of power.md §2 and §3, and the rules its builders share. PowerEvents (seams.go) is something else: a
// computer's own sleep and wake.

// PowerTag is the tag key a server carries at its provider; the value is the machine's device id (power.md §5.1).
const PowerTag = "lunafold"

// PowerServerTag is the key of a second tag at the providers that give the copy of a server its tags too. Its value names
// the server that the first one is for: PowerPlan.ServerTag.
const PowerServerTag = "lunafold-server"

// HostProvider says where a machine's host runs (power.json HostProvider).
type HostProvider string

const (
	HostAWS          HostProvider = "aws"
	HostGCP          HostProvider = "gcp"
	HostAzure        HostProvider = "azure"
	HostHetzner      HostProvider = "hetzner"
	HostDigitalOcean HostProvider = "digitalocean"
	HostHome         HostProvider = "home"
	// HostOther: Lunafold neither stops nor starts it.
	HostOther HostProvider = "other"
)

// LocalDisks says whether a stop erases disks (power.md §1.2).
type LocalDisks string

const (
	LocalDisksYes     LocalDisks = "yes"
	LocalDisksNo      LocalDisks = "no"
	LocalDisksUnknown LocalDisks = "unknown"
)

// WakeSetting is a network card's setting for the magic packet (power.md §1.4).
type WakeSetting string

const (
	WakeOn  WakeSetting = "on"
	WakeOff WakeSetting = "off"
	// WakeNo: the card cannot.
	WakeNo      WakeSetting = "no"
	WakeUnknown WakeSetting = "unknown"
)

// HostCard is the network card of a home host's default route (power.md §1.4).
type HostCard struct {
	Name string `json:"name"`
	Mac  string `json:"mac"`
	// IP is IPv4 with its prefix length.
	IP         string      `json:"ip"`
	GatewayMac string      `json:"gatewayMac,omitempty"`
	Wired      bool        `json:"wired"`
	Wake       WakeSetting `json:"wake"`
}

// HostFacts is what `lunafold runner facts` finds out about the host (power.md §1); what it could not read is empty.
type HostFacts struct {
	Provider HostProvider `json:"provider"`
	ID       string       `json:"id,omitempty"`
	Region   string       `json:"region,omitempty"`
	Zone     string       `json:"zone,omitempty"`
	Project  string       `json:"project,omitempty"`
	Account  string       `json:"account,omitempty"`
	Spot     bool         `json:"spot,omitempty"`
	// Grouped: in an Auto Scaling group or a managed instance group, which replaces a server that stops.
	Grouped bool `json:"grouped,omitempty"`
	// SystemDiskLocal: Azure's ephemeral OS disk; such a server cannot be stopped and started.
	SystemDiskLocal bool `json:"systemDiskLocal,omitempty"`
	// ComesBack: Lunafold is there again by itself after the server's next start (power.md §1.5).
	ComesBack bool `json:"comesBack,omitempty"`
	// Size is the provider's name for the kind of server, where that can bring local disks.
	Size       string     `json:"size,omitempty"`
	LocalDisks LocalDisks `json:"localDisks"`
	Model      string     `json:"model,omitempty"`
	Card       *HostCard  `json:"card,omitzero"`
	At         int64      `json:"at"`
}

// PowerPlan is what a laptop has to know to stop and start one machine: which server it is, and what a stop does there
// (power.md §4).
type PowerPlan struct {
	MachineID  string       `json:"machineId"`
	Provider   HostProvider `json:"provider"`
	ID         string       `json:"id,omitempty"`
	Region     string       `json:"region,omitempty"`
	Zone       string       `json:"zone,omitempty"`
	Project    string       `json:"project,omitempty"`
	Account    string       `json:"account,omitempty"`
	Size       string       `json:"size,omitempty"`
	LocalDisks LocalDisks   `json:"localDisks"`
	Card       *HostCard    `json:"card,omitzero"`
}

// PowerAction is what a run does (power.json PowerAction).
type PowerAction string

const (
	PowerRead  PowerAction = "read"
	PowerStart PowerAction = "start"
	PowerStop  PowerAction = "stop"
)

// ServerState is a server's state at its provider (power.md §3).
type ServerState string

const (
	ServerRunning  ServerState = "running"
	ServerStarting ServerState = "starting"
	ServerStopping ServerState = "stopping"
	ServerStopped  ServerState = "stopped"
	// ServerStoppingBilled and ServerStoppedBilled: Azure, shut down but not deallocated, so still at full price.
	ServerStoppingBilled ServerState = "stopping_billed"
	ServerStoppedBilled  ServerState = "stopped_billed"
	ServerGone           ServerState = "gone"
	ServerUnknown        ServerState = "unknown"
)

// PowerClass says how a read, a start or a stop ended (power.md §3). A reader takes a class it does not know as
// PowerFailed.
type PowerClass string

const (
	PowerOK            PowerClass = "ok"
	PowerAlready       PowerClass = "already"
	PowerBusy          PowerClass = "busy"
	PowerNotSignedIn   PowerClass = "not_signed_in"
	PowerNotAllowed    PowerClass = "not_allowed"
	PowerNotFound      PowerClass = "not_found"
	PowerNotTagged     PowerClass = "not_tagged"
	PowerNoCapacity    PowerClass = "no_capacity"
	PowerProtected     PowerClass = "protected"
	PowerWouldErase    PowerClass = "would_erase"
	PowerTooManyRights PowerClass = "too_many_rights"
	PowerNotAdopted    PowerClass = "not_adopted"
	PowerNoTool        PowerClass = "no_tool"
	PowerNoWay         PowerClass = "no_way"
	PowerUnreachable   PowerClass = "unreachable"
	PowerTimeout       PowerClass = "timeout"
	PowerFailed        PowerClass = "failed"
)

// PowerClasses lists every class in schema order.
var PowerClasses = []PowerClass{
	PowerOK, PowerAlready, PowerBusy, PowerNotSignedIn, PowerNotAllowed, PowerNotFound, PowerNotTagged, PowerNoCapacity,
	PowerProtected, PowerWouldErase, PowerTooManyRights, PowerNotAdopted, PowerNoTool, PowerNoWay, PowerUnreachable,
	PowerTimeout, PowerFailed,
}

// PowerError is a class with the provider's own words, without secrets. It is the error type of every function that runs
// a provider's tool or sends a packet.
type PowerError struct {
	Class   PowerClass `json:"class"`
	Message string     `json:"message"`
}

func (e PowerError) Error() string { return string(e.Class) + ": " + e.Message }

// PowerResult is the end of one read, start or stop (power.md §3).
type PowerResult struct {
	MachineID string      `json:"machineId"`
	Action    PowerAction `json:"action"`
	Class     PowerClass  `json:"class"`
	State     ServerState `json:"state"`
	// Message holds the provider's own words, without secrets; empty for PowerOK and PowerAlready.
	Message string `json:"message"`
	At      int64  `json:"at"`
}

// InsideRule says whether a host may be powered off from inside (power.md §6.1).
type InsideRule string

const (
	InsideNever InsideRule = "never"
	// InsideChecked: HostFacts.PowerOffInside decides per host.
	InsideChecked InsideRule = "checked"
)

// PowerProvider is one row of PowerTable.
type PowerProvider struct {
	Provider HostProvider `json:"provider"`
	Name     string       `json:"name"`
	// Tool is the provider's command line tool; empty for none.
	Tool     string     `json:"tool"`
	Inside   InsideRule `json:"inside"`
	StartKey bool       `json:"startKey"`
	// Stopped is what the owner reads about the bill of a stopped server; empty for nothing to say.
	Stopped string `json:"stopped"`
}

// PowerErases is what the owner reads before a stop, by LocalDisks.
type PowerErases struct {
	Yes     string `json:"yes"`
	Unknown string `json:"unknown"`
}

// PowerProviders is the shape of examples/power/PowerProviders.json.
type PowerProviders struct {
	Providers []PowerProvider `json:"providers"`
	Erases    PowerErases     `json:"erases"`
}

const (
	stoppedSaves = " bills no computing time while it is stopped, only its disks and any fixed address. " +
		"What you reserved stays billed."
	stoppedSavesNothing = " bills this server until you delete it, on or off."
)

// PowerTable is the normative table of power.md §2; the example and POWER_PROVIDERS (contracts/ts) equal it.
var PowerTable = PowerProviders{
	Providers: []PowerProvider{
		{HostAWS, "AWS", "aws", InsideNever, true, "AWS" + stoppedSaves},
		{HostGCP, "Google Cloud", "gcloud", InsideChecked, false, "Google Cloud" + stoppedSaves},
		{HostAzure, "Azure", "az", InsideNever, true, "Azure" + stoppedSaves},
		{HostHetzner, "Hetzner", "hcloud", InsideChecked, false, "Hetzner" + stoppedSavesNothing},
		{HostDigitalOcean, "DigitalOcean", "doctl", InsideChecked, false, "DigitalOcean" + stoppedSavesNothing},
		{HostHome, "Home", "", InsideChecked, false, ""},
	},
	Erases: PowerErases{
		Yes:     "Stopping it erases its local disks.",
		Unknown: "Stopping it erases its local disks, if it has any.",
	},
}

// PowerProviderOf returns the row of a provider; false for HostOther and a provider this version does not know.
func PowerProviderOf(p HostProvider) (PowerProvider, bool) {
	for _, row := range PowerTable.Providers {
		if row.Provider == p {
			return row, true
		}
	}
	return PowerProvider{}, false
}

// PowerErrorWord gives the class of an error text that holds Match.
type PowerErrorWord struct {
	Match string     `json:"match"`
	Class PowerClass `json:"class"`
}

// PowerErrors is the shape of examples/power/PowerErrors.json.
type PowerErrors map[HostProvider][]PowerErrorWord

func powerWords(class PowerClass, matches ...string) []PowerErrorWord {
	out := make([]PowerErrorWord, len(matches))
	for i, m := range matches {
		out[i] = PowerErrorWord{m, class}
	}
	return out
}

// PowerErrorTable holds the providers' own words (power.md §3): the example equals it, and POWER_ERRORS (contracts/ts)
// holds the lists the router needs.
var PowerErrorTable = sync.OnceValue(func() PowerErrors {
	return PowerErrors{
		HostAWS: slices.Concat(
			powerWords(PowerUnreachable, "RequestLimitExceeded"),
			powerWords(PowerNotAllowed, "UnauthorizedOperation", "AccessDenied"),
			powerWords(PowerNotFound, "InvalidInstanceID"),
			powerWords(PowerBusy, "IncorrectInstanceState"),
			powerWords(PowerNoCapacity, "Insufficient", "LimitExceeded"),
			powerWords(PowerProtected, "OperationNotPermitted"),
			powerWords(PowerNoWay, "UnsupportedOperation"),
			powerWords(PowerNotSignedIn, "AuthFailure", "InvalidClientTokenId", "SignatureDoesNotMatch", "ExpiredToken", "RequestExpired"),
			powerWords(PowerNotSignedIn, "UnrecognizedClient", "MissingAuthenticationToken", "IncompleteSignature"),
			powerWords(PowerNotSignedIn, "Unable to locate credentials", "SSO", "Token has expired", "aws login", "config profile"),
			powerWords(PowerUnreachable, "Could not connect", "timeout on endpoint", "Connection was closed", "SSL validation failed"),
			powerWords(PowerUnreachable, "Unavailable", "InternalError", "InternalFailure", "ServerInternal"),
		),
		HostGCP: slices.Concat(
			powerWords(PowerWouldErase, "discard-local-ssd"),
			powerWords(PowerNoCapacity, "RESOURCE_POOL_EXHAUSTED", "does not have enough resources", "currently unavailable in the"),
			powerWords(PowerNoCapacity, "QUOTA", "Quota '"),
			powerWords(PowerNotFound, "was not found"),
			powerWords(PowerNotAllowed, "Required '", "PERMISSION_DENIED", "does not have permission"),
			powerWords(PowerNotSignedIn, "gcloud auth login", "active account", "Reauthentication", "invalid authentication credentials"),
			powerWords(PowerBusy, "not ready"),
			powerWords(PowerUnreachable, "service is currently unavailable", "ConnectionError", "Max retries exceeded"),
		),
		HostAzure: slices.Concat(
			powerWords(PowerNotAllowed, "AuthorizationFailed"),
			powerWords(PowerNotFound, "NotFound"),
			powerWords(PowerNoCapacity, "AllocationFailed", "Overconstrained", "SkuNotAvailable", "QuotaExceeded", "quota"),
			powerWords(PowerProtected, "ScopeLocked"),
			powerWords(PowerBusy, "AnotherOperationInProgress", "another operation is in progress", "ongoing operation", "OperationPreempted"),
			powerWords(PowerBusy, "Conflict", "RetryableError"),
			powerWords(PowerNoWay, "OperationNotAllowed"),
			powerWords(PowerUnreachable, "temporarily_unavailable"),
			powerWords(PowerNotSignedIn, "az login", "AADSTS", "InvalidAuthenticationToken", "ExpiredAuthenticationToken"),
			powerWords(PowerNotSignedIn, "AuthenticationFailed", "invalid_client", "Subscription '"),
			powerWords(PowerUnreachable, "TooManyRequests", "ServiceUnavailable", "InternalServerError", "GatewayTimeout", "ServerTimeout"),
			powerWords(PowerUnreachable, "HTTPSConnection"),
		),
		HostHetzner: slices.Concat(
			powerWords(PowerNotSignedIn, "(unauthorized", "no active context or token"),
			powerWords(PowerNotAllowed, "(forbidden"),
			powerWords(PowerNotFound, "(not_found", "Server not found"),
			powerWords(PowerBusy, "(locked", "(conflict"),
			powerWords(PowerNoCapacity, "(resource_unavailable", "(resource_limit_exceeded", "(placement_error"),
			powerWords(PowerProtected, "(protected"),
			powerWords(PowerUnreachable, "(rate_limit_exceeded", "(service_error", "(server_error", "(bad_gateway", "(timeout"),
			powerWords(PowerUnreachable, "(maintenance", "dial tcp"),
		),
		HostDigitalOcean: slices.Concat(
			powerWords(PowerNotSignedIn, ": 401 (", "access token is required"),
			powerWords(PowerNotAllowed, ": 403 ("),
			powerWords(PowerNotFound, ": 404 ("),
			powerWords(PowerBusy, ": 422 ("),
			powerWords(PowerUnreachable, ": 429 (", ": 500 (", ": 502 (", ": 503 (", ": 504 (", "dial tcp"),
		),
	}
})

// ClassifyPower gives the class of a provider's error: the first word of its list that text holds, white space as
// single spaces (tools wrap their lines), else PowerFailed.
func ClassifyPower(p HostProvider, text string) PowerClass {
	text = strings.Join(strings.Fields(text), " ")
	for _, w := range PowerErrorTable()[p] {
		if strings.Contains(text, w.Match) {
			return w.Class
		}
	}
	return PowerFailed
}

// PowerField names a kind of value with a pattern of its own (power.json defs, power.md §4.1).
type PowerField string

const (
	FieldAWSInstance PowerField = "AwsInstanceId"
	FieldAWSRegion   PowerField = "AwsRegion"
	// FieldAWSStartKeyRegion: the standard regions, the only ones with a start key.
	FieldAWSStartKeyRegion PowerField = "AwsStartKeyRegion"
	FieldAWSAccount        PowerField = "AwsAccount"
	FieldGCPInstance       PowerField = "GcpInstance"
	FieldGCPZone           PowerField = "GcpZone"
	FieldGCPProject        PowerField = "GcpProject"
	FieldAzureVM           PowerField = "AzureVmId"
	FieldServerNumber      PowerField = "NumericServerId"
	FieldServerSize        PowerField = "ServerSize"
	FieldCardName          PowerField = "CardName"
	FieldMac               PowerField = "Mac"
	FieldGUID              PowerField = "Guid"
)

var powerPatterns = sync.OnceValue(func() map[PowerField]*regexp.Regexp {
	return map[PowerField]*regexp.Regexp{
		FieldAWSInstance:       regexp.MustCompile(`^i-([0-9a-f]{8}|[0-9a-f]{17})$`),
		FieldAWSRegion:         regexp.MustCompile(`^[a-z]{2,4}(-[a-z]+){1,3}-[0-9]{1,2}$`),
		FieldAWSStartKeyRegion: regexp.MustCompile(`^(af|ap|ca|eu|il|me|mx|sa|us)-[a-z]+-[0-9]{1,2}$`),
		FieldAWSAccount:        regexp.MustCompile(`^[0-9]{12}$`),
		FieldGCPInstance:       regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`),
		FieldGCPZone:           regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+-[a-z0-9]+$`),
		FieldGCPProject:        regexp.MustCompile(`^([a-z0-9][a-z0-9.-]{0,99}:)?[a-z][-a-z0-9]{4,28}[a-z0-9]$`),
		FieldAzureVM:           regexp.MustCompile(`^/subscriptions/[0-9a-f-]{36}/resourceGroups/[\p{L}\p{N}_.()-]{1,90}/providers/Microsoft\.Compute/virtualMachines/[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`),
		FieldServerNumber:      regexp.MustCompile(`^[0-9]{1,19}$`),
		FieldServerSize:        regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`),
		FieldCardName:          regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$`),
		FieldMac:               regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`),
		FieldGUID:              regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`),
	}
})

// Valid reports whether v has the field's pattern. No pattern takes a leading "-", a space or a quote, so a value that
// passes cannot become an option or a second argument. Azure has no resource group named "." or "..", which would make an
// address that leads elsewhere.
func (f PowerField) Valid(v string) bool {
	re := powerPatterns()[f]
	return re != nil && re.MatchString(v) && !strings.Contains(v, "/./") && !strings.Contains(v, "/../")
}

// planFields are the fields of a plan by provider (power.md §4); an empty kind: the provider has no such field.
var planFields = map[HostProvider]struct{ id, region, zone, project, account PowerField }{
	HostAWS:          {id: FieldAWSInstance, region: FieldAWSRegion, account: FieldAWSAccount},
	HostGCP:          {id: FieldGCPInstance, zone: FieldGCPZone, project: FieldGCPProject},
	HostAzure:        {id: FieldAzureVM},
	HostHetzner:      {id: FieldServerNumber},
	HostDigitalOcean: {id: FieldServerNumber},
	HostHome:         {},
}

// Check reports the first thing wrong with a plan: a field its provider needs or does not have, or one that breaks its
// pattern (power.md §4). Whoever uses a plan checks it first.
func (p PowerPlan) Check() error {
	kinds, ok := planFields[p.Provider]
	if !ok {
		return fmt.Errorf("power plan: no plan for provider %q", p.Provider)
	}
	for _, f := range []struct {
		name, value string
		kind        PowerField
	}{
		{"id", p.ID, kinds.id}, {"region", p.Region, kinds.region}, {"zone", p.Zone, kinds.zone},
		{"project", p.Project, kinds.project}, {"account", p.Account, kinds.account},
	} {
		if f.kind == "" && f.value != "" || f.kind != "" && !f.kind.Valid(f.value) {
			return fmt.Errorf("power plan: %s %q of provider %s", f.name, f.value, p.Provider)
		}
	}
	if p.Size != "" && !FieldServerSize.Valid(p.Size) {
		return fmt.Errorf("power plan: size %q", p.Size)
	}
	switch p.LocalDisks {
	case LocalDisksYes, LocalDisksNo, LocalDisksUnknown:
	default:
		return fmt.Errorf("power plan: localDisks %q", p.LocalDisks)
	}
	if (p.Card != nil) != (p.Provider == HostHome) || p.Card != nil && !(FieldMac.Valid(p.Card.Mac) && FieldCardName.Valid(p.Card.Name)) {
		return fmt.Errorf("power plan: the network card of provider %s", p.Provider)
	}
	if !strings.HasPrefix(p.MachineID, IDPrefixDevice) || !IsULID(p.MachineID[len(IDPrefixDevice):]) {
		return fmt.Errorf("power plan: machineId %q", p.MachineID)
	}
	return nil
}

// Hash names the server of a plan (power.md §5.2): the SHA-256 of the canonical JSON (sorted keys, no spaces, no absent
// fields) of its ids, with the card's MAC address as "mac" at home. Its size, its disks and its card's network are not in
// it: they can change while it stays the same server.
func (p PowerPlan) Hash() string {
	ids := map[string]string{
		"machineId": p.MachineID, "provider": string(p.Provider), "id": p.ID, "region": p.Region, "zone": p.Zone,
		"project": p.Project, "account": p.Account,
	}
	if p.Card != nil {
		ids["mac"] = p.Card.Mac
	}
	maps.DeleteFunc(ids, func(_, v string) bool { return v == "" })
	raw, err := Marshal(ids)
	if err != nil {
		panic(err) // strings only
	}
	return SHA256Hex(raw)
}

// ServerTag is the value of PowerServerTag for the plan's server: as much of the hash as fits into a label at Google.
func (p PowerPlan) ServerTag() string { return p.Hash()[:32] }

// NoPlan says why Lunafold neither stops nor starts a machine (power.md §4); "" when it has a plan.
type NoPlan string

const (
	// NoPlanProvider: a provider Lunafold has no commands for.
	NoPlanProvider NoPlan = "provider"
	// NoPlanGrouped: its group would replace it.
	NoPlanGrouped NoPlan = "grouped"
	// NoPlanSystemDisk: its system disk goes with a stop.
	NoPlanSystemDisk NoPlan = "system_disk"
	// NoPlanNoReturn: after its next start it would run, and cost money, without Lunafold (HostFacts.ComesBack).
	NoPlanNoReturn NoPlan = "no_return"
	// NoPlanIDs: its ids could not be read.
	NoPlanIDs NoPlan = "ids"
	// NoPlanWiFi and NoPlanWake: a home server that no packet can start.
	NoPlanWiFi NoPlan = "wifi"
	NoPlanWake NoPlan = "wake"
	// NoPlanNotSeen: a home server without a helper that may power it off, since no laptop of the owner's has seen it on its
	// own network (power.md §1.3). Only the report of the server says it (hoststop.Facts), never PowerPlanOf.
	NoPlanNotSeen NoPlan = "not_seen"
)

// PowerPlanOf makes a machine's plan from its host's facts, or says why there is none (power.md §4).
func PowerPlanOf(machineID string, f HostFacts) (PowerPlan, NoPlan) {
	switch _, known := PowerProviderOf(f.Provider); {
	case !known:
		return PowerPlan{}, NoPlanProvider
	case f.Grouped:
		return PowerPlan{}, NoPlanGrouped
	case f.SystemDiskLocal:
		return PowerPlan{}, NoPlanSystemDisk
	case f.Card != nil && !f.Card.Wired:
		return PowerPlan{}, NoPlanWiFi
	case f.Card != nil && f.Card.Wake == WakeNo:
		return PowerPlan{}, NoPlanWake
	}
	p := PowerPlan{
		MachineID: machineID, Provider: f.Provider, ID: f.ID, Region: f.Region, Zone: f.Zone, Project: f.Project,
		Account: f.Account, Size: f.Size, LocalDisks: f.LocalDisks, Card: f.Card,
	}
	switch {
	case p.Check() != nil:
		return PowerPlan{}, NoPlanIDs
	case !f.ComesBack:
		return PowerPlan{}, NoPlanNoReturn
	}
	return p, ""
}

// PowerOffInside is the rule for the helper on this host (power.md §6.1): "yes" only where a power-off from inside does
// what the provider's own stop does and Lunafold can start the server again, else "no". At home it is "wakes:<card>", a
// yes for as long as that network card is armed, and only once a laptop of the owner's has seen the server on its own
// network (atHome).
func (f HostFacts) PowerOffInside(atHome bool) string {
	const anyMachine = IDPrefixDevice + "00000000000000000000000000"
	row, _ := PowerProviderOf(f.Provider)
	_, no := PowerPlanOf(anyMachine, f)
	switch {
	case no != "", row.Inside != InsideChecked, f.Spot, f.LocalDisks != LocalDisksNo, f.Card != nil && !atHome:
		return "no"
	case f.Card != nil:
		return "wakes:" + f.Card.Name
	}
	return "yes"
}

// StartKeyRequest is the body of PUT /v1/devices/{id}/start-key (power.md §8.5). Secret is never logged.
type StartKeyRequest struct {
	Provider HostProvider `json:"provider"` // HostAWS or HostAzure
	ID       string       `json:"id"`
	Region   string       `json:"region,omitempty"`  // AWS
	Account  string       `json:"account,omitempty"` // AWS
	Tenant   string       `json:"tenant,omitempty"`  // Azure
	// KeyID and Secret are AWS's access key id and secret access key, or Azure's client id and client secret.
	KeyID  string `json:"keyId"`
	Secret string `json:"secret"`
	// EndsAt is when Azure's client secret stops working.
	EndsAt *int64 `json:"endsAt,omitzero"`
	// OrderID is the KeyOrder that this key answers; a laptop's own token needs it (power.md §8.6).
	OrderID string `json:"orderId,omitempty"`
}

// StartKeyState (power.json StartKeyState).
type StartKeyState string

const (
	StartKeyNone     StartKeyState = "none"
	StartKeyChecking StartKeyState = "checking"
	StartKeyReady    StartKeyState = "ready"
	StartKeyFailed   StartKeyState = "failed"
)

// StartKeyStatus is what a client may know about a start key: never the key or its id (power.md §8.5).
type StartKeyStatus struct {
	State     StartKeyState `json:"state"`
	Provider  HostProvider  `json:"provider,omitempty"`
	ID        string        `json:"id,omitempty"`
	AddedAt   *int64        `json:"addedAt,omitzero"`
	CheckedAt *int64        `json:"checkedAt,omitzero"`
	EndsAt    *int64        `json:"endsAt,omitzero"`
	// Error is the last failed check.
	Error *PowerError `json:"error,omitzero"`
	// OrderID is the KeyOrder that brought this key: the laptop that made it knows it by this (power.md §8.6).
	OrderID string `json:"orderId,omitempty"`
}

// IDPrefixPowerOrder starts the id of one start, stop, restart or key order, which runs once (power.md §10.2).
const IDPrefixPowerOrder = "pwr_"

// PowerWay is a way to stop or start a server (power.md §11.2, §12.1).
type PowerWay string

const (
	PowerByHelper   PowerWay = "helper"
	PowerByComputer PowerWay = "computer"
	PowerByKey      PowerWay = "key"
)

// PowerProgram is a program that an agent started and that belongs to no running session (power.md §11.5): its own name,
// never its arguments.
type PowerProgram struct {
	Name  string `json:"name"`
	Since int64  `json:"since"`
}

// PowerLeft is what is not with the router yet (power.md §11.3). Names and Digest come once it cannot go there.
type PowerLeft struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	// Names are the first ones, each with its folder's name in front. One that ends in "/" is a folder: nobody knows
	// which files of it.
	Names []string `json:"names,omitempty"`
	// Digest names all of them, also those that Names leaves out.
	Digest string `json:"digest,omitempty"`
}

// PowerReport is a server's part of device.status (power.md §10.1): Plan with PlanHash, or NoPlan.
type PowerReport struct {
	Provider HostProvider `json:"provider"`
	Plan     *PowerPlan   `json:"plan,omitzero"`
	PlanHash string       `json:"planHash,omitempty"`
	NoPlan   NoPlan       `json:"noPlan,omitempty"`
	// Off and Restart: what the helper on the host may do (power.md §6.1).
	Off      bool           `json:"off,omitempty"`
	Restart  bool           `json:"restart,omitempty"`
	Programs []PowerProgram `json:"programs,omitempty"`
}

// PowerAdopted is one server that a laptop has adopted, in its device.status (power.md §10.1, §13).
type PowerAdopted struct {
	MachineID string `json:"machineId"`
	PlanHash  string `json:"planHash"`
}

// PowerServer is one server of machine.plans, for a laptop that may adopt it (power.md §10.1, §13).
type PowerServer struct {
	Name string    `json:"name"`
	Plan PowerPlan `json:"plan"`
}

// PowerOrder is machine.power: one read, start or stop for one laptop (power.md §10.2).
type PowerOrder struct {
	OrderID   string      `json:"orderId"`
	MachineID string      `json:"machineId"`
	Action    PowerAction `json:"action"`
	PlanHash  string      `json:"planHash"`
	// EraseOK is the owner's yes to a stop that erases local disks.
	EraseOK bool `json:"eraseOK,omitempty"`
	// NotAfter is by the router's clock; nothing begins after it.
	NotAfter int64 `json:"notAfter"`
}

// PowerOrderResult is machine.power_result.
type PowerOrderResult struct {
	OrderID string      `json:"orderId"`
	Result  PowerResult `json:"result"`
}

// KeyAction is what a KeyOrder does.
type KeyAction string

const (
	KeyMake   KeyAction = "make"
	KeyRemove KeyAction = "remove"
)

// KeyOrder is machine.key: make a server's start key and put it, or delete it at the provider (power.md §8.6).
type KeyOrder struct {
	OrderID   string    `json:"orderId"`
	MachineID string    `json:"machineId"`
	PlanHash  string    `json:"planHash"`
	Action    KeyAction `json:"action"`
	NotAfter  int64     `json:"notAfter"`
}

// KeyOrderResult is machine.key_result.
type KeyOrderResult struct {
	OrderID   string     `json:"orderId"`
	MachineID string     `json:"machineId"`
	Action    KeyAction  `json:"action"`
	Class     PowerClass `json:"class"`
	Message   string     `json:"message"`
}

// OffStep is one step of a stop, as the server sees it (power.md §10.3).
type OffStep string

const (
	OffSave    OffStep = "save"
	OffOff     OffStep = "off"
	OffRestart OffStep = "restart"
	// OffBack: the stop is taken back.
	OffBack OffStep = "back"
)

// LeftAny is the OffOrder.LeftOK of a server whose disks survive a stop: files that stall wait there.
const LeftAny = "any"

// OffOrder is device.poweroff (power.md §10.3).
type OffOrder struct {
	OrderID string  `json:"orderId"`
	Step    OffStep `json:"step"`
	// LeftOK, with OffSave: files may stay behind when they stall. LeftAny, or exactly those of this PowerLeft.Digest.
	LeftOK string `json:"leftOK,omitempty"`
	// EndPrograms, with OffSave, is the owner's yes to the end of what an agent started.
	EndPrograms bool `json:"endPrograms,omitempty"`
	// NotAfter, with OffOff and OffRestart, is by the router's clock: the helper is asked nothing after it.
	NotAfter *int64 `json:"notAfter,omitzero"`
	// Idle, with OffRestart: nobody tapped it, so it does not come where anybody else uses the server (power.md §12.3).
	Idle bool `json:"idle,omitempty"`
}

// OffWord is how far the server is with an OffOrder (power.md §10.3).
type OffWord string

const (
	OffSaving     OffWord = "saving"
	OffSaved      OffWord = "saved"
	OffStalled    OffWord = "stalled"
	OffNotSaved   OffWord = "not_saved"
	OffBusy       OffWord = "busy"
	OffGoing      OffWord = "off"
	OffRestarting OffWord = "restarting"
	OffNoHelper   OffWord = "no_helper"
	OffRefused    OffWord = "refused"
	OffLate       OffWord = "late"
)

// OffState is device.poweroff_state (power.md §10.3).
type OffState struct {
	OrderID string  `json:"orderId"`
	Step    OffStep `json:"step"`
	State   OffWord `json:"state"`
	// Left comes with OffSaving and OffStalled, and with OffSaved when something stays behind.
	Left *PowerLeft `json:"left,omitzero"`
	// Programs come with OffBusy when nobody agreed to end them, and with OffSaved when some run by then.
	Programs []PowerProgram `json:"programs,omitempty"`
	// Reasons are the helper's words for OffBusy (power.md §6.3).
	Reasons []string `json:"reasons,omitempty"`
}

// PowerStopRequest is the body of POST /v1/machines/{id}/stop (power.md §14).
type PowerStopRequest struct {
	// Now cuts the replies that run.
	Now bool `json:"now,omitempty"`
	// EraseOK is a yes to the end of what is on its local disks, EndPrograms to the end of what an agent started, and
	// LoseLeft to the loss of exactly the files of this PowerLeft.Digest.
	EraseOK     bool   `json:"eraseOK,omitempty"`
	EndPrograms bool   `json:"endPrograms,omitempty"`
	LoseLeft    string `json:"loseLeft,omitempty"`
}

// MachinePowerState (power.json MachinePower.state).
type MachinePowerState string

const (
	MachinePowerOn         MachinePowerState = "on"
	MachinePowerStopping   MachinePowerState = "stopping"
	MachinePowerOff        MachinePowerState = "off"
	MachinePowerStarting   MachinePowerState = "starting"
	MachinePowerNotStarted MachinePowerState = "not_started"
	MachinePowerNotStopped MachinePowerState = "not_stopped"
)

// MachineCan says what works right now.
type MachineCan struct {
	Start   bool `json:"start"`
	Stop    bool `json:"stop"`
	Restart bool `json:"restart"`
}

// MachinePower is MachineStatus.power: a server's power as the router sees it (power.md §14).
type MachinePower struct {
	State MachinePowerState `json:"state"`
	Since int64             `json:"since"`
	// Step is "reply", "saving" or "going_off", while it stops.
	Step string `json:"step,omitempty"`
	// Restarting: this stop or start is a restart.
	Restarting bool `json:"restarting,omitempty"`
	// Next was asked too late to change what goes on; it runs when that has ended.
	Next PowerAction `json:"next,omitempty"`
	// WaitsFor are the sessions whose reply it waits for.
	WaitsFor []string   `json:"waitsFor,omitempty"`
	Left     *PowerLeft `json:"left,omitzero"`
	Can      MachineCan `json:"can"`
	// By holds the ways that work right now, in their order; never null.
	By []PowerWay `json:"by"`
	// Asleep: a laptop that could do it is asleep or away.
	Asleep   bool         `json:"asleep,omitempty"`
	Provider HostProvider `json:"provider"`
	NoPlan   NoPlan       `json:"noPlan,omitempty"`
	// Erases: a stop erases local disks, or may; empty: it does not.
	Erases   LocalDisks     `json:"erases,omitempty"`
	Programs []PowerProgram `json:"programs,omitempty"`
	// Result is why the last order did not end as asked.
	Result *PowerError `json:"result,omitzero"`
	// MayRun: not started, and the server may run all the same and cost money.
	MayRun bool          `json:"mayRun,omitempty"`
	Key    StartKeyState `json:"key"`
	// KeyOffer: one tap makes the start key now (power.md §8.6).
	KeyOffer bool        `json:"keyOffer,omitempty"`
	KeyError *PowerError `json:"keyError,omitzero"`
}
