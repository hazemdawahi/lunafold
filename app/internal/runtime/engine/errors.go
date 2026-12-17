package engine

import (
	"errors"
	"regexp"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func asErr(err error, target **contract.Error) bool { return errors.As(err, target) }

// asContractError wraps any error as a contract error (internal when unknown).
func asContractError(err error) *contract.Error {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce
	}
	var ae *contract.ACPError
	if errors.As(err, &ae) {
		return contract.NewError(contract.CodeInternal, ae.Message)
	}
	if err == nil {
		return contract.NewError(contract.CodeInternal, "unknown error")
	}
	return contract.NewError(contract.CodeInternal, err.Error())
}

// acpAuthRequired is the ACP "authentication required" error code.
const acpAuthRequired = -32000

var httpAuthStatus = regexp.MustCompile(`\b(401|403)\b|authentication_error|invalid x-api-key|OAuth token`)

// isAuthFailure detects a credential rejected inside a turn (agents.md §3.6, CR-18).
func isAuthFailure(err error) bool {
	var ae *contract.ACPError
	if errors.As(err, &ae) {
		return ae.Code == acpAuthRequired || httpAuthStatus.MatchString(ae.Message) || httpAuthStatus.Match(ae.Data)
	}
	return false
}

func isResourceNotFound(err error) bool {
	var ae *contract.ACPError
	return errors.As(err, &ae) && ae.Code == contract.ACPResourceNotFound
}
