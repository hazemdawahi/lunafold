package contract

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const contractsDir = "../../../contracts"

// testTime is 2026-12-16T14:30:05Z, the time used by the examples.
var testTime = time.UnixMilli(1797431405000)

func ctor[T any]() func() any { return func() any { return new(T) } }

// registry maps every root def ("<schema stem>/<def>") to the Go type mirroring it.
var registry = map[string]func() any{
	"common/ErrorResponse": ctor[ErrorResponse](),

	"state/Entry":              ctor[Entry](),
	"state/CommitRequest":      ctor[CommitRequest](),
	"state/CommitResult":       ctor[CommitResult](),
	"state/ChangesPage":        ctor[ChangesPage](),
	"state/HistoryPage":        ctor[HistoryPage](),
	"state/RestoreRequest":     ctor[RestoreRequest](),
	"state/DeletedPage":        ctor[DeletedPage](),
	"state/Lock":               ctor[Lock](),
	"state/GuardConfirmation":  ctor[GuardConfirmation](),
	"state/CheckpointManifest": ctor[CheckpointManifest](),
	"state/Redactions":         ctor[Redactions](),
	"state/SkippedFiles":       ctor[SkippedFiles](),
	"state/EncVectors":         ctor[EncVectors](),
	"state/PathRules":          ctor[PathRules](),
	"state/WithinCases":        ctor[WithinCases](),
	"state/CopyNames":          ctor[CopyNames](),

	"machine/ProviderStatus":             ctor[ProviderStatus](),
	"machine/SizeOption":                 ctor[SizeOption](),
	"machine/RunnerHealth":               ctor[RunnerHealth](),
	"machine/LocalProviderResizeRequest": ctor[LocalProviderResizeRequest](),

	"power/HostFacts":        ctor[HostFacts](),
	"power/PowerPlan":        ctor[PowerPlan](),
	"power/PowerResult":      ctor[PowerResult](),
	"power/PowerProviders":   ctor[PowerProviders](),
	"power/PowerErrors":      ctor[PowerErrors](),
	"power/StartKeyRequest":  ctor[StartKeyRequest](),
	"power/StartKeyStatus":   ctor[StartKeyStatus](),
	"power/PowerReport":      ctor[PowerReport](),
	"power/PowerAdopted":     ctor[PowerAdopted](),
	"power/PowerServer":      ctor[PowerServer](),
	"power/PowerOrder":       ctor[PowerOrder](),
	"power/PowerOrderResult": ctor[PowerOrderResult](),
	"power/KeyOrder":         ctor[KeyOrder](),
	"power/KeyOrderResult":   ctor[KeyOrderResult](),
	"power/OffOrder":         ctor[OffOrder](),
	"power/OffState":         ctor[OffState](),
	"power/PowerStopRequest": ctor[PowerStopRequest](),
	"power/MachinePower":     ctor[MachinePower](),
	"data/DataNames":         ctor[DataNames](),
	"data/DataSet":           ctor[DataSet](),
	"data/DataChange":        ctor[DataChange](),
	"data/DataTransfer":      ctor[DataTransfer](),
	"data/DataPipeMessage":   ctor[DataPipeMessage](),
	"data/DataVectors":       ctor[DataVectors](),

	"data-moves/DataSay":            ctor[DataSay](),
	"data-moves/DataSaid":           ctor[DataSaid](),
	"data-moves/DataHold":           ctor[DataHold](),
	"data-moves/DataHoldResult":     ctor[DataHoldResult](),
	"data-moves/DataReport":         ctor[DataReport](),
	"data-moves/DataMoved":          ctor[DataMoved](),
	"data-moves/DataChanged":        ctor[DataChanged](),
	"data-moves/DataTransferOrder":  ctor[DataTransferOrder](),
	"data-moves/DataTransferResult": ctor[DataTransferResult](),
	"data-moves/DataCancel":         ctor[DataCancel](),
	"data-moves/DataView":           ctor[DataView](),
	"data-moves/DataLine":           ctor[DataLine](),
	"data-moves/DataBringRequest":   ctor[DataBringRequest](),
	"data-moves/DataOnly":           ctor[DataOnly](),
	"data-moves/DataForgetRequest":  ctor[DataForgetRequest](),
	"data-moves/DataViewChanged":    ctor[DataViewChanged](),
	"data-moves/DataStories":        ctor[DataStories](),

	"agents/AgentAuthStatus":     ctor[AgentAuthStatus](),
	"agents/ToolingManifest":     ctor[ToolingManifest](),
	"agents/AcpInitializeParams": ctor[AcpInitializeParams](),
	"agents/AgentSignInLine":     ctor[AgentSignInLine](),

	"agent-list/AgentList":          ctor[AgentListFile](),
	"agent-profile/AgentProfile":    ctor[AgentProfile](),
	"agent-profile/OwnAgentProfile": ctor[OwnAgentProfile](),
	"agent-profile/AgentRecordLine": ctor[AgentRecordLine](),

	"auth/Passkey":           ctor[Passkey](),
	"auth/WebSession":        ctor[WebSession](),
	"auth/AppPassword":       ctor[AppPassword](),
	"auth/OwnerYesStatement": ctor[OwnerYesStatement](),
	"auth/OwnerProof":        ctor[OwnerProof](),
	"auth/JoinStatement":     ctor[JoinStatement](),
	"auth/JoinYes":           ctor[JoinYes](),

	"config/LaptopConfig":             ctor[LaptopConfig](),
	"config/Settings":                 ctor[Settings](),
	"config/SettingsPatch":            ctor[SettingsPatch](),
	"config/Caps":                     ctor[Caps](),
	"config/DaemonStatus":             ctor[DaemonStatus](),
	"config/HookReply":                ctor[HookReply](),
	"config/WrapperHello":             ctor[WrapperHello](),
	"config/WrapperRegistered":        ctor[WrapperRegistered](),
	"config/WrapperStateReport":       ctor[WrapperStateReport](),
	"config/WrapperSessionEvent":      ctor[WrapperSessionEvent](),
	"config/WrapperLeaseLostEvent":    ctor[WrapperLeaseLostEvent](),
	"config/WrapperRestartEvent":      ctor[WrapperRestartEvent](),
	"config/WrapperInterruptEvent":    ctor[WrapperInterruptEvent](),
	"config/WrapperBannerEvent":       ctor[WrapperBannerEvent](),
	"config/WrapperInjectPromptEvent": ctor[WrapperInjectPromptEvent](),
	"config/WrapperStopEvent":         ctor[WrapperStopEvent](),
	"config/FlushRequest":             ctor[FlushRequest](),
	"config/FlushResponse":            ctor[FlushResponse](),
	"config/AppliedResponse":          ctor[AppliedResponse](),
	"config/SyncResultsRequest":       ctor[SyncResultsRequest](),
	"config/SyncResultsResponse":      ctor[SyncResultsResponse](),
	"config/SpaceScopeRequest":        ctor[SpaceScopeRequest](),
	"config/SyncPauseRequest":         ctor[SyncPauseRequest](),
	"config/GuardRejectRequest":       ctor[GuardRejectRequest](),
	"config/DoctorResponse":           ctor[DoctorResponse](),
	"config/LocalSessionsResponse":    ctor[LocalSessionsResponse](),
	"config/FirstLook":                ctor[FirstLook](),
	"config/FolderSize":               ctor[FolderSize](),
	"config/RoomCheck":                ctor[RoomCheck](),
	"config/FolderProjects":           ctor[FolderProjects](),
	"config/LocalProjects":            ctor[LocalProjects](),
	"config/LocalProjectRequest":      ctor[LocalProjectRequest](),
	"config/PortRequest":              ctor[PortRequest](),

	"stream/PingMsg":                       ctor[PingMsg](),
	"stream/PongMsg":                       ctor[PongMsg](),
	"stream/AckMsg":                        ctor[AckMsg](),
	"stream/ErrorMsg":                      ctor[ErrorMsg](),
	"stream/DeviceHelloMsg":                ctor[DeviceHelloMsg](),
	"stream/DeviceCopiedMsg":               ctor[DeviceCopiedMsg](),
	"stream/DeviceWelcomeMsg":              ctor[DeviceWelcomeMsg](),
	"stream/PresenceSleepingMsg":           ctor[PresenceSleepingMsg](),
	"stream/PresenceAwakeMsg":              ctor[PresenceAwakeMsg](),
	"stream/PresenceOwnerMsg":              ctor[PresenceOwnerMsg](),
	"stream/DeviceStatusMsg":               ctor[DeviceStatusMsg](),
	"stream/SettingsChangedMsg":            ctor[SettingsChangedMsg](),
	"stream/SyncHeadMsg":                   ctor[SyncHeadMsg](),
	"stream/LeaseRequestMsg":               ctor[LeaseRequestMsg](),
	"stream/LeaseGrantedMsg":               ctor[LeaseGrantedMsg](),
	"stream/LeaseRenewMsg":                 ctor[LeaseRenewMsg](),
	"stream/LeaseRevokeMsg":                ctor[LeaseRevokeMsg](),
	"stream/LeaseReleaseMsg":               ctor[LeaseReleaseMsg](),
	"stream/LeaseLostMsg":                  ctor[LeaseLostMsg](),
	"stream/LeaseRevokeCancelMsg":          ctor[LeaseRevokeCancelMsg](),
	"stream/SessionRegisterMsg":            ctor[SessionRegisterMsg](),
	"stream/SessionStateMsg":               ctor[SessionStateMsg](),
	"stream/SessionEventsMsg":              ctor[SessionEventsMsg](),
	"stream/SessionEphemeralMsg":           ctor[SessionEphemeralMsg](),
	"stream/SessionCreateMsg":              ctor[SessionCreateMsg](),
	"stream/SessionCreateFailedMsg":        ctor[SessionCreateFailedMsg](),
	"stream/SessionTrustNeededMsg":         ctor[SessionTrustNeededMsg](),
	"stream/SessionPromptMsg":              ctor[SessionPromptMsg](),
	"stream/SessionCancelMsg":              ctor[SessionCancelMsg](),
	"stream/SessionSetModeMsg":             ctor[SessionSetModeMsg](),
	"stream/SessionPermissionResponseMsg":  ctor[SessionPermissionResponseMsg](),
	"stream/SessionElicitationResponseMsg": ctor[SessionElicitationResponseMsg](),
	"stream/SessionUploadRequestMsg":       ctor[SessionUploadRequestMsg](),
	"stream/DeviceDrainMsg":                ctor[DeviceDrainMsg](),
	"stream/GuardResolvedMsg":              ctor[GuardResolvedMsg](),
	"stream/LockChangedMsg":                ctor[LockChangedMsg](),
	"stream/ValuesChangedMsg":              ctor[ValuesChangedMsg](),
	"stream/TrustChangedMsg":               ctor[TrustChangedMsg](),
	"stream/StateCompareMsg":               ctor[StateCompareMsg](),
	"stream/JoinsChangedMsg":               ctor[JoinsChangedMsg](),
	"stream/MachinePlansMsg":               ctor[MachinePlansMsg](),
	"stream/MachinePowerMsg":               ctor[MachinePowerMsg](),
	"stream/MachinePowerResultMsg":         ctor[MachinePowerResultMsg](),
	"stream/MachineKeyMsg":                 ctor[MachineKeyMsg](),
	"stream/MachineKeyResultMsg":           ctor[MachineKeyResultMsg](),
	"stream/DevicePoweroffMsg":             ctor[DevicePoweroffMsg](),
	"stream/DevicePoweroffStateMsg":        ctor[DevicePoweroffStateMsg](),
	"stream/AgentSignInMsg":                ctor[AgentSignInMsg](),
	"stream/AgentSignInCancelMsg":          ctor[AgentSignInCancelMsg](),
	"stream/ForwardsChangedMsg":            ctor[ForwardsChangedMsg](),
	"stream/FolderKeptMsg":                 ctor[FolderKeptMsg](),
	"stream/FolderKeepMsg":                 ctor[FolderKeepMsg](),
	"stream/ForwardListeningMsg":           ctor[ForwardListeningMsg](),
	"stream/DataSayMsg":                    ctor[DataSayMsg](),
	"stream/DataHoldMsg":                   ctor[DataHoldMsg](),
	"stream/DataReportMsg":                 ctor[DataReportMsg](),
	"stream/DataOnlyMsg":                   ctor[DataOnlyMsg](),
	"stream/DataMovedMsg":                  ctor[DataMovedMsg](),
	"stream/DataChangedMsg":                ctor[DataChangedMsg](),
	"stream/DataTransferMsg":               ctor[DataTransferMsg](),
	"stream/DataCancelMsg":                 ctor[DataCancelMsg](),
	"stream/DataViewChangedMsg":            ctor[DataViewChangedMsg](),
	"stream/ViewerHelloMsg":                ctor[ViewerHelloMsg](),
	"stream/ViewerWelcomeMsg":              ctor[ViewerWelcomeMsg](),
	"stream/SubscribeMsg":                  ctor[SubscribeMsg](),
	"stream/UnsubscribeMsg":                ctor[UnsubscribeMsg](),
	"stream/SessionSubscribeMsg":           ctor[SessionSubscribeMsg](),
	"stream/SessionUnsubscribeMsg":         ctor[SessionUnsubscribeMsg](),
	"stream/ViewerScreenMsg":               ctor[ViewerScreenMsg](),
	"stream/SessionsChangedMsg":            ctor[SessionsChangedMsg](),
	"stream/ProjectsChangedMsg":            ctor[ProjectsChangedMsg](),
	"stream/StatusChangedMsg":              ctor[StatusChangedMsg](),
	"stream/FilesChangedMsg":               ctor[FilesChangedMsg](),
	"stream/FilesConflictMsg":              ctor[FilesConflictMsg](),
	"stream/SessionChangedMsg":             ctor[SessionChangedMsg](),
	"stream/SessionEventsViewerMsg":        ctor[SessionEventsViewerMsg](),
	"stream/SessionEphemeralViewerMsg":     ctor[SessionEphemeralViewerMsg](),
	"stream/LeaseRequestResult":            ctor[LeaseRequestResult](),
	"stream/LeaseRenewResult":              ctor[LeaseRenewResult](),
	"stream/LeaseReleaseResult":            ctor[LeaseReleaseResult](),
	"stream/SessionRegisterResult":         ctor[SessionRegisterResult](),
	"stream/SessionTrustNeededResult":      ctor[SessionTrustNeededResult](),
	"stream/SessionEventsResult":           ctor[SessionEventsResult](),
	"stream/SessionSubscribeResult":        ctor[SessionSubscribeResult](),
	"stream/SessionSummary":                ctor[SessionSummary](),
	"stream/SessionDetail":                 ctor[SessionDetail](),
	"stream/CanonicalEvent":                ctor[CanonicalEvent](),
	"stream/CanonicalEventInput":           ctor[CanonicalEventInput](),
	"stream/EphemeralEvent":                ctor[EphemeralEvent](),

	"files-api/SpacesResponse":              ctor[SpacesResponse](),
	"files-api/Space":                       ctor[Space](),
	"files-api/CreateSpaceRequest":          ctor[CreateSpaceRequest](),
	"files-api/UpdateSpaceRequest":          ctor[UpdateSpaceRequest](),
	"files-api/Project":                     ctor[Project](),
	"files-api/ProjectsResponse":            ctor[ProjectsResponse](),
	"files-api/KeptFolder":                  ctor[KeptFolder](),
	"files-api/KeepRequest":                 ctor[KeepRequest](),
	"files-api/KeepResponse":                ctor[KeepResponse](),
	"files-api/KeepProjectRequest":          ctor[KeepProjectRequest](),
	"files-api/KeepAnswer":                  ctor[KeepAnswer](),
	"files-api/UpdateProjectRequest":        ctor[UpdateProjectRequest](),
	"files-api/BlobsMissingRequest":         ctor[BlobsMissingRequest](),
	"files-api/BlobsMissingResponse":        ctor[BlobsMissingResponse](),
	"files-api/BlobPutResponse":             ctor[BlobPutResponse](),
	"files-api/BlobBatchManifest":           ctor[BlobBatchManifest](),
	"files-api/BlobBatchResponse":           ctor[BlobBatchResponse](),
	"files-api/IndexPage":                   ctor[IndexPage](),
	"files-api/EntriesPage":                 ctor[EntriesPage](),
	"files-api/LocksResponse":               ctor[LocksResponse](),
	"files-api/CreateLockRequest":           ctor[CreateLockRequest](),
	"files-api/RefreshLockRequest":          ctor[RefreshLockRequest](),
	"files-api/ConflictsPage":               ctor[ConflictsPage](),
	"files-api/GuardsResponse":              ctor[GuardsResponse](),
	"files-api/GuardConfirmResponse":        ctor[GuardConfirmResponse](),
	"files-api/GuardRejectResponse":         ctor[GuardRejectResponse](),
	"files-api/SessionsPage":                ctor[SessionsPage](),
	"files-api/UpdateSessionRequest":        ctor[UpdateSessionRequest](),
	"files-api/CreateSessionRequest":        ctor[CreateSessionRequest](),
	"files-api/SessionRequest":              ctor[SessionRequest](),
	"files-api/EventsPage":                  ctor[EventsPage](),
	"files-api/EventKeysPage":               ctor[EventKeysPage](),
	"files-api/ResumeSessionResponse":       ctor[ResumeSessionResponse](),
	"files-api/PromptRequest":               ctor[PromptRequest](),
	"files-api/PromptResponse":              ctor[PromptResponse](),
	"files-api/CancelRequest":               ctor[CancelRequest](),
	"files-api/CancelResponse":              ctor[CancelResponse](),
	"files-api/SessionActionResponse":       ctor[SessionActionResponse](),
	"files-api/BringBackRequest":            ctor[BringBackRequest](),
	"files-api/RunOnRequest":                ctor[RunOnRequest](),
	"files-api/BringBackUnchangedResponse":  ctor[BringBackUnchangedResponse](),
	"files-api/SetAgentModeRequest":         ctor[SetAgentModeRequest](),
	"files-api/ChangeAgentRequest":          ctor[ChangeAgentRequest](),
	"files-api/AddAgentRequest":             ctor[AddAgentRequest](),
	"files-api/AgentsResponse":              ctor[AgentsResponse](),
	"files-api/AgentSignInRequest":          ctor[AgentSignInRequest](),
	"files-api/AgentSignInResponse":         ctor[AgentSignInResponse](),
	"files-api/TrustFolderRequest":          ctor[TrustFolderRequest](),
	"files-api/PermissionAnswerRequest":     ctor[PermissionAnswerRequest](),
	"files-api/ElicitationAnswerRequest":    ctor[ElicitationAnswerRequest](),
	"files-api/AnswerResponse":              ctor[AnswerResponse](),
	"files-api/Device":                      ctor[Device](),
	"files-api/DevicesResponse":             ctor[DevicesResponse](),
	"files-api/CreateDeviceRequest":         ctor[CreateDeviceRequest](),
	"files-api/DeviceTokenResponse":         ctor[DeviceTokenResponse](),
	"files-api/UpdateDeviceRequest":         ctor[UpdateDeviceRequest](),
	"files-api/TokenResponse":               ctor[TokenResponse](),
	"files-api/CreateEnrollmentCodeRequest": ctor[CreateEnrollmentCodeRequest](),
	"files-api/EnrollmentCodeResponse":      ctor[EnrollmentCodeResponse](),
	"files-api/EnrollRequest":               ctor[EnrollRequest](),
	"files-api/EnrollResponse":              ctor[EnrollResponse](),
	"files-api/MachineStatus":               ctor[MachineStatus](),
	"files-api/MachineSizesResponse":        ctor[MachineSizesResponse](),
	"files-api/MachineStopRequest":          ctor[MachineStopRequest](),
	"files-api/MachineResizeRequest":        ctor[MachineResizeRequest](),
	"files-api/PortsStatus":                 ctor[PortsStatus](),
	"files-api/Forward":                     ctor[Forward](),
	"files-api/CreateForwardRequest":        ctor[CreateForwardRequest](),
	"files-api/ModeResponse":                ctor[ModeResponse](),
	"files-api/SetModeRequest":              ctor[SetModeRequest](),
	"files-api/DeploymentStatus":            ctor[DeploymentStatus](),
	"files-api/HealthResponse":              ctor[HealthResponse](),
	"files-api/BootstrapRequest":            ctor[BootstrapRequest](),
	"files-api/BootstrapResponse":           ctor[BootstrapResponse](),
	"files-api/SetupCodeResponse":           ctor[SetupCodeResponse](),
	"files-api/AdminTokenResponse":          ctor[AdminTokenResponse](),
	"files-api/RegisterOptionsRequest":      ctor[RegisterOptionsRequest](),
	"files-api/RegisterOptionsResponse":     ctor[RegisterOptionsResponse](),
	"files-api/RegisterVerifyRequest":       ctor[RegisterVerifyRequest](),
	"files-api/RegisterVerifyResponse":      ctor[RegisterVerifyResponse](),
	"files-api/LoginOptionsResponse":        ctor[LoginOptionsResponse](),
	"files-api/LoginVerifyRequest":          ctor[LoginVerifyRequest](),
	"files-api/WebSessionResponse":          ctor[WebSessionResponse](),
	"files-api/MeResponse":                  ctor[MeResponse](),
	"files-api/PasskeysResponse":            ctor[PasskeysResponse](),
	"files-api/UpdatePasskeyRequest":        ctor[UpdatePasskeyRequest](),
	"files-api/WebSessionsResponse":         ctor[WebSessionsResponse](),
	"files-api/AppPasswordsResponse":        ctor[AppPasswordsResponse](),
	"files-api/CreateAppPasswordRequest":    ctor[CreateAppPasswordRequest](),
	"files-api/CreateAppPasswordResponse":   ctor[CreateAppPasswordResponse](),

	"files-api/BlobBatchGetRequest":             ctor[BlobBatchGetRequest](),
	"files-api/PurgeRequest":                    ctor[PurgeRequest](),
	"files-api/PurgeResponse":                   ctor[PurgeResponse](),
	"files-api/LoginOptionsRequest":             ctor[LoginOptionsRequest](),
	"files-api/AdminTokenRequestCreateRequest":  ctor[AdminTokenRequestCreateRequest](),
	"files-api/AdminTokenRequest":               ctor[AdminTokenRequest](),
	"files-api/AdminTokenRequestApproveRequest": ctor[AdminTokenRequestApproveRequest](),

	"files-api/EnrollWaitingResponse": ctor[EnrollWaitingResponse](),
	"files-api/EnrollCheckRequest":    ctor[EnrollCheckRequest](),
	"files-api/AnswerAddRequest":      ctor[AnswerAddRequest](),
	"files-api/AddHubAnswer":          ctor[AddHubAnswer](),
	"files-api/AddFailure":            ctor[AddFailure](),

	"files-api/JoinDoorResponse":      ctor[JoinDoorResponse](),
	"files-api/CreateJoinRequest":     ctor[CreateJoinRequest](),
	"files-api/JoinOpenResponse":      ctor[JoinOpenResponse](),
	"files-api/JoinWaitResponse":      ctor[JoinWaitResponse](),
	"files-api/JoinAgainRequest":      ctor[JoinAgainRequest](),
	"files-api/JoinDeviceRequest":     ctor[JoinDeviceRequest](),
	"files-api/JoinWithdrawRequest":   ctor[JoinWithdrawRequest](),
	"files-api/JoinDeviceResponse":    ctor[JoinDeviceResponse](),
	"files-api/JoinYesOptionsRequest": ctor[JoinYesOptionsRequest](),
	"files-api/JoinRequest":           ctor[JoinRequest](),

	"push/PushStatus":            ctor[PushStatus](),
	"push/UpdatePushRequest":     ctor[UpdatePushRequest](),
	"push/AddPushAddressRequest": ctor[AddPushAddressRequest](),
	"push/PushAddress":           ctor[PushAddress](),
	"push/PushTestRequest":       ctor[PushTestRequest](),
	"push/PushTestResponse":      ctor[PushTestResponse](),
	"push/PushMessage":           ctor[PushMessage](),

	"values/ValuesView":               ctor[ValuesView](),
	"values/PutValuesFileRequest":     ctor[PutValuesFileRequest](),
	"values/PutValuesFileResponse":    ctor[PutValuesFileResponse](),
	"values/MyValuesResponse":         ctor[MyValuesResponse](),
	"values/MyValuesCopy":             ctor[MyValuesCopy](),
	"values/ValuesText":               ctor[ValuesText](),
	"values/RecoveryCopies":           ctor[RecoveryCopies](),
	"values/ValuesYesOptionsRequest":  ctor[ValuesYesOptionsRequest](),
	"values/ValuesYesOptionsResponse": ctor[ValuesYesOptionsResponse](),
	"values/ValuesYes":                ctor[ValuesYes](),
	"values/ValuesYesStatement":       ctor[ValuesYesStatement](),
	"values/ValuesAgainRequest":       ctor[ValuesAgainRequest](),
	"values/ValuesHaveRequest":        ctor[ValuesHaveRequest](),
	"values/ValuesRefusedRequest":     ctor[ValuesRefusedRequest](),
	"values/ValuesHoldEndRequest":     ctor[ValuesHoldEndRequest](),
	"values/OwnerKeyStatement":        ctor[OwnerKeyStatement](),
	"values/OwnerCopiesResponse":      ctor[OwnerCopiesResponse](),
	"values/PutOwnerCopiesRequest":    ctor[PutOwnerCopiesRequest](),
	"values/SealVectors":              ctor[SealVectors](),

	"trust/Signed":            ctor[Signed](),
	"trust/ChangeSigned":      ctor[ChangeSigned](),
	"trust/HeldDeletesText":   ctor[HeldDeletesText](),
	"trust/HereText":          ctor[HereText](),
	"trust/CompareRequest":    ctor[CompareRequest](),
	"trust/CompareAnswer":     ctor[CompareAnswer](),
	"trust/MachineList":       ctor[MachineList](),
	"trust/TokenText":         ctor[TokenText](),
	"trust/TokenAnswer":       ctor[TokenAnswer](),
	"trust/ListsAnswer":       ctor[ListsAnswer](),
	"trust/JoinAsk":           ctor[JoinAsk](),
	"trust/JoinView":          ctor[JoinView](),
	"trust/JoinCommit":        ctor[JoinCommit](),
	"trust/JoinAnswer":        ctor[JoinAnswer](),
	"trust/JoinOpen":          ctor[JoinOpen](),
	"trust/JoinReady":         ctor[JoinReady](),
	"trust/JoinNo":            ctor[JoinNo](),
	"trust/JoinReadyText":     ctor[JoinReadyText](),
	"trust/RunnerKeys":        ctor[RunnerKeys](),
	"trust/RunnerTrust":       ctor[RunnerTrust](),
	"trust/RunnerTrustAnswer": ctor[RunnerTrustAnswer](),
	"trust/SignedVectors":     ctor[SignedVectors](),
}

