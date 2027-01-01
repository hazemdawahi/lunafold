package sync

import (
	"errors"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// syncBook is the Book of this machine as the rules ask for it.
type syncBook struct{ contract.ChangeBook }

func (b syncBook) SignChange(ns string, e contract.Entry, before, stamp int64) (contract.ChangeSigned, error) {
	return b.SignChangeAt(ns, e, before, stamp)
}

// signedWhy is the reason that a person reads for an error of CheckChange. "": the lists cannot be read, or this machine is on
// none. The rules make "list" of it, so the change waits.
func signedWhy(err error) reason {
	for _, w := range []struct {
		of  error
		why reason
	}{
		{signing.ErrUpdate, reasonFormat}, {signing.ErrNewerList, reasonList}, {signing.ErrNotOnList, reasonUnknownWriter},
		{signing.ErrMayNot, reasonNotAllowed}, {signing.ErrContent, reasonContent}, {signing.ErrSignature, reasonSignature},
	} {
		if errors.Is(err, w.of) {
			return w.why
		}
	}
	return ""
}
