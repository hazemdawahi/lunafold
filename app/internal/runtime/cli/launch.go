package cli

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// asleepCommands are the commands of features that this version does not have (launch.md §7), each by its first word, or by
// its first two where only a part of it sleeps. Every other command stands in hereCommands of the test: one that is in neither
// fails TestEachCommandStandsInOneList. `stop <server>` sleeps too: stopWord tells it from the stop of a job.
var asleepCommands = map[string]contract.Feature{
	"mode":          contract.FeatureSessions,
	"sessions":      contract.FeatureSessions,
	"agent":         contract.FeatureSessions,
	"bring-back":    contract.FeatureSessions,
	"hooks install": contract.FeatureAgentState,
	"hook":          contract.FeatureAgentState,
	"start":         contract.FeaturePower,
	"at-home":       contract.FeaturePower,
	"machine":       contract.FeaturePower,
	"ports":         contract.FeaturePorts,
	"back --look":   contract.FeatureReady,
	"back --off":    contract.FeatureReady,
	"back --on":     contract.FeatureReady,
	"copies":        contract.FeatureCopies,
}

// asleepCommand is the feature of a command line that sleeps here, "" for one that runs.
func asleepCommand(s contract.Sleeping, args []string) contract.Feature {
	f, ok := asleepCommands[args[0]]
	for i := 1; !ok && i < len(args); i++ {
		f, ok = asleepCommands[args[0]+" "+args[i]]
	}
	if args[0] == "stop" && !(len(args) == 2 && contract.IsJobID(args[1])) {
		f, ok = contract.FeaturePower, true
	}
	if !ok || s.Awake(f) {
		return ""
	}
	return f
}