// eventDataDefs are the per-type event data defs (checked through DecodeData, not as roots).
var eventDataDefs = map[EventType]string{
	EventACPUpdate:            "stream/AcpUpdateData",
	EventTurnStarted:          "stream/TurnStartedData",
	EventTurnEnded:            "stream/TurnEndedData",
	EventPermissionRequested:  "stream/PermissionRequestedData",
	EventPermissionResolved:   "stream/PermissionResolvedData",
	EventElicitationRequested: "stream/ElicitationRequestedData",
	EventElicitationResolved:  "stream/ElicitationResolvedData",
	EventHandoff:              "stream/HandoffData",
	EventSessionError:         "stream/SessionErrorData",
	EventRetract:              "stream/RetractData",
}

// ---------------------------------------------------------------------------------------------
// Schema access
// ---------------------------------------------------------------------------------------------

type node struct {
	v    any
	file string
}

type schemaSet map[string]map[string]any

var loadedSchemas schemaSet

func schemas(t *testing.T) schemaSet {
	t.Helper()
	if loadedSchemas != nil {
		return loadedSchemas
	}
	s := schemaSet{}
	files, err := filepath.Glob(filepath.Join(contractsDir, "schema", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no schemas: %v", err)
	}
	for _, f := range files {
		var doc map[string]any
		readJSON(t, f, &doc)
		stem := strings.TrimSuffix(filepath.Base(f), ".json")
		if doc["$id"] != SchemaBase+stem+".json" {
			t.Errorf("%s: $id %v", f, doc["$id"])
		}
		s[stem] = doc
	}
	loadedSchemas = s
	return s
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// ref resolves a $ref relative to file; ok is false for the vendored ACP schema.
func (s schemaSet) ref(file, ref string) (node, bool) {
	ref = strings.TrimPrefix(ref, SchemaBase)
	target, frag, _ := strings.Cut(ref, "#")
	if target != "" {
		if strings.HasPrefix(target, "vendor/") {
			return node{}, false
		}
		file = strings.TrimSuffix(target, ".json")
	}
	var cur any = map[string]any(s[file])
	for _, part := range strings.Split(strings.TrimPrefix(frag, "/"), "/") {
		if part == "" {
			continue
		}
		cur = cur.(map[string]any)[part]
	}
	if cur == nil {
		panic("unresolved $ref " + ref + " in " + file)
	}
	return node{cur, file}, true
}

func (s schemaSet) def(key string) node {
	stem, name, _ := strings.Cut(key, "/")
	n, _ := s.ref(stem, "#/$defs/"+name)
	return n
}

func members(m map[string]any, keys ...string) []any {
	var out []any
	for _, k := range keys {
		if arr, ok := m[k].([]any); ok {
			out = append(out, arr...)
		} else if sub, ok := m[k].(map[string]any); ok {
			out = append(out, sub)
		}
	}
	return out
}

// props collects the declared properties of n (through $ref, allOf/anyOf/oneOf, if/then/else and
// object consts); forbidden holds properties declared `false` outside conditional branches.
func (s schemaSet) props(n node, out map[string][]node, forbidden map[string]bool) {
	s.collectProps(n, out, forbidden, false)
}

func (s schemaSet) collectProps(n node, out map[string][]node, forbidden map[string]bool, cond bool) {
	m, ok := n.v.(map[string]any)
	if !ok {
		return
	}
	if r, ok := m["$ref"].(string); ok {
		if target, ok := s.ref(n.file, r); ok {
			s.collectProps(target, out, forbidden, cond)
		}
	}
	if c, ok := m["const"].(map[string]any); ok {
		for k, v := range c {
			out[k] = append(out[k], node{map[string]any{"const": v}, n.file})
		}
	}
	if p, ok := m["properties"].(map[string]any); ok {
		for k, v := range p {
			if v == false {
				if !cond {
					forbidden[k] = true
				}
				continue
			}
			out[k] = append(out[k], node{v, n.file})
		}
	}
	for _, sub := range members(m, "allOf") {
		s.collectProps(node{sub, n.file}, out, forbidden, cond)
	}
	for _, sub := range members(m, "anyOf", "oneOf", "then", "else") {
		s.collectProps(node{sub, n.file}, out, forbidden, true)
	}
}

// required returns the properties required in every alternative of n.
func (s schemaSet) required(n node) map[string]bool {
	out := map[string]bool{}
	m, ok := n.v.(map[string]any)
	if !ok {
		return out
	}
	for _, r := range members(m, "required") {
		out[r.(string)] = true
	}
	if c, ok := m["const"].(map[string]any); ok {
		for k := range c {
			out[k] = true
		}
	}
	if r, ok := m["$ref"].(string); ok {
		if target, ok := s.ref(n.file, r); ok {
			for k := range s.required(target) {
				out[k] = true
			}
		}
	}
	for _, sub := range members(m, "allOf") {
		for k := range s.required(node{sub, n.file}) {
			out[k] = true
		}
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		var common map[string]bool
		for _, sub := range members(m, key) {
			if s.types(node{sub, n.file})["null"] && len(s.types(node{sub, n.file})) == 1 {
				continue
			}
			req := s.required(node{sub, n.file})
			if common == nil {
				common = req
				continue
			}
			for k := range common {
				if !req[k] {
					delete(common, k)
				}
			}
		}
		for k := range common {
			out[k] = true
		}
	}
	return out
}

func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		if v.(float64) == float64(int64(v.(float64))) {
			return "integer"
		}
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	}
	return "object"
}

