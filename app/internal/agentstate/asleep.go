package agentstate

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// asleep is the state sync of a device while contract.FeatureAgentState sleeps (launch.md): it opens no file of an agent and
// asks the router nothing, and it says that nothing is missing, so nobody waits for it.
type asleep struct{}

// Asleep has the shape of New.
func Asleep(contract.AgentDeps) (contract.AgentStateSync, error) { return asleep{}, nil }

func (asleep) Start(context.Context, contract.AgentAdapter, contract.Tokenizer, contract.LeaseOracle, contract.EventSink) error {
	return nil
}
func (asleep) Stopped() <-chan struct{} { return nil }
func (asleep) Registrations(context.Context) ([]contract.SessionRegistration, error) {
	return nil, nil
}
func (asleep) SyncConfig(context.Context) error { return nil }
func (asleep) FlushSession(context.Context, string, int64) (contract.FlushResult, error) {
	return contract.FlushResult{}, contract.Asleep(contract.FeatureAgentState)
}
func (asleep) PrepareSession(context.Context, string, int64, contract.ResumeFrom, bool) error {
	return contract.Asleep(contract.FeatureAgentState)
}
func (asleep) Apply(context.Context) (int64, error) { return 0, nil }
func (asleep) Upload(context.Context, string, string) error {
	return contract.Asleep(contract.FeatureAgentState)
}
func (asleep) OnStaleEpoch(context.Context, string, int64) error { return nil }
func (asleep) OnHead(string, int64)                              {}
func (asleep) Status() []contract.NamespaceSyncStatus            { return nil }
func (asleep) Warnings() []contract.Warning                      { return nil }
func (asleep) InFolder(context.Context, string, string) (known, coming bool, err error) {
	return false, false, nil
}
func (asleep) Opens(context.Context, string, string) error { return nil }

// Restore says at once that all is listed: nothing of an agent comes back to a computer that joined.
func (asleep) Restore() Back { return Back{Listed: true} }
