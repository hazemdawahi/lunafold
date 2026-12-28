package fakes

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// KeepRecord is what the fakes know of folders that are kept on one computer: what they answer, by path, and what they were
// asked, such as "keep ml-training stopping", "settle" and "lift ml-training".
type KeepRecord struct {
	KnownPaths  map[string]bool
	ComingPaths map[string]bool
	ReviewPaths map[string]bool
	Err         error                                            // of every call that can fail
	Settling    func(ctx context.Context) error                  // what Settle does; nil: nothing
	Lifting     func(ctx context.Context, l contract.Lift) error // what Lift does before Drop; nil: nothing
	calls       []string
	lifts       []contract.Lift
}

// KeepCalls are the calls of the five so far.
func (s *Syncer) KeepCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Folders.calls)
}

func (s *Syncer) keepCall(c string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Folders.calls = append(s.Folders.calls, c)
	return s.Folders.Err
}

// Keep records the call.
func (s *Syncer) Keep(_ context.Context, _, path string, phase contract.KeepState) error {
	return s.keepCall("keep " + path + " " + string(phase))
}

// Settle records the call and answers the applied seq.
func (s *Syncer) Settle(ctx context.Context, ns string) (int64, error) {
	err := s.keepCall("settle")
	if err == nil && s.Folders.Settling != nil {
		err = s.Folders.Settling(ctx)
	}
	return s.AppliedSeq(ns), err
}

// AtRouter answers from Folders.
func (s *Syncer) AtRouter(_, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Folders.KnownPaths[path]
}

// Coming answers from Folders.
func (s *Syncer) Coming(_, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Folders.ComingPaths[path]
}

// ReviewIn answers from Folders.
func (s *Syncer) ReviewIn(_, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Folders.ReviewPaths[path]
}

// Lift records the call and calls Drop, as the real one does.
func (s *Syncer) Lift(ctx context.Context, _ string, l contract.Lift) error {
	s.mu.Lock()
	s.Folders.lifts = append(s.Folders.lifts, l)
	s.mu.Unlock()
	err := s.keepCall("lift " + l.Path)
	if err == nil && s.Folders.Lifting != nil {
		err = s.Folders.Lifting(ctx, l)
	}
	if err != nil || l.Drop == nil {
		return err
	}
	return l.Drop()
}

// Lifts are what Lift was told so far.
func (s *Syncer) Lifts() []contract.Lift {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Folders.lifts)
}

// InFolder answers from Folders.
func (a *AgentState) InFolder(_ context.Context, _, path string) (known, coming bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Folders.KnownPaths[path], a.Folders.ComingPaths[path], a.Folders.Err
}

// Opens records the call, with the folder as its session. Folders.Err is its answer.
func (a *AgentState) Opens(_ context.Context, _, folder string) error {
	err := a.record(AgentCall{Method: "Opens", SessionID: folder})
	a.mu.Lock()
	defer a.mu.Unlock()
	return cmp.Or(err, a.Folders.Err)
}

// Kept is a list of kept folders, by path, which can change while something reads it. It asks no disk.
type Kept struct {
	mu sync.Mutex
	at map[string]contract.KeepState
}

// Set makes path a kept folder; KeepNone ends that.
func (k *Kept) Set(path string, st contract.KeepState) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.at == nil {
		k.at = map[string]contract.KeepState{}
	}
	k.at[path] = st
}

// Outside implements contract.KeptFolders.
func (k *Kept) Outside(spaceID, root, rel string) bool {
	return k.Look(spaceID, root)(rel, true) != contract.KeepNone
}

// Look implements contract.KeptFolders.
func (k *Kept) Look(string, string) func(rel string, dir bool) contract.KeepState {
	return func(rel string, _ bool) contract.KeepState {
		k.mu.Lock()
		defer k.mu.Unlock()
		for p, st := range k.at {
			if rel == p || strings.HasPrefix(rel, p+"/") {
				return st
			}
		}
		return contract.KeepNone
	}
}

// Private implements contract.KeptFolders.
func (k *Kept) Private(string, []contract.KeptWork) bool { return false }
