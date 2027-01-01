package statustext

import (
	"errors"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Why is what stopped a thing, for the end of a person's sentence: an error of the hub without the name of its code.
func Why(err error) string {
	if e, ok := errors.AsType[*contract.Error](err); ok {
		if e.Code == contract.CodeUnauthorized {
			return TakenOff
		}
		return Safe(e.Message)
	}
	return Safe(err.Error())
}
