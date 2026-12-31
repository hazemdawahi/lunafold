// Package sync is the device side of Lunafold file sync (contracts/README.md §6.1): the HTTP
// Storage client of files-api.md, the chunker, the scanner and watcher, ignore rules, commits with
// bases, conflict copies, the change feed, guards, locks, `.git` ordering and safe local writes
// (state.md §2–§12).
//
// The package name clashes with the standard library; import it as lfsync:
//
//	import lfsync "github.com/hazemdawahi/lunafold/app/internal/syncold"
//
// Entry points: NewStorage builds the contract.Storage HTTP client; New builds the
// contract.Syncer from contract.SyncDeps (var _ contract.NewSyncer = New).
package sync