// types returns the JSON types n admits; nil means unconstrained.
func (s schemaSet) types(n node) map[string]bool {
	m, ok := n.v.(map[string]any)
	if !ok {
		return nil
	}
	var out map[string]bool
	intersect := func(set map[string]bool) {
		if set == nil {
			return
		}
		if out == nil {
			out = set
			return
		}
		for k := range out {
			if !set[k] && !(k == "integer" && set["number"]) {
				delete(out, k)
			}
		}
	}
	own := map[string]bool{}
	switch t := m["type"].(type) {
	case string:
		own[t] = true
	case []any:
		for _, x := range t {
			own[x.(string)] = true
		}
	}
	if c, ok := m["const"]; ok {
		own[jsonType(c)] = true
	}
	for _, e := range members(m, "enum") {
		own[jsonType(e)] = true
	}
	if len(own) > 0 {
		intersect(own)
	}
	if r, ok := m["$ref"].(string); ok {
		if target, ok := s.ref(n.file, r); ok {
			intersect(s.types(target))
		} else {
			intersect(map[string]bool{"object": true}) // every ACP def Lunafold references is an object
		}
	}
	for _, sub := range members(m, "allOf") {
		intersect(s.types(node{sub, n.file}))
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		subs := members(m, key)
		if len(subs) == 0 {
			continue
		}
		union := map[string]bool{}
		for _, sub := range subs {
			ts := s.types(node{sub, n.file})
			if ts == nil {
				union = nil
				break
			}
			for k := range ts {
				union[k] = true
			}
		}
		intersect(union)
	}
	return out
}

