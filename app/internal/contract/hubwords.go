package contract

// HubError is an error that came over the wire from the hub. Its own words end here: a person and an agent read a sentence of this
// program for its code (jobs.md §15.7), and nobody who holds the hub speaks in Lunafold's name. A log has the code alone, since the
// words can name a file (runtime/internal/logsafe).
func HubError(b ErrorBody, status int) *Error {
	e := ErrorFromBody(b, status)
	e.Message = HubWords(b.Code)
	if _, known := ErrorCodes[b.Code]; !known {
		e.Code = CodeInternal
	}
	return e
}

// HubWords is the sentence for a code of the hub, without its full stop: it can stand after a colon and before the code.
func HubWords(code ErrorCode) string {
	switch code {
	case CodeBadRequest, CodeInvalidPath, CodeInvalidRequest, CodeInvalidMessage, CodeInvalidAgentPath, CodeUnknownRequest, CodeMethodNotAllowed,
		CodeUnsupportedMediaType, CodeRangeNotSatisfiable, CodeDigestMismatch, CodeIdempotencyMismatch, CodeIdempotencyExpired:
		return "your hub does not take this as it came"
	case CodeUpgradeRequired, CodeUnsupportedVersion, CodeNotSupported:
		return "your hub and this Lunafold do not have the same version, and one of them does not know this"
	case CodeUnauthorized:
		return "your hub does not know this computer's key"
	case CodeCodeInvalid:
		return "this code is wrong or too old"
	case CodeForbidden, CodeOriginMismatch, CodeCSRFRequired, CodeSpaceNotAllowed, CodeModeForbids, CodeModeNotAllowed, CodeStepUpRequired,
		CodeBootstrapDisabled, CodeTrustRequired, CodeNotLeaseHolder, CodeNotGitAuthority:
		return "your hub does not allow this here"
	case CodeReadOnly, CodeProtectedPath, CodeNeverSyncedPath:
		return "your hub does not take a change of this file"
	case CodeTooManyEntries, CodeTooLarge, CodeZipTooLarge, CodeReplayTooLarge:
		return "this is too much for your hub at once"
	case CodeNotFound, CodeSessionNotFound, CodeMachineNotFound, CodeParentMissing, CodeParentNotDir:
		return "your hub does not have this"
	case CodeAlreadyExists, CodeCaseConflict, CodeAlreadyBootstrapped:
		return "your hub has this already"
	case CodeAlreadyResolved:
		return "this was answered already"
	case CodeConflict, CodeStaleEpoch, CodeLeaseHeld, CodeMachineLeaseConflict, CodePreconditionFailed, CodeFolderMoved:
		return "something else changed this at the same moment"
	case CodeInvalidState, CodeDirNotEmpty, CodeMassDeleteGuard, CodeWouldErase, CodeOpenInTerminal, CodeInputClosed:
		return "your hub cannot do this as things are now"
	case CodeFeedExpired, CodeEventsPurged, CodeExpired:
		return "this is over already"
	case CodeQueueFull, CodeLocked, CodeRateLimited, CodeMachineBusy, CodeProviderRateLimited:
		return "too much runs at once now. Try again in a minute"
	case CodeLaptopNotPresent, CodeMachineUnavailable, CodeStateUnavailable, CodeMachineNotConfigured, CodeMachineAlwaysOn, CodeMachineCrashed,
		CodeMachineInsufficientCapacity, CodeMachineStartTimeout, CodeProviderError, CodeProviderAuthFailed, CodeProviderUnavailable,
		CodeStartKeyUnavailable, CodeStartKeyRefused:
		return "that machine is not there now"
	case CodeInternal, CodeUnavailable, CodeSyncTimeout, CodeBlobMissing:
		return "your hub could not do this now. Try again in a minute"
	case CodePlatformQuotaExceeded:
		return "your free hub is used up for today. It goes on after 00:00 UTC"
	case CodeInsufficientStorage, CodeUploadBudgetExceeded:
		return "your hub is full"
	case CodeResumeFailed, CodeAgentStartFailed, CodeAgentCrashed, CodeInstallFailed, CodeCreateFailed, CodeAgentNotAvailable, CodeAgentInstallFailed:
		return "the agent did not start there"
	case CodeAgentAuthMissing, CodeAgentAuthFailed, CodeAgentNotSignedIn:
		return "the agent is not signed in there"
	}
	return "your hub gave an answer that this version does not know"
}
