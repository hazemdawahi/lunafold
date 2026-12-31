package contract

import (
	"errors"
	"fmt"
)

// ErrorCode is a files-api.md §3.2 error code (common.json ErrorCode).
type ErrorCode string

const (
	CodeBadRequest                  ErrorCode = "bad_request"
	CodeUpgradeRequired             ErrorCode = "upgrade_required"
	CodeInvalidPath                 ErrorCode = "invalid_path"
	CodeUnsupportedVersion          ErrorCode = "unsupported_version"
	CodeUnauthorized                ErrorCode = "unauthorized"
	CodeCodeInvalid                 ErrorCode = "code_invalid"
	CodeForbidden                   ErrorCode = "forbidden"
	CodeOriginMismatch              ErrorCode = "origin_mismatch"
	CodeCSRFRequired                ErrorCode = "csrf_required"
	CodeSpaceNotAllowed             ErrorCode = "space_not_allowed"
	CodeReadOnly                    ErrorCode = "read_only"
	CodeTooManyEntries              ErrorCode = "too_many_entries"
	CodeNotFound                    ErrorCode = "not_found"
	CodeSessionNotFound             ErrorCode = "session_not_found"
	CodeMethodNotAllowed            ErrorCode = "method_not_allowed"
	CodeConflict                    ErrorCode = "conflict"
	CodeStaleEpoch                  ErrorCode = "stale_epoch"
	CodeLeaseHeld                   ErrorCode = "lease_held"
	CodeModeForbids                 ErrorCode = "mode_forbids"
	CodeMassDeleteGuard             ErrorCode = "mass_delete_guard"
	CodeCaseConflict                ErrorCode = "case_conflict"
	CodeDirNotEmpty                 ErrorCode = "dir_not_empty"
	CodeParentMissing               ErrorCode = "parent_missing"
	CodeAlreadyExists               ErrorCode = "already_exists"
	CodeAlreadyBootstrapped         ErrorCode = "already_bootstrapped"
	CodeAlreadyResolved             ErrorCode = "already_resolved"
	CodeInvalidState                ErrorCode = "invalid_state"
	CodeOpenInTerminal              ErrorCode = "open_in_terminal"
	CodeQueueFull                   ErrorCode = "queue_full"
	CodeLaptopNotPresent            ErrorCode = "laptop_not_present"
	CodeMachineUnavailable          ErrorCode = "machine_unavailable"
	CodeStateUnavailable            ErrorCode = "state_unavailable"
	CodeMachineNotConfigured        ErrorCode = "machine_not_configured"
	CodeMachineAlwaysOn             ErrorCode = "machine_always_on"
	CodeMachineBusy                 ErrorCode = "machine_busy"
	CodeWouldErase                  ErrorCode = "would_erase"
	CodeMachineLeaseConflict        ErrorCode = "machine_lease_conflict"
	CodeFeedExpired                 ErrorCode = "feed_expired"
	CodeEventsPurged                ErrorCode = "events_purged"
	CodeExpired                     ErrorCode = "expired"
	CodePreconditionFailed          ErrorCode = "precondition_failed"
	CodeTooLarge                    ErrorCode = "too_large"
	CodeZipTooLarge                 ErrorCode = "zip_too_large"
	CodeUnsupportedMediaType        ErrorCode = "unsupported_media_type"
	CodeRangeNotSatisfiable         ErrorCode = "range_not_satisfiable"
	CodeInvalidRequest              ErrorCode = "invalid_request"
	CodeIdempotencyMismatch         ErrorCode = "idempotency_mismatch"
	CodeDigestMismatch              ErrorCode = "digest_mismatch"
	CodeNeverSyncedPath             ErrorCode = "never_synced_path"
	CodeInvalidAgentPath            ErrorCode = "invalid_agent_path"
	CodeLocked                      ErrorCode = "locked"
	CodeRateLimited                 ErrorCode = "rate_limited"
	CodeInternal                    ErrorCode = "internal"
	CodeBlobMissing                 ErrorCode = "blob_missing"
	CodeNotSupported                ErrorCode = "not_supported"
	CodeProviderError               ErrorCode = "provider_error"
	CodeProviderAuthFailed          ErrorCode = "provider_auth_failed"
	CodeMachineNotFound             ErrorCode = "machine_not_found"
	CodeMachineCrashed              ErrorCode = "machine_crashed"
	CodeUnavailable                 ErrorCode = "unavailable"
	CodePlatformQuotaExceeded       ErrorCode = "platform_quota_exceeded"
	CodeProviderUnavailable         ErrorCode = "provider_unavailable"
	CodeProviderRateLimited         ErrorCode = "provider_rate_limited"
	CodeMachineInsufficientCapacity ErrorCode = "machine_insufficient_capacity"
	CodeMachineStartTimeout         ErrorCode = "machine_start_timeout"
	CodeInsufficientStorage         ErrorCode = "insufficient_storage"
	CodeResumeFailed                ErrorCode = "resume_failed"
	CodeSyncTimeout                 ErrorCode = "sync_timeout"
	CodeAgentStartFailed            ErrorCode = "agent_start_failed"
	CodeAgentCrashed                ErrorCode = "agent_crashed"
	CodeInstallFailed               ErrorCode = "install_failed"
	CodeCreateFailed                ErrorCode = "create_failed"
	CodeAgentAuthMissing            ErrorCode = "agent_auth_missing"
	CodeAgentAuthFailed             ErrorCode = "agent_auth_failed"
	CodeModeNotAllowed              ErrorCode = "mode_not_allowed"
	CodeTrustRequired               ErrorCode = "trust_required"
	CodeAgentNotAvailable           ErrorCode = "agent_not_available"
	CodeAgentNotSignedIn            ErrorCode = "agent_not_signed_in"
	CodeAgentInstallFailed          ErrorCode = "agent_install_failed"
	CodeProtectedPath               ErrorCode = "protected_path"
	CodeStepUpRequired              ErrorCode = "step_up_required"
	CodeBootstrapDisabled           ErrorCode = "bootstrap_disabled"
	CodeParentNotDir                ErrorCode = "parent_not_dir"
	CodeNotGitAuthority             ErrorCode = "not_git_authority"
	CodeInputClosed                 ErrorCode = "input_closed"
	CodeIdempotencyExpired          ErrorCode = "idempotency_expired"
	CodeUploadBudgetExceeded        ErrorCode = "upload_budget_exceeded"
	CodeStartKeyUnavailable         ErrorCode = "start_key_unavailable"
	CodeStartKeyRefused             ErrorCode = "start_key_refused"
	CodeFolderMoved                 ErrorCode = "folder_moved"
	CodeInvalidMessage              ErrorCode = "invalid_message"
	CodeNotLeaseHolder              ErrorCode = "not_lease_holder"
	CodeReplayTooLarge              ErrorCode = "replay_too_large"
	CodeUnknownRequest              ErrorCode = "unknown_request"
)