func (s schemaSet) typesOf(nodes []node) map[string]bool {
	var out map[string]bool
	for _, n := range nodes {
		ts := s.types(n)
		if ts == nil {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		for k := range ts {
			out[k] = true
		}
	}
	return out
}

// sub finds the first "items" or "additionalProperties" schema reachable from nodes.
func (s schemaSet) sub(nodes []node, key string) []node {
	var out []node
	var walk func(n node)
	walk = func(n node) {
		m, ok := n.v.(map[string]any)
		if !ok {
			return
		}
		if v, ok := m[key]; ok && v != false {
			out = append(out, node{v, n.file})
		}
		if r, ok := m["$ref"].(string); ok {
			if target, ok := s.ref(n.file, r); ok {
				walk(target)
			}
		}
		for _, x := range members(m, "allOf", "anyOf", "oneOf") {
			walk(node{x, n.file})
		}
	}
	for _, n := range nodes {
		walk(n)
	}
	return out
}

func (s schemaSet) isACP(nodes []node) bool {
	for _, n := range nodes {
		m, ok := n.v.(map[string]any)
		if !ok {
			continue
		}
		if r, ok := m["$ref"].(string); ok {
			if _, ok := s.ref(n.file, r); !ok {
				return true
			}
			target, _ := s.ref(n.file, r)
			if s.isACP([]node{target}) {
				return true
			}
		}
		for _, x := range members(m, "allOf") {
			if s.isACP([]node{{x, n.file}}) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------------------------
// Go type checks against the schemas
// ---------------------------------------------------------------------------------------------

var (
	rawMessageType = reflect.TypeFor[json.RawMessage]()
	marshalerType  = reflect.TypeFor[json.Marshaler]()
)

func isOptional(t reflect.Type) bool { return strings.HasPrefix(t.Name(), "Optional[") }

type goField struct {
	name, omit string
	typ        reflect.Type
}

func jsonFields(t reflect.Type) []goField {
	var out []goField
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			out = append(out, jsonFields(f.Type)...)
			continue
		}
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if name == "" {
			name = f.Name
		}
		out = append(out, goField{name: name, omit: opts, typ: f.Type})
	}
	return out
}

type checker struct {
	s    schemaSet
	errs []string
	seen map[string]bool
}

func (c *checker) errorf(format string, args ...any) {
	c.errs = append(c.errs, fmt.Sprintf(format, args...))
}

// value checks a Go type against the schema nodes of a value.
func (c *checker) value(path string, t reflect.Type, nodes []node) {
	if len(nodes) == 0 || c.s.isACP(nodes) {
		return
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if isOptional(t) {
		f, _ := t.FieldByName("value")
		t = f.Type.Elem()
	}
	if t == rawMessageType || t.Kind() == reflect.Interface {
		return
	}
	types := c.s.typesOf(nodes)
	want := func(names ...string) {
		if types == nil {
			return
		}
		for _, n := range names {
			if types[n] {
				return
			}
		}
		keys := make([]string, 0, len(types))
		for k := range types {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		c.errorf("%s: Go %s, schema types %v", path, t, keys)
	}
	if reflect.PointerTo(t).Implements(marshalerType) || t.Implements(marshalerType) {
		return
	}
	switch t.Kind() {
	case reflect.String:
		want("string")
	case reflect.Bool:
		want("boolean")
	case reflect.Int, reflect.Int64:
		want("integer")
	case reflect.Float64:
		want("number", "integer")
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 { // bytes, which go as base64
			want("string")
			return
		}
		want("array")
		c.value(path+"[]", t.Elem(), c.s.sub(nodes, "items"))
	case reflect.Map:
		want("object")
		c.value(path+"{}", t.Elem(), c.s.sub(nodes, "additionalProperties"))
	case reflect.Struct:
		want("object")
		key := t.String() + "@" + path
		if c.seen[key] {
			return
		}
		c.seen[key] = true
		c.object(path, t, nodes)
	default:
		c.errorf("%s: unexpected Go kind %s", path, t.Kind())
	}
}

// startsAtOne says whether the schema of an integer allows nothing below 1.
func (s schemaSet) startsAtOne(nodes []node) bool {
	for _, n := range nodes {
		m, _ := n.v.(map[string]any)
		if least, ok := m["minimum"].(float64); ok && least >= 1 {
			return true
		}
		if r, ok := m["$ref"].(string); ok {
			if target, ok := s.ref(n.file, r); ok && s.startsAtOne([]node{target}) {
				return true
			}
		}
	}
	return false
}

func (c *checker) object(path string, t reflect.Type, nodes []node) {
	props := map[string][]node{}
	forbidden := map[string]bool{}
	required := map[string]bool{}
	for i, n := range nodes {
		c.s.props(n, props, forbidden)
		if i == 0 {
			required = c.s.required(n)
		}
	}
	for k := range forbidden {
		delete(props, k)
	}
	fields := jsonFields(t)
	goNames := map[string]bool{}
	for _, f := range fields {
		goNames[f.name] = true
		schemaNodes, ok := props[f.name]
		if !ok {
			c.errorf("%s: Go field %q (%s) not in schema", path, f.name, t)
			continue
		}
		// The head of a signed text is one Go type: its chain is absent in a list and required in a change.
		shared := t == reflect.TypeFor[ChangeSigned]() && f.name == "chain"
		c.field(path+"."+f.name, f, schemaNodes, required[f.name] && !shared)
	}
	for k := range props {
		if !goNames[k] {
			c.errorf("%s: schema property %q missing in Go %s", path, k, t)
		}
	}
}

func (c *checker) field(path string, f goField, nodes []node, required bool) {
	types := c.s.typesOf(nodes)
	nullable := types != nil && types["null"]
	omit := strings.Contains(f.omit, "omitempty") || strings.Contains(f.omit, "omitzero")
	t := f.typ
	nilable := t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map ||
		t.Kind() == reflect.Interface
	switch {
	case required && omit:
		c.errorf("%s: required but tagged %q", path, f.omit)
	case required && nullable && !nilable && !c.s.isACP(nodes):
		c.errorf("%s: required and nullable but Go %s cannot be nil", path, t)
	case required && isOptional(t):
		c.errorf("%s: required but Optional", path)
	case !required && nullable && !isOptional(t):
		c.errorf("%s: optional and nullable needs Optional[T], Go %s", path, t)
	case !required && !nullable && isOptional(t):
		c.errorf("%s: optional, not nullable, but Optional", path)
	case !required && !omit:
		c.errorf("%s: optional but not omitted when empty", path)
	case !required && !nullable && !nilable:
		ok := t.Kind() == reflect.String && strings.Contains(f.omit, "omitempty")
		if t.Kind() == reflect.Int64 && strings.Contains(f.omit, "omitempty") {
			// 0 is no value of a field that starts at 1, so it says that the field is absent.
			ok = c.s.startsAtOne(nodes)
		}
		if t.Kind() == reflect.Bool {
			for _, n := range nodes {
				if m, isMap := n.v.(map[string]any); isMap && m["const"] == true {
					ok = true
				}
			}
		}
		if !ok {
			c.errorf("%s: optional Go %s needs a pointer, slice or map", path, t)
		}
	}
	c.value(path, t, nodes)
}

func TestGoTypesMatchSchemas(t *testing.T) {
	s := schemas(t)
	c := &checker{s: s, seen: map[string]bool{}}
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range registry {
			if !yield(k) {
				return
			}
		}
	})
	for _, key := range keys {
		typ := reflect.TypeOf(registry[key]()).Elem()
		c.value(key, typ, []node{s.def(key)})
	}
	for et, key := range eventDataDefs {
		c.value(key, reflect.TypeOf(NewEventData(et)).Elem(), []node{s.def(key)})
	}
	for _, e := range c.errs {
		t.Error(e)
	}
}

func TestRegistryCoversRootDefs(t *testing.T) {
	s := schemas(t)
	roots := map[string]bool{}
	for stem, doc := range s {
		for _, r := range members(doc, "anyOf") {
			roots[stem+"/"+strings.TrimPrefix(r.(map[string]any)["$ref"].(string), "#/$defs/")] = true
		}
	}
	for k := range roots {
		if registry[k] == nil {
			t.Errorf("root def %s has no Go type in the registry", k)
		}
	}
	for k := range registry {
		if !roots[k] {
			t.Errorf("registry entry %s is not a root def", k)
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Examples
// ---------------------------------------------------------------------------------------------

var exampleName = regexp.MustCompile(`^(invalid-)?([A-Z][A-Za-z0-9]*)(?:\.([a-z0-9][a-z0-9-]*))?\.json$`)

type example struct {
	path, key string
	invalid   bool
}

func examples(t *testing.T) []example {
	t.Helper()
	s := schemas(t)
	dirs, err := os.ReadDir(filepath.Join(contractsDir, "examples"))
	if err != nil {
		t.Fatal(err)
	}
	var out []example
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if s[d.Name()] == nil {
			t.Errorf("examples/%s names no schema", d.Name())
			continue
		}
		files, err := os.ReadDir(filepath.Join(contractsDir, "examples", d.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			m := exampleName.FindStringSubmatch(f.Name())
			if m == nil {
				t.Errorf("examples/%s/%s: bad file name", d.Name(), f.Name())
				continue
			}
			out = append(out, example{filepath.Join(contractsDir, "examples", d.Name(), f.Name()), d.Name() + "/" + m[2], m[1] != ""})
		}
	}
	if len(out) == 0 {
		t.Fatal("no examples")
	}
	return out
}

func strictDecode(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data")
	}
	return nil
}

func decodeAny(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return v
}

// jsonEqual compares decoded JSON values; numbers compare by value.
func jsonEqual(a, b any, path string) string {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok {
			return path + ": object vs " + fmt.Sprint(b)
		}
		for k := range av {
			if _, ok := bv[k]; !ok {
				return path + "." + k + ": dropped on re-encode"
			}
		}
		for k := range bv {
			if _, ok := av[k]; !ok {
				return path + "." + k + ": added on re-encode"
			}
			if d := jsonEqual(av[k], bv[k], path+"."+k); d != "" {
				return d
			}
		}
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return path + ": array differs"
		}
		for i := range av {
			if d := jsonEqual(av[i], bv[i], path+"["+strconv.Itoa(i)+"]"); d != "" {
				return d
			}
		}
	case json.Number:
		bv, ok := b.(json.Number)
		x, okx := new(big.Rat).SetString(string(av))
		y, oky := new(big.Rat).SetString(string(bv))
		if !ok || !okx || !oky || x.Cmp(y) != 0 {
			return fmt.Sprintf("%s: %v vs %v", path, a, b)
		}
	default:
		if a != b {
			return fmt.Sprintf("%s: %v vs %v", path, a, b)
		}
	}
	return ""
}

func TestExamplesRoundTrip(t *testing.T) {
	count := 0
	for _, ex := range examples(t) {
		if ex.invalid {
			continue
		}
		newV := registry[ex.key]
		if newV == nil {
			t.Errorf("%s: no Go type for %s", ex.path, ex.key)
			continue
		}
		raw, err := os.ReadFile(ex.path)
		if err != nil {
			t.Fatal(err)
		}
		v := newV()
		if err := strictDecode(raw, v); err != nil {
			t.Errorf("%s: strict decode into %T: %v", ex.path, v, err)
			continue
		}
		out, err := Marshal(v)
		if err != nil {
			t.Errorf("%s: encode: %v", ex.path, err)
			continue
		}
		if d := jsonEqual(decodeAny(t, raw), decodeAny(t, out), "$"); d != "" {
			t.Errorf("%s: round trip differs at %s", ex.path, d)
		}
		walk(reflect.ValueOf(v), func(x reflect.Value) {
			switch x.Interface().(type) {
			case CanonicalEventInput:
				checkEvent(t, ex.path, x.Interface().(CanonicalEventInput))
			case Entry:
				checkEntry(t, ex.path, x.Interface().(Entry))
			case Change:
				checkChange(t, ex.path, x.Interface().(Change))
			}
		})
		count++
	}
	t.Logf("%d valid examples round-tripped", count)
}

// walk calls fn for every struct value reachable from v.
func walk(v reflect.Value, fn func(reflect.Value)) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			walk(v.Elem(), fn)
		}
	case reflect.Struct:
		if v.CanInterface() {
			fn(v)
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				walk(v.Field(i), fn)
			}
		}
	case reflect.Slice:
		if v.Type() == rawMessageType {
			return
		}
		for i := 0; i < v.Len(); i++ {
			walk(v.Index(i), fn)
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			walk(v.MapIndex(k), fn)
		}
	}
}

