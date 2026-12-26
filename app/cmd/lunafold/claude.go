package main

import (
	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// newClaude is claude.New, which gives no adapter at all when it refuses the options.
func newClaude(o claude.Options) (contract.AgentAdapter, error) {
	a, err := claude.New(o)
	if err != nil {
		return nil, err
	}
	return a, nil
}
