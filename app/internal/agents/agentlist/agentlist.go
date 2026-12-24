// Package agentlist holds the npm lockfiles of the agents of the list (agent-profiles.md §11) and what a test of them
// saw, which tools/agents/merge.mjs brings into the list. The list itself is contract.AgentList.
package agentlist

import (
	"embed"
	"encoding/json"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

//go:embed locks/*.json
var locks embed.FS

// Lockfile is the package-lock.json of a kind's npm package, the only copy there is. Its root entry says what a
// package.json beside it must hold.
func Lockfile(kind string) ([]byte, error) { return locks.ReadFile("locks/" + kind + ".json") }

// Results is what one run of the test saw on one system. The file of it goes from the test to tools/agents/merge.mjs.
type Results struct {
	System string   `json:"system"`
	Day    string   `json:"day"`
	Agents []Result `json:"agents"`
}

// Result is what one agent did.
type Result struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
	// Error is why it did not pass, "" for one that did.
	Error string `json:"error,omitempty"`
	// Says is ListedAgent's, for a version that is offered nowhere yet.
	Says   string                  `json:"says,omitempty"`
	Modes  []contract.ListedMode   `json:"modes,omitempty"` // with Asks after the real job
	SignIn []contract.ListedSignIn `json:"signIn,omitempty"`
	// NeedsSignIn: it opened no session before one.
	NeedsSignIn bool `json:"needsSignIn,omitempty"`
	// Job is set when the real job passed too.
	Job bool `json:"job,omitempty"`
}

// MarshalJSON writes "passed" too, which tools/agents/merge.mjs needs: half a result is no pass.
func (r Result) MarshalJSON() ([]byte, error) {
	type fields Result
	return json.Marshal(struct {
		fields
		Passed bool `json:"passed"`
	}{fields(r), r.Error == ""})
}