func checkEvent(t *testing.T, path string, e CanonicalEventInput) {
	t.Helper()
	var compact bytes.Buffer
	if err := json.Compact(&compact, e.Data); err != nil {
		t.Errorf("%s %s: data: %v", path, e.EventKey, err)
		return
	}
	if got := SHA256Hex(compact.Bytes()); got != e.ContentHash {
		t.Errorf("%s %s: contentHash %s, sha256(data) %s", path, e.EventKey, e.ContentHash, got)
	}
	d := NewEventData(e.Type)
	if d == nil {
		t.Errorf("%s %s: unknown type %s", path, e.EventKey, e.Type)
		return
	}
	if err := strictDecode(e.Data, d); err != nil {
		t.Errorf("%s %s: strict decode %T: %v", path, e.EventKey, d, err)
		return
	}
	out, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if diff := jsonEqual(decodeAny(t, e.Data), decodeAny(t, out), "data"); diff != "" {
		t.Errorf("%s %s: data round trip differs at %s", path, e.EventKey, diff)
	}
}

func checkEntry(t *testing.T, path string, e Entry) {
	t.Helper()
	switch e.Kind {
	case EntryFile:
		if e.Chunks != nil {
			var size int64
			for _, c := range e.Chunks {
				size += c.Size
			}
			if size != e.Size || ContentID(e.Chunks) != e.ContentID {
				t.Errorf("%s %q: size/contentId do not match chunks", path, e.Path)
			}
		}
	case EntrySymlink:
		if SymlinkContentID(e.Target) != e.ContentID || int64(len(e.Target)) != e.Size {
			t.Errorf("%s %q: symlink contentId/size do not match target", path, e.Path)
		}
	}
	if e.Etag != nil && *e.Etag != ETag(e.ContentID) {
		t.Errorf("%s %q: etag %s is not the quoted contentId", path, e.Path, *e.Etag)
	}
}

