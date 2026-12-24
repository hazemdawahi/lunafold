package machinepower

import (
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a provider's tool is asked beside the actions of the contract.
const (
	tagServer   contract.PowerAction = "tag"       // write this machine's tag
	untagServer contract.PowerAction = "untag"     // take it off again
	listSignIns contract.PowerAction = "list"      // the names of the tool's sign-ins
	makeKey     contract.PowerAction = "start_key" // one command of startkey, through Tool
)

// commands are the providers' own, word for word as in power.md §5.4: {ID}, {R}, {Z} and {P} are fields of the plan, {M}
// is the machine's device id, {H} is contract.PowerPlan.ServerTag, and {S} is the option of the sign-in, left out for the
// tool's default. They ask only for the state, the size, the group, the tags and the addresses: the rest of an answer can
// hold startup scripts and secrets.
var commands = map[contract.HostProvider]map[contract.PowerAction]string{
	contract.HostAWS: {
		contract.PowerRead: "ec2 describe-instances --instance-ids {ID} --region {R} {S} --output json --query " +
			"Reservations[0].Instances[0].{state:State.Name,size:InstanceType,tags:Tags,public:PublicIpAddress,private:PrivateIpAddress}",
		contract.PowerStart: "ec2 start-instances --instance-ids {ID} --region {R} {S} --output json",
		contract.PowerStop:  "ec2 stop-instances --instance-ids {ID} --region {R} {S} --output json",
		tagServer:           "ec2 create-tags --resources {ID} --tags Key=" + contract.PowerTag + ",Value={M} Key=" + contract.PowerServerTag + ",Value={H} --region {R} {S}",
		untagServer:         "ec2 delete-tags --resources {ID} --tags Key=" + contract.PowerTag + ",Value={M} Key=" + contract.PowerServerTag + ",Value={H} --region {R} {S}",
		listSignIns:         "configure list-profiles",
	},
	contract.HostGCP: {
		contract.PowerRead: "compute instances describe {ID} --zone {Z} --project {P} {S} " +
			"--format=json(status,machineType,labels,networkInterfaces[].networkIP,networkInterfaces[].accessConfigs[].natIP)",
		contract.PowerStart: "compute instances start {ID} --zone {Z} --project {P} {S} --quiet",
		contract.PowerStop:  "compute instances stop {ID} --zone {Z} --project {P} {S} --quiet --async",
		tagServer:           "compute instances add-labels {ID} --labels=" + contract.PowerTag + "={M}," + contract.PowerServerTag + "={H} --zone {Z} --project {P} {S} --quiet",
		untagServer:         "compute instances remove-labels {ID} --labels=" + contract.PowerTag + "," + contract.PowerServerTag + " --zone {Z} --project {P} {S} --quiet",
		listSignIns:         "config configurations list --format=value(name)",
	},
	contract.HostAzure: {
		contract.PowerRead: "vm show --ids {ID} --show-details --output json --query " +
			"{state:powerState,size:hardwareProfile.vmSize,group:virtualMachineScaleSet.id,tags:tags,public:publicIps,private:privateIps}",
		contract.PowerStart: "vm start --ids {ID} --output none",
		contract.PowerStop:  "vm deallocate --ids {ID} --no-wait --output none",
		tagServer:           "tag update --resource-id {ID} --operation merge --tags " + contract.PowerTag + "={M} " + contract.PowerServerTag + "={H} --output none",
		untagServer:         "tag update --resource-id {ID} --operation delete --tags " + contract.PowerTag + "={M} " + contract.PowerServerTag + "={H} --output none",
	},
	contract.HostHetzner: {
		contract.PowerRead:  "server describe {ID} {S} --output json",
		contract.PowerStart: "server poweron {ID} {S}",
		contract.PowerStop:  "server shutdown {ID} {S}",
		tagServer:           "server add-label --overwrite {ID} " + contract.PowerTag + "={M} {S}",
		untagServer:         "server remove-label {ID} " + contract.PowerTag + " {S}",
		listSignIns:         "context list --output noheader --output columns=name",
	},
	contract.HostDigitalOcean: {
		contract.PowerRead:  "compute droplet get {ID} {S} --output json",
		contract.PowerStart: "compute droplet-action power-on {ID} {S} --wait --output json",
		contract.PowerStop:  "compute droplet-action shutdown {ID} {S} --output json",
		tagServer:           "compute droplet tag {ID} --tag-name " + contract.PowerTag + ":{M} {S}",
		untagServer:         "compute droplet untag {ID} --tag-name " + contract.PowerTag + ":{M} {S}",
		listSignIns:         "auth list",
	},
}

// signInOption picks a sign-in of a tool by its name. az has none: the id names the subscription.
var signInOption = map[contract.HostProvider]string{
	contract.HostAWS: "--profile", contract.HostGCP: "--configuration", contract.HostHetzner: "--context",
	contract.HostDigitalOcean: "--context",
}

// arguments builds one command for a plan that passed Check, whose fields can become no option and no second argument.
func arguments(p contract.PowerPlan, signIn string, a contract.PowerAction) []string {
	fill := strings.NewReplacer("{ID}", p.ID, "{R}", p.Region, "{Z}", p.Zone, "{P}", p.Project, "{M}", p.MachineID, "{H}", p.ServerTag())
	var out []string
	for _, word := range strings.Fields(commands[p.Provider][a]) {
		if word != "{S}" {
			out = append(out, fill.Replace(word))
		} else if signIn != "" {
			out = append(out, signInOption[p.Provider], signIn)
		}
	}
	return out
}

// copiesTags are the providers whose copy of a server has the tags of the first one. There a tag of this machine shows
// nothing without the second one, which names the server.
var copiesTags = []contract.HostProvider{contract.HostAWS, contract.HostGCP, contract.HostAzure}

// signInNames are the names that a tool lists; doctl marks its default, which was tried first.
func signInNames(out []byte) []string {
	var names []string
	for line := range strings.Lines(string(out)) {
		name := strings.TrimSpace(line)
		if name != "" && !strings.HasPrefix(name, "-") && !strings.HasSuffix(name, " (current)") {
			names = append(names, name)
		}
	}
	return names
}

// states are the providers' words for a server's state (power.md §5.4); any other word is unknown.
var states = map[contract.HostProvider]map[string]contract.ServerState{
	contract.HostAWS: {
		"pending": contract.ServerStarting, "running": contract.ServerRunning, "stopping": contract.ServerStopping,
		"shutting-down": contract.ServerStopping, "stopped": contract.ServerStopped, "terminated": contract.ServerGone,
	},
	contract.HostGCP: {
		"PENDING": contract.ServerStarting, "PROVISIONING": contract.ServerStarting, "STAGING": contract.ServerStarting,
		"RUNNING": contract.ServerRunning, "PENDING_STOP": contract.ServerStopping, "STOPPING": contract.ServerStopping,
		"TERMINATED": contract.ServerStopped,
	},
	contract.HostAzure: {
		"VM starting": contract.ServerStarting, "VM running": contract.ServerRunning,
		"VM deallocating": contract.ServerStopping, "VM deallocated": contract.ServerStopped,
		"VM stopping": contract.ServerStoppingBilled, "VM stopped": contract.ServerStoppedBilled,
	},
	contract.HostHetzner: {
		"initializing": contract.ServerStarting, "starting": contract.ServerStarting, "running": contract.ServerRunning,
		"stopping": contract.ServerStopping, "off": contract.ServerStopped, "deleting": contract.ServerGone,
	},
	contract.HostDigitalOcean: {
		"new": contract.ServerStarting, "active": contract.ServerRunning, "off": contract.ServerStopped,
	},
}

// settled is what a start or a stop gives without running anything, by the server's state (power.md §5.3, rule 8). A
// server that Azure still bills is not settled for a stop, whether it is off or on its way there.
var settled = map[contract.PowerAction]map[contract.ServerState]contract.PowerClass{
	contract.PowerStart: {
		contract.ServerRunning: contract.PowerAlready, contract.ServerStarting: contract.PowerAlready,
		contract.ServerStopping: contract.PowerBusy, contract.ServerStoppingBilled: contract.PowerBusy,
		contract.ServerGone: contract.PowerNotFound,
	},
	contract.PowerStop: {
		contract.ServerStopped: contract.PowerAlready, contract.ServerStopping: contract.PowerAlready,
		contract.ServerGone: contract.PowerNotFound,
	},
}

// stopsAgain are the providers that get the stop of a server all the same when they say that it is stopped. Their word can
// be some seconds old while a start that they took is on its way, and a server that runs unseen costs money there. The
// stop of a stopped server changes nothing at these.
var stopsAgain = []contract.HostProvider{contract.HostAWS, contract.HostGCP, contract.HostAzure}