// ErrorInfo is the catalog entry of a code.
type ErrorInfo struct {
	// Status is the HTTP status; 0 for codes used only in WebSocket error frames or in
	// session/status fields.
	Status    int
	Retryable bool
}

// ErrorCodes is the error catalog (files-api.md §3.2, stream.md §11, modes.md §3.2).
var ErrorCodes = map[ErrorCode]ErrorInfo{
	CodeBadRequest:                  {400, false},
	CodeUpgradeRequired:             {426, false},
	CodeInvalidPath:                 {400, false},
	CodeUnsupportedVersion:          {400, false},
	CodeUnauthorized:                {401, false},
	CodeCodeInvalid:                 {401, false},
	CodeForbidden:                   {403, false},
	CodeOriginMismatch:              {403, false},
	CodeCSRFRequired:                {403, false},
	CodeSpaceNotAllowed:             {403, false},
	CodeReadOnly:                    {403, false},
	CodeTooManyEntries:              {403, false},
	CodeNotFound:                    {404, false},
	CodeSessionNotFound:             {404, false},
	CodeMethodNotAllowed:            {405, false},
	CodeConflict:                    {409, false},
	CodeStaleEpoch:                  {409, false},
	CodeLeaseHeld:                   {409, true},
	CodeModeForbids:                 {409, false},
	CodeMassDeleteGuard:             {409, false},
	CodeCaseConflict:                {409, false},
	CodeDirNotEmpty:                 {409, false},
	CodeParentMissing:               {409, false},
	CodeAlreadyExists:               {409, false},
	CodeAlreadyBootstrapped:         {409, false},
	CodeAlreadyResolved:             {409, false},
	CodeInvalidState:                {409, false},
	CodeOpenInTerminal:              {409, false},
	CodeFolderMoved:                 {409, false},
	CodeQueueFull:                   {409, false},
	CodeLaptopNotPresent:            {409, true},
	CodeMachineUnavailable:          {409, true},
	CodeStateUnavailable:            {409, true},
	CodeMachineNotConfigured:        {409, false},
	CodeMachineAlwaysOn:             {409, false},
	CodeMachineBusy:                 {409, true},
	CodeWouldErase:                  {409, false},
	CodeMachineLeaseConflict:        {409, true},
	CodeFeedExpired:                 {410, false},
	CodeEventsPurged:                {410, false},
	CodeExpired:                     {410, false},
	CodePreconditionFailed:          {412, false},
	CodeTooLarge:                    {413, false},
	CodeZipTooLarge:                 {413, false},
	CodeUnsupportedMediaType:        {415, false},
	CodeRangeNotSatisfiable:         {416, false},
	CodeInvalidRequest:              {422, false},
	CodeIdempotencyMismatch:         {422, false},
	CodeDigestMismatch:              {422, false},
	CodeNeverSyncedPath:             {422, false},
	CodeInvalidAgentPath:            {422, false},
	CodeLocked:                      {423, true},
	CodeRateLimited:                 {429, true},
	CodeInternal:                    {500, true},
	CodeBlobMissing:                 {500, false},
	CodeNotSupported:                {501, false},
	CodeProviderError:               {502, true},
	CodeProviderAuthFailed:          {502, false},
	CodeMachineNotFound:             {502, false},
	CodeMachineCrashed:              {502, true},
	CodeUnavailable:                 {503, true},
	CodePlatformQuotaExceeded:       {503, true},
	CodeProviderUnavailable:         {503, true},
	CodeProviderRateLimited:         {503, true},
	CodeMachineInsufficientCapacity: {503, true},
	CodeMachineStartTimeout:         {504, true},
	CodeInsufficientStorage:         {507, false},
	CodeResumeFailed:                {0, false},
	CodeSyncTimeout:                 {0, false},
	CodeAgentStartFailed:            {0, false},
	CodeAgentCrashed:                {0, false},
	CodeInstallFailed:               {0, false},
	CodeCreateFailed:                {0, false},
	CodeAgentAuthMissing:            {0, false},
	CodeAgentAuthFailed:             {0, false},
	CodeModeNotAllowed:              {0, false},
	CodeTrustRequired:               {0, false},
	CodeAgentNotAvailable:           {409, false},
	CodeAgentNotSignedIn:            {409, false},
	CodeAgentInstallFailed:          {0, false},
	CodeProtectedPath:               {403, false},
	CodeStepUpRequired:              {403, false},
	CodeBootstrapDisabled:           {403, false},
	CodeParentNotDir:                {409, false},
	CodeNotGitAuthority:             {409, false},
	CodeInputClosed:                 {409, false},
	CodeIdempotencyExpired:          {422, false},
	CodeUploadBudgetExceeded:        {429, false},
	CodeStartKeyUnavailable:         {409, false},
	CodeStartKeyRefused:             {422, false},
	CodeInvalidMessage:              {0, false},
	CodeNotLeaseHolder:              {0, false},
	CodeReplayTooLarge:              {0, false},
	CodeUnknownRequest:              {0, false},
}

