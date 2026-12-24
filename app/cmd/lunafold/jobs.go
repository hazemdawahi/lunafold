package main

import (
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
)

// `lunafold-sh __help` answers from the store, which the wrapper itself has no use for (jobs.md §6).
func init() { keeper.Help = store.Help }
