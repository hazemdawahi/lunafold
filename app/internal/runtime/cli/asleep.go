package cli

import (
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// usageWords are the usage of a command without what sleeps.
func usageWords(s contract.Sleeping, usage string) string {
	for _, w := range []struct {
		of        contract.Feature
		says, now string
	}{
		{contract.FeaturePower, stopUsage + " | ", ""},
		{contract.FeatureAgentState, "hooks install|uninstall", "hooks uninstall"},
		{contract.FeatureReady, " | --look | --off | --on", ""},
	} {
		if !s.Awake(w.of) {
			usage = strings.Replace(usage, w.says, w.now, 1)
		}
	}
	return usage
}
