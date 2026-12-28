package values

import (
	"context"
	"path"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// A project that is kept on one computer is not there (contracts/keep-here.md §1): no request names a file of it, none comes for
// it, and nothing in its files changes. Its values are still read, so that they stay out of every other conversation.

// outside reports whether a file lies in a kept folder of one of the spaces.
func outside(spaces []contract.LocalSpace, f contract.ValuesFileRef) bool {
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == f.SpaceID })
	return i >= 0 && spaces[i].Outside(path.Join(f.Root, f.Name))
}

// leaveOut takes the files that lie in a kept folder out of what was found.
func (p *project) leaveOut(space contract.LocalSpace) {
	look := space.Look()
	kept := func(name string) bool { return look(path.Join(p.Project.Root, name), false) != contract.KeepNone }
	p.found = slices.DeleteFunc(p.found, func(f envfile.Found) bool { return kept(f.Name) })
	p.Left = slices.DeleteFunc(p.Left, func(f envfile.Left) bool { return kept(f.Name) })
}

// errKept is what the owner reads who sends the values of a kept project himself.
func errKept() error { return contract.NewError(contract.CodeInvalidRequest, statustext.StaysHere) }

// Quiet returns once a look that began before the call is over, so that nothing goes out any more of what is kept since.
func (w *Watch) Quiet(ctx context.Context) error {
	select {
	case w.looks <- struct{}{}:
		<-w.looks
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