// WarningCode is a device warning code (common.json WarningCode); never an HTTP error.
type WarningCode string

const (
	WarnInvalidName            WarningCode = "invalid_name"
	WarnGitLocked              WarningCode = "git_locked"
	WarnSettingsContainsSecret WarningCode = "settings_contains_secret"
	WarnSessionLarge           WarningCode = "session_large"
	WarnConfigFilesSkipped     WarningCode = "config_files_skipped"
	WarnDuplicateInstance      WarningCode = "duplicate_instance"
	WarnHooksDisabled          WarningCode = "hooks_disabled"
	WarnClaudeVersionSkew      WarningCode = "claude_version_skew"
	WarnAgentTokenExpiring     WarningCode = "agent_token_expiring"
	WarnAgentLoginExpiring     WarningCode = "agent_login_expiring"
	WarnAPIKeyBilling          WarningCode = "api_key_billing"
	WarnFreePlanQuota          WarningCode = "free_plan_quota"
	WarnBICBlocked             WarningCode = "bic_blocked"
	WarnMultipleCredentials    WarningCode = "multiple_credentials"
	WarnMirrorUnavailable      WarningCode = "mirror_unavailable"
	WarnToolInstallFailed      WarningCode = "tool_install_failed"
	WarnMachineSetupFailed     WarningCode = "machine_setup_failed"
	WarnTreesNotPersistent     WarningCode = "trees_not_persistent"
	WarnMachineSetupSlow       WarningCode = "machine_setup_slow"
	WarnLeaseLostEdits         WarningCode = "lease_lost_edits"
	WarnDeleteKept             WarningCode = "delete_kept"
	WarnConflictBranch         WarningCode = "conflict_branch"
	WarnAgentAuthFailed        WarningCode = "agent_auth_failed"
	WarnProtectedChangePending WarningCode = "protected_change_pending"
	WarnProjectFileSecret      WarningCode = "project_file_contains_secret"
	WarnSecurityEvent          WarningCode = "security_event"
	WarnUnsafePath             WarningCode = "unsafe_path"
	WarnGitdirOutsideSpace     WarningCode = "gitdir_outside_space"
	WarnAuthFailuresHigh       WarningCode = "auth_failures_high"
	WarnAppPasswordExposed     WarningCode = "app_password_exposed"
	WarnStorageOverBudget      WarningCode = "storage_over_budget"
	WarnCleanupFailing         WarningCode = "cleanup_failing"
	WarnStartKeyFailed         WarningCode = "start_key_failed"
	WarnProjectsTooMany        WarningCode = "projects_too_many"
	WarnValuesNotWritten       WarningCode = "values_not_written"
	WarnSetupHeld              WarningCode = "setup_held"
	WarnSetupConflict          WarningCode = "setup_conflict"
	WarnStaysOnServer          WarningCode = "stays_on_server"
	WarnChangeNotUsed          WarningCode = "change_not_used"
)