func checkChange(t *testing.T, path string, c Change) {
	t.Helper()
	if c.Op != OpPut {
		return
	}
	switch {
	case c.Kind == EntryFile && c.Chunks != nil && ContentID(c.Chunks) != c.ContentID:
		t.Errorf("%s put %q: contentId does not match chunks", path, c.Path)
	case c.Kind == EntrySymlink && SymlinkContentID(c.Target) != c.ContentID:
		t.Errorf("%s put %q: contentId does not match target", path, c.Path)
	}
}

// ---------------------------------------------------------------------------------------------
// Names and constants
// ---------------------------------------------------------------------------------------------

func enumOf(t *testing.T, n node) []string {
	t.Helper()
	m := n.v.(map[string]any)
	var out []string
	for _, e := range members(m, "enum") {
		out = append(out, e.(string))
	}
	return out
}

func TestCodesAndEnumsMatchSchemas(t *testing.T) {
	s := schemas(t)
	codes := enumOf(t, s.def("common/ErrorCode"))
	if len(codes) != len(ErrorCodes) {
		t.Errorf("ErrorCodes has %d codes, schema %d", len(ErrorCodes), len(codes))
	}
	for _, c := range codes {
		if _, ok := ErrorCodes[ErrorCode(c)]; !ok {
			t.Errorf("error code %s missing in ErrorCodes", c)
		}
	}
	var warnings []string
	for _, w := range WarningCodes {
		warnings = append(warnings, string(w))
	}
	if got := enumOf(t, s.def("common/WarningCode")); !slices.Equal(got, warnings) {
		t.Errorf("WarningCodes %v, schema %v", warnings, got)
	}
	var events []string
	for _, e := range EventTypes {
		events = append(events, string(e))
	}
	if got := enumOf(t, s.def("stream/EventType")); !slices.Equal(got, events) {
		t.Errorf("EventTypes %v, schema %v", events, got)
	}
	var groups []string
	for _, g := range TrustGroups {
		groups = append(groups, string(g))
	}
	if got := enumOf(t, s.def("stream/TrustGroup")); !slices.Equal(got, groups) {
		t.Errorf("TrustGroups %v, schema %v", groups, got)
	}
	for def, want := range map[string][]string{
		"stream/CanonicalSessionUpdate": CanonicalSessionUpdates,
		"stream/EphemeralSessionUpdate": EphemeralSessionUpdates,
	} {
		props := map[string][]node{}
		s.props(s.def(def), props, map[string]bool{})
		var got []string
		for _, n := range props["sessionUpdate"] {
			got = append(got, enumOf(t, n)...)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: Go %v, schema %v", def, want, got)
		}
	}
}

func TestMessagesMatchSchemas(t *testing.T) {
	s := schemas(t)
	for key, newV := range registry {
		if !strings.HasSuffix(key, "Msg") {
			continue
		}
		m, ok := newV().(Message)
		if !ok {
			t.Errorf("%s does not implement Message", key)
			continue
		}
		props := map[string][]node{}
		s.props(s.def(key), props, map[string]bool{})
		var typ string
		for _, n := range props["type"] {
			if c, ok := n.v.(map[string]any)["const"].(string); ok {
				typ = c
			}
		}
		if m.MsgType() != typ {
			t.Errorf("%s: MsgType %q, schema %q", key, m.MsgType(), typ)
		}
		found := false
		for _, ch := range []Channel{DeviceChannel, ViewerChannel} {
			if got := NewMessage(ch, typ); got != nil && reflect.TypeOf(got) == reflect.TypeOf(m) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: NewMessage does not return it on any channel", key)
		}
	}
	for ch, factories := range channelMessages {
		for typ, f := range factories {
			name := strings.TrimPrefix(reflect.TypeOf(f()).Elem().Name(), "")
			if registry["stream/"+name] == nil {
				t.Errorf("channel %d type %s: %s is not a schema message", ch, typ, name)
			}
		}
	}
}

func TestDecodeMessageExamples(t *testing.T) {
	for _, ex := range examples(t) {
		if ex.invalid || !strings.HasPrefix(ex.key, "stream/") || !strings.HasSuffix(ex.key, "Msg") {
			continue
		}
		raw, err := os.ReadFile(ex.path)
		if err != nil {
			t.Fatal(err)
		}
		want := reflect.TypeOf(registry[ex.key]())
		ok := false
		for _, ch := range []Channel{DeviceChannel, ViewerChannel} {
			m, err := DecodeMessage(ch, raw)
			if err == nil && reflect.TypeOf(m) == want {
				ok = true
			}
		}
		if !ok {
			t.Errorf("%s: DecodeMessage never yields %s", ex.path, want)
		}
	}
	m, err := DecodeMessage(DeviceChannel, []byte(`{"v":1,"type":"future.thing","id":"m1","ts":1}`))
	if u, ok := m.(*UnknownMsg); err != nil || !ok || u.ID != "m1" || u.MsgType() != "future.thing" {
		t.Errorf("unknown type: %#v %v", m, err)
	}
	if _, err := DecodeMessage(DeviceChannel, []byte(`{"v":2,"type":"ping"}`)); !IsCode(err, CodeUnsupportedVersion) {
		t.Errorf("v2: %v", err)
	}
}

func TestStampAndEncode(t *testing.T) {
	out, err := EncodeMessage(&LeaseRenewMsg{Leases: []HeldLease{{SessionID: "s", Epoch: 2}}}, "m1", 5)
	if err != nil || string(out) != `{"v":1,"type":"lease.renew","id":"m1","ts":5,"leases":[{"sessionId":"s","epoch":2}]}` {
		t.Errorf("lease.renew: %s %v", out, err)
	}
	out, _ = EncodeMessage(&AckMsg{ReplyTo: "m1"}, "ignored", 6)
	if string(out) != `{"v":1,"type":"ack","ts":6,"replyTo":"m1"}` {
		t.Errorf("ack: %s", out)
	}
	out, _ = EncodeMessage(&PingMsg{}, "x", 7)
	if string(out) != `{"v":1,"type":"ping"}` {
		t.Errorf("ping: %s", out)
	}
}

