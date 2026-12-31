package tools

import (
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// asleepWords are what the tools tell an agent of features that this version may not have (contracts/launch.md), and what
// they say while one sleeps: a text that promises packages would have the agent wait for them.
var asleepWords = []struct {
	of        contract.Feature
	says, now string
}{
	{contract.FeatureReady, "waits for its packages and data there, and starts", "waits for its files there, and starts"},
	{contract.FeatureReady, "On a computer packages are not always installed: if the answer says so, put the install in front of the command.",
		"Packages are not installed by themselves: where they are missing, put the install in front of the command."},
	{contract.FeatureReady, "On a server it first installs the project's packages and runs its .lunafold/setup.sh.", "It installs no packages."},
	{contract.FeaturePower, " A server that is off can cost money when it starts: ask first.", ""},
}

// onlyUsed is true of a server that holds only the projects used on it, and none does in this version (contract.ServerProjectLists).
const onlyUsed = ` A server has only the projects that ran there: when this one needs another folder beside it, first run \"true\" in that folder there.`

// inThisVersion is text without what sleeps.
func inThisVersion(s contract.Sleeping, text string) string {
	for _, w := range asleepWords {
		if !s.Awake(w.of) {
			text = strings.ReplaceAll(text, w.says, w.now)
		}
	}
	if !contract.ServerProjectLists {
		text = strings.Replace(text, onlyUsed, "", 1)
	}
	return text
}