// WarningCodes lists every warning code in schema order.
var WarningCodes = []WarningCode{
	WarnInvalidName, WarnGitLocked, WarnSettingsContainsSecret, WarnSessionLarge, WarnConfigFilesSkipped,
	WarnDuplicateInstance,
	WarnHooksDisabled, WarnClaudeVersionSkew, WarnAgentTokenExpiring, WarnAgentLoginExpiring, WarnAPIKeyBilling,
	WarnFreePlanQuota, WarnBICBlocked, WarnMultipleCredentials, WarnMirrorUnavailable, WarnToolInstallFailed, WarnMachineSetupFailed,
	WarnTreesNotPersistent, WarnMachineSetupSlow,
	WarnLeaseLostEdits, WarnDeleteKept, WarnConflictBranch, WarnAgentAuthFailed, WarnProtectedChangePending, WarnProjectFileSecret,
	WarnSecurityEvent, WarnUnsafePath, WarnGitdirOutsideSpace, WarnAuthFailuresHigh, WarnAppPasswordExposed,
	WarnStorageOverBudget, WarnCleanupFailing, WarnStartKeyFailed, WarnProjectsTooMany,
	WarnValuesNotWritten, WarnSetupHeld, WarnSetupConflict, WarnStaysOnServer, WarnChangeNotUsed,
}

// Error is the error type of every seam (architecture.md §5.1): router errors verbatim, local
// failures with the closest code, else CodeInternal.
type Error struct {
	Code    ErrorCode
	Message string
	// Status is the HTTP status of the code (0 when it has none).
	Status       int
	Retryable    bool
	RetryAfterMs int64
	Details      map[string]any
}

// NewError returns an Error with the catalog status and retryability of code.
func NewError(code ErrorCode, message string) *Error {
	info := ErrorCodes[code]
	if message == "" {
		message = string(code)
	}
	return &Error{Code: code, Message: message, Status: info.Status, Retryable: info.Retryable}
}

// Errorf is NewError with a formatted message.
func Errorf(code ErrorCode, format string, args ...any) *Error {
	return NewError(code, fmt.Sprintf(format, args...))
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }

// WithDetails sets Details and returns e.
func (e *Error) WithDetails(details map[string]any) *Error {
	e.Details = details
	return e
}

// Body returns the wire form of e.
func (e *Error) Body() ErrorBody {
	b := ErrorBody{Code: e.Code, Message: e.Message, Retryable: e.Retryable, Details: e.Details}
	if e.RetryAfterMs > 0 {
		v := e.RetryAfterMs
		b.RetryAfterMs = &v
	}
	return b
}

// ErrorFromBody converts a received error body; status is the HTTP status (0 for WebSocket errors).
func ErrorFromBody(b ErrorBody, status int) *Error {
	e := &Error{Code: b.Code, Message: b.Message, Status: status, Retryable: b.Retryable, Details: b.Details}
	if b.RetryAfterMs != nil {
		e.RetryAfterMs = *b.RetryAfterMs
	}
	if e.Status == 0 {
		e.Status = ErrorCodes[b.Code].Status
	}
	return e
}

// CodeOf returns the code of err: "" for nil, the code of a wrapped *Error, else CodeInternal.
func CodeOf(err error) ErrorCode {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeInternal
}

// IsCode reports whether err carries code.
func IsCode(err error, code ErrorCode) bool { return err != nil && CodeOf(err) == code }

// IsNoRoom reports whether err is the router's refusal of new contents: its room is used up, or the part of its day
// that uploads get (files-api.md §3.3). Reads, events and leases go on there.
func IsNoRoom(err error) bool {
	return IsCode(err, CodeInsufficientStorage) || IsCode(err, CodePlatformQuotaExceeded)
}