func TestDefaultsMatchConfigTable(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contractsDir, "config.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(raw), "\n## 9.")
	section, _, _ = strings.Cut(section, "\n## ")
	rows := 0
	for _, line := range strings.Split(section, "\n") {
		cols := strings.Split(line, "|")
		if len(cols) < 6 || !strings.HasPrefix(strings.TrimSpace(cols[2]), "`") {
			continue
		}
		rows++
		name := strings.Trim(strings.TrimSpace(cols[2]), "`")
		value, free := strings.TrimSpace(cols[3]), strings.TrimSpace(cols[4])
		got, ok := Defaults[name]
		if !ok {
			t.Errorf("%s missing in Defaults", name)
			continue
		}
		var want any
		switch {
		case value == "—":
			want = nil
		case strings.HasPrefix(value, "["):
			var list []int64
			for _, p := range strings.Split(strings.Trim(value, "[]"), ",") {
				n, _ := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
				list = append(list, n)
			}
			want = list
		default:
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				want = n
			} else {
				want = value
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Go %v, config.md %v", name, got, want)
		}
		fv, hasFree := FreePlanDefaults[name]
		if free == "" && hasFree {
			t.Errorf("%s: FreePlanDefaults has %d, config.md none", name, fv)
		}
		if free != "" && strconv.FormatInt(fv, 10) != free {
			t.Errorf("%s: free %d, config.md %s", name, fv, free)
		}
	}
	if rows != len(Defaults) {
		t.Errorf("config.md §9 has %d rows, Defaults %d", rows, len(Defaults))
	}
	if c := CapsFor(PlanFree); c.WorkerCPUMs != 10 || c.WebdavPutMaxBytes != FreeWebdavPutMaxBytes {
		t.Errorf("CapsFor(free) = %+v", c)
	}
}

// D-342 (from design rule D-486, 5.3 point 10): the default mode asks and is on the list a device takes from the web;
// no list and no default holds a mode in which a model or nothing answers. D-370: the owner's yes opens modes of the
// refused ones only, never dontAsk, and every mode of the picker has a name. contracts/ts says the same.
func TestSessionModesAsk(t *testing.T) {
	if !slices.Contains(DefaultRemoteSessionModes, DefaultSessionMode) || !slices.Contains(AskFirstAgentModes, DefaultSessionMode) {
		t.Errorf("DefaultSessionMode %q: not on DefaultRemoteSessionModes %v or AskFirstAgentModes %v", DefaultSessionMode, DefaultRemoteSessionModes, AskFirstAgentModes)
	}
	for _, m := range NeverRemoteSessionModes {
		if m == DefaultSessionMode || slices.Contains(DefaultRemoteSessionModes, m) || slices.Contains(AskFirstAgentModes, m) {
			t.Errorf("%q of NeverRemoteSessionModes is a default or on a list", m)
		}
	}
	for _, m := range OwnerYesModes {
		if m == "dontAsk" || !slices.Contains(NeverRemoteSessionModes, m) {
			t.Errorf("%q of OwnerYesModes needs no yes, or is never offered", m)
		}
	}
	raw, err := os.ReadFile(filepath.Join(contractsDir, "ts", "src", "index.ts"))
	if err != nil {
		t.Fatal(err)
	}
	names := regexp.MustCompile(`(?s)\nexport const SESSION_MODE_NAMES: [^=]* = \{\n(.*?)\n\};`).FindSubmatch(raw)
	if names == nil {
		t.Fatal("index.ts has no SESSION_MODE_NAMES")
	}
	var lines []string
	for _, m := range append(slices.Clone(DefaultRemoteSessionModes), OwnerYesModes...) {
		lines = append(lines, "  "+m+": "+strconv.Quote(SessionModeName(m))+",")
	}
	if got := strings.Join(lines, "\n"); got != string(names[1]) {
		t.Errorf("index.ts SESSION_MODE_NAMES:\n%s\nGo SessionModeName:\n%s", names[1], got)
	}
	for name, want := range map[string][]string{"DEFAULT_REMOTE_SESSION_MODES": DefaultRemoteSessionModes, "NEVER_REMOTE_SESSION_MODES": NeverRemoteSessionModes, "OWNER_YES_MODES": OwnerYesModes, "ASK_FIRST_AGENT_MODES": AskFirstAgentModes} {
		m := regexp.MustCompile(`(?m)^export const ` + name + ` = (\[[^\]]*\]) as const;`).FindSubmatch(raw)
		var got []string
		if m == nil || json.Unmarshal(m[1], &got) != nil || !slices.Equal(got, want) {
			t.Errorf("index.ts %s: %s, Go %v", name, m, want)
		}
	}
	for name, want := range map[string]string{"DEFAULT_SESSION_MODE": DefaultSessionMode, "HANDOVER_START": HandoverStart} {
		if m := regexp.MustCompile(`(?m)^export const ` + name + ` = "([^"]*)";`).FindSubmatch(raw); m == nil || string(m[1]) != want {
			t.Errorf("index.ts %s: %s, Go %q", name, m, want)
		}
	}
}

// D-371: the example of the owner's yes has its one form, any other form is refused, and the passkey it names signed the
// statement's hash. contracts/ts checks the same files.
func TestOwnerYesExample(t *testing.T) {
	read := func(name string, v any) {
		raw, err := os.ReadFile(filepath.Join(contractsDir, "examples", "auth", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := strictDecode(raw, v); err != nil {
			t.Fatal(name, err)
		}
	}
	var proof OwnerProof
	var want OwnerYesStatement
	read("OwnerProof.json", &proof)
	read("OwnerYesStatement.json", &want)
	text := proof.Yes.Statement
	got, err := ParseOwnerYesStatement(text)
	if err != nil || !reflect.DeepEqual(got, want) || want.Text() != text {
		t.Fatalf("parsed %+v (%v), want %+v written as %s", got, err, want, text)
	}
	for what, bad := range map[string]string{
		"another kind":          strings.Replace(text, "owner-yes", "owner-passkey", 1),
		"another version":       strings.Replace(text, `"v":1`, `"v":2`, 1),
		"a repeated key":        strings.Replace(text, `"v":1`, `"v":1,"v":1`, 1),
		"an unknown key":        strings.Replace(text, `"v":1`, `"v":1,"x":1`, 1),
		"a key in another case": strings.Replace(text, `"modes"`, `"Modes"`, 1),
		"a space":               strings.Replace(text, `"v":1`, `"v": 1`, 1),
		"more after it":         text + " ",
		"no JSON":               "owner-yes",
	} {
		if s, err := ParseOwnerYesStatement(bad); err == nil {
			t.Errorf("%s: taken as %+v", what, s)
		}
	}

	b64 := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	clientData, sum := b64(proof.Yes.ClientDataJSON), sha256.Sum256([]byte(text))
	var client struct{ Type, Challenge, Origin string }
	if err := json.Unmarshal(clientData, &client); err != nil || client.Type != "webauthn.get" || client.Challenge != base64.RawURLEncoding.EncodeToString(sum[:]) || client.Origin != "https://lunafold.example.com" {
		t.Fatalf("clientDataJSON %s (%v)", clientData, err)
	}
	i := slices.IndexFunc(proof.Passkeys, func(p OwnerPasskey) bool { return p.PasskeyID == want.PasskeyID })
	key, err := x509.ParsePKIXPublicKey(b64(proof.Passkeys[i].PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	clientHash := sha256.Sum256(clientData)
	signed := sha256.Sum256(append(b64(proof.Yes.AuthenticatorData), clientHash[:]...))
	if !ecdsa.VerifyASN1(key.(*ecdsa.PublicKey), signed[:], b64(proof.Yes.Signature)) {
		t.Fatal("the signature does not verify")
	}
}

// D-722: the example of a new computer's yes has its one form, any other form is refused, its hashes are those of the claim
// and the number in the other examples, and the passkey it names signed the statement's hash. contracts/ts checks the same
// files.
func TestJoinExample(t *testing.T) {
	read := func(name string, v any) {
		raw, err := os.ReadFile(filepath.Join(contractsDir, "examples", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := strictDecode(raw, v); err != nil {
			t.Fatal(name, err)
		}
	}
	var yes JoinYes
	var want JoinStatement
	var claim JoinDeviceRequest
	var ask CreateJoinRequest
	var wait JoinWaitResponse
	read("auth/JoinYes.json", &yes)
	read("auth/JoinStatement.json", &want)
	read("files-api/JoinDeviceRequest.json", &claim)
	read("files-api/CreateJoinRequest.json", &ask)
	read("files-api/JoinWaitResponse.approved.json", &wait)
	if wait.Yes == nil || *wait.Yes != yes {
		t.Fatal("the waiting computer gets another yes than the example")
	}
	text := yes.Statement
	got, err := ParseJoinStatement(text)
	if err != nil || got != want || want.Text() != text {
		t.Fatalf("parsed %+v (%v), want %+v written as %s", got, err, want, text)
	}
	for what, bad := range map[string]string{
		"another kind":    strings.Replace(text, "join", "owner-yes", 1),
		"another version": strings.Replace(text, `"v":1`, `"v":2`, 1),
		"a repeated key":  strings.Replace(text, `"v":1`, `"v":1,"v":1`, 1),
		"an unknown key":  strings.Replace(text, `"v":1`, `"v":1,"x":1`, 1),
		"a space":         strings.Replace(text, `"v":1`, `"v": 1`, 1),
		"more after it":   text + " ",
		"no JSON":         "join",
	} {
		if s, err := ParseJoinStatement(bad); err == nil {
			t.Errorf("%s: taken as %+v", what, s)
		}
	}
	hash := func(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }
	if hash(claim.Claim) != want.ClaimSha256 || ask.ClaimSha256 != want.ClaimSha256 || hash(JoinNumberText(claim.Claim, want.Number)) != ask.NumberSha256 {
		t.Fatal("the hashes of the claim and of the number are not those of the examples")
	}
	b64 := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	clientData, sum := b64(yes.ClientDataJSON), sha256.Sum256([]byte(text))
	var client struct{ Type, Challenge, Origin string }
	if err := json.Unmarshal(clientData, &client); err != nil || client.Type != "webauthn.get" || client.Challenge != base64.RawURLEncoding.EncodeToString(sum[:]) || client.Origin != "https://"+want.Host {
		t.Fatalf("clientDataJSON %s (%v)", clientData, err)
	}
	i := slices.IndexFunc(wait.Passkeys, func(p OwnerPasskey) bool { return p.PasskeyID == want.PasskeyID })
	if i < 0 {
		t.Fatal("the passkey that signs is not on the list")
	}
	key, err := x509.ParsePKIXPublicKey(b64(wait.Passkeys[i].PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	clientHash := sha256.Sum256(clientData)
	signed := sha256.Sum256(append(b64(yes.AuthenticatorData), clientHash[:]...))
	if !ecdsa.VerifyASN1(key.(*ecdsa.PublicKey), signed[:], b64(yes.Signature)) {
		t.Fatal("the signature does not verify")
	}
}

// D-521: both ends and the router name the tunnel alike, and its ready message is the same bytes.
func TestTunnelNamesMatch(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contractsDir, "ts", "src", "index.ts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{`export const TUNNEL_SUBPROTOCOL = "` + TunnelSubprotocol + `";`, `export const TUNNEL_READY = '` + TunnelReady + `';`} {
		if !bytes.Contains(raw, []byte("\n"+line+"\n")) {
			t.Errorf("index.ts has no line %s", line)
		}
	}
}

// D-344, D-345: the trust groups and the handoff notice's title are the same in Go and contracts/ts, and a device's
// list is sorted, without repeats, with names cut and at most trustItemsMax items.
func TestFolderTrustList(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contractsDir, "ts", "src", "index.ts"))
	if err != nil {
		t.Fatal(err)
	}
	var groups []TrustGroup
	if m := regexp.MustCompile(`(?m)^export const TRUST_GROUPS = (\[[^\]]*\]) as const;`).FindSubmatch(raw); m == nil || json.Unmarshal(m[1], &groups) != nil || !slices.Equal(groups, TrustGroups) {
		t.Errorf("index.ts TRUST_GROUPS: %v, Go %v", groups, TrustGroups)
	}
	if m := regexp.MustCompile(`(?m)^export const TRUST_NOTICE_TITLE = "([^"]*)";`).FindSubmatch(raw); m == nil || string(m[1]) != TrustNoticeTitle {
		t.Errorf("index.ts TRUST_NOTICE_TITLE: %s, Go %q", m, TrustNoticeTitle)
	}
	long := strings.Repeat("é", TrustNameMaxChars+5)
	items := []TrustItem{
		{Group: TrustMCP, Name: "github", Digest: TrustDigest(TrustMCP, ".", "github", map[string]any{"command": "npx"})},
		{Group: TrustHooks, Name: long, Digest: TrustDigest(TrustHooks, ".", long, "x")},
		{Group: TrustMCP, Name: "github", Digest: TrustDigest(TrustMCP, ".", "github", map[string]any{"command": "npx"})},
	}
	ft := NewFolderTrust(items, true)
	if len(ft.Items) != 2 || ft.Items[0].Group != TrustHooks || len([]rune(ft.Items[0].Name)) != TrustNameMaxChars || !ft.AgentTrusted {
		t.Fatalf("list %+v", ft)
	}
	// A name with what the notice puts between two names stands in quotes there, and is another item to nobody.
	for name, want := range map[string]string{
		"Bash(npm run test:*)": `"Bash(npm run test:*)"`, "a, b": `"a, b"`, `say "x"`: `"say \"x\""`, "two\nlines": `"two\nlines"`, "left\u202eright": `"left\u202eright"`,
		"WebFetch": "WebFetch", ".claude/skills": ".claude/skills", "naïve": "naïve", "": "-",
		strings.Repeat("(", 80): `"` + strings.Repeat("(", TrustNameMaxChars-2) + `"`,
	} {
		item := NewFolderTrust([]TrustItem{{Group: TrustApprovals, Name: name, Digest: TrustDigest(TrustApprovals, ".", name, nil)}}, true).Items[0]
		if item.Name != want || len([]rune(item.Name)) > TrustNameMaxChars || item.Digest != TrustDigest(TrustApprovals, ".", name, nil) {
			t.Errorf("the name %q: %+v, want %s", name, item, want)
		}
	}
	if TrustDigest(TrustEnv, ".", "A", map[string]any{"b": 1, "a": 2}) != TrustDigest(TrustEnv, ".", "A", map[string]any{"a": 2, "b": 1}) {
		t.Fatal("digest depends on key order")
	}
	if TrustDigest(TrustEnv, ".", "A", "1") == TrustDigest(TrustEnv, "sub", "A", "1") {
		t.Fatal("the same item of two folders has one digest")
	}
	var many []TrustItem
	for i := range TrustItemsMax + 10 {
		n := fmt.Sprintf("K%03d", i)
		many = append(many, TrustItem{Group: TrustEnv, Name: n, Digest: TrustDigest(TrustEnv, ".", n, i)})
	}
	big := NewFolderTrust(many, false)
	last := big.Items[len(big.Items)-1]
	if len(big.Items) != TrustItemsMax || last.Group != TrustMore || last.Name != "11" {
		t.Fatalf("%d items, last %+v", len(big.Items), last)
	}
	many[len(many)-1].Digest = TrustDigest(TrustEnv, ".", "K265", "changed")
	if NewFolderTrust(many, false).Items[TrustItemsMax-1].Digest == last.Digest {
		t.Fatal("a change past trustItemsMax keeps the folded digest")
	}
	if got := TrustSummary(big.Items[TrustItemsMax-3:]); got != "2 environment variables (K253, K254), 11 more" {
		t.Fatalf("summary %q", got)
	}

	// What a machine adds comes first, and the list stays within trustItemsMax without losing the count or the digests.
	values := TrustItem{Group: TrustValues, Name: "6 values in 2 files", Digest: TrustDigest(TrustValues, "shop", "values", []string{"spc", "dev", "key"})}
	added := big.With(values)
	last = added.Items[len(added.Items)-1]
	if len(added.Items) != TrustItemsMax || !reflect.DeepEqual(added.Items[0], values) || last.Group != TrustMore || last.Name != "12" {
		t.Fatalf("%d items, first %+v, last %+v", len(added.Items), added.Items[0], last)
	}
	if changed := NewFolderTrust(many, false).With(values); changed.Items[TrustItemsMax-1].Digest == last.Digest {
		t.Fatal("a change past trustItemsMax keeps the folded digest of a longer list")
	}
	if small := (FolderTrust{Items: many[:1], AgentTrusted: true}).With(values); len(small.Items) != 2 || !small.AgentTrusted || len(big.Items) != TrustItemsMax {
		t.Fatalf("a short list: %+v", small)
	}
	if got := TrustSummary([]TrustItem{values, many[0]}); got != "1 environment variable (K000), 6 values in 2 files" {
		t.Fatalf("summary %q", got)
	}
}

func TestHelpers(t *testing.T) {
	id := NewID(IDPrefixTurn, testTime)
	if !strings.HasPrefix(id, "trn_") || !IsULID(id[4:]) {
		t.Errorf("NewID: %s", id)
	}
	if NewULID(testTime)[:10] != NewULID(testTime)[:10] {
		t.Error("ULID time prefix differs for the same time")
	}
	if got := ContentID(nil); got != SHA256Hex([]byte("lf1\n")) {
		t.Errorf("empty contentId %s", got)
	}
	ev, err := NewEvent(TurnEndEventKey("trn_x"), 1, TurnEndedData{TurnID: "trn_x", StopReason: TurnEndEndTurn})
	if err != nil || ev.Type != EventTurnEnded || ev.ContentHash != SHA256Hex(ev.Data) {
		t.Errorf("NewEvent: %+v %v", ev, err)
	}
	d, err := ev.DecodeData()
	if err != nil || d.(*TurnEndedData).StopReason != TurnEndEndTurn {
		t.Errorf("DecodeData: %v %v", d, err)
	}
	var o struct {
		A Optional[string] `json:"a,omitzero"`
		B Optional[string] `json:"b,omitzero"`
		C Optional[string] `json:"c,omitzero"`
	}
	if err := json.Unmarshal([]byte(`{"a":null,"b":"x"}`), &o); err != nil || !o.A.IsNull() || o.C.IsNull() || !o.C.IsZero() {
		t.Errorf("Optional decode: %+v %v", o, err)
	}
	if out, _ := Marshal(o); string(out) != `{"a":null,"b":"x"}` {
		t.Errorf("Optional encode: %s", out)
	}
	if e := NewError(CodeLocked, ""); e.Status != 423 || !e.Retryable || CodeOf(fmt.Errorf("wrap: %w", e)) != CodeLocked {
		t.Errorf("NewError: %+v", e)
	}
}
