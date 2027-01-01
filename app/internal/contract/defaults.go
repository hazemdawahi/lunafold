package contract

// Defaults (config.md §9, "the one table"). Each constant is the config.md name with the first
// letter upper-cased; Defaults maps the exact names to the Paid-plan values and FreePlanDefaults
// holds the values that differ on the Free plan. Units are in the name suffix.
const (
	DeviceHeartbeatIntervalMs    = 10000
	ViewerHeartbeatIntervalMs    = 25000
	OfflineAfterMs               = 30000
	DuplicateCheckMs             = 15000
	NewcomersMax                 = 8
	WsCloseGraceMs               = 20000
	PresenceCheckIntervalMs      = 10000
	DeviceStatusMinIntervalMs    = 5000
	WsMessageMaxBytes            = 1048576
	WsMaxInFlight                = 8
	AckTimeoutMs                 = 15000
	ReconnectBaseMs              = 1000
	ReconnectFactor              = 2
	ReconnectMaxMs               = 30000
	HubGoneAfterMs               = 600000
	ReconnectResetAfterMs        = 60000
	ViewerSocketsMax             = 32
	CloseReasonMaxBytes          = 123
	LeaseTtlMs                   = 60000
	LeaseRenewIntervalMs         = 20000
	SelfFenceMarginMs            = 15000
	LeaseGrantAckTimeoutMs       = 10000
	LeaseIdleReleaseMs           = 30000
	RevokeDeadlineMs             = 30000
	SleepFlushBudgetMs           = 20000
	SleepBudgetMarginMs          = 500
	SleepReleaseGraceMs          = 3000
	FreezeDetectMs               = 5000
	AcpCancelWaitMs              = 5000
	AgentExitWaitMs              = 5000
	ContinuationDetectMs         = 5000
	ResumeRetryCount             = 3
	ResumeRetryDelayMs           = 2000
	PendingPathsMax              = 100
	HandoffSyncStallMs           = 60000
	MachineStartTimeoutMs        = 90000
	MachineSetupTimeoutMs        = 120000
	IdleExitS                    = 600
	MachineStopTimeoutS          = 30
	FlyRestartMaxRetries         = 3
	FlyWaitTimeoutS              = 60
	FlyActionRateLimitPerS       = 1
	FlyVolumeSizeGb              = 10
	FlyFreeVolumeMaxGb           = 5
	RunnerHealthIntervalMs       = 10000
	ClaudeInstallTimeoutMs       = 300000
	ClaudeVersionsKept           = 3
	LogMaxBytes                  = 10485760
	LogFilesKept                 = 5
	FileSyncDebounceMs           = 2000
	TranscriptSyncDebounceMs     = 1000
	FullRescanIntervalS          = 3600
	HubBackAgainMax              = 10
	WatchLimitedRescanS          = 120
	SwapLookMs                   = 10
	ArrivalOrderMaxS             = 60
	MassDeleteMinFiles           = 50
	MassDeletePercent            = 30
	GuardConfirmationTtlDays     = 7
	UploadConcurrency            = 4
	BusyFileSyncMs               = 60000
	GoneLookMs                   = 250
	SyncCallGiveUpMs             = 120000
	ToolListTimeoutMs            = 20000
	BlobSendTries                = 3
	WatcherCatchUpMs             = 1000
	UnsentNamesWaitMs            = 300
	GitLockRetryMs               = 2000
	GitLockStartSlackMs          = 2000
	GitLockMaxWaitMs             = 600000
	SessionRecentDays            = 14
	KeepSessionsDays             = 3650
	SessionLazyWarnBytes         = 524288000
	SessionBackfillDayBytes      = 4294967296
	SessionBackfillIdleMs        = 5000
	SessionStepBytes             = 67108864
	SessionStepRetryMaxMs        = 300000
	SessionStepSkipMs            = 3600000
	UploadHoldRetryMs            = 600000
	UploadHoldSpreadMs           = 60000
	UploadRefusedRetryMs         = 900000
	SyncProblemsMax              = 20
	SyncTellIntervalMs           = 1000
	RootLookIntervalMs           = 60000
	TrayLookIntervalMs           = 300000
	SyncPauseMs                  = 7200000
	SyncPauseMaxMs               = 86400000
	HistoryListRows              = 20
	RestoreGapMs                 = 600000
	ConfigFileMaxBytes           = 16777216
	ConfigDeleteWaitMs           = 300000
	ConfigLostResendHours        = 24
	ConfigCommitsPerHourMax      = 30
	SetupKeptDays                = 30
	SetupTextMergeMaxBytes       = 1048576
	SetupTextMergeMaxLines       = 20000
	SetupLastValuesMax           = 2
	SetupHeldMs                  = 86400000
	SetupDevicesMs               = 3600000
	SetupAskAgainMs              = 60000
	SetupMergeRetriesMax         = 3
	SetupOldCopyMs               = 60000
	SetupConflictShownMs         = 86400000
	SetupWritesTogether          = 128
	RestoreAskMs                 = 30000
	RestoreAskWaitMs             = 2000
	RestoreSpeedMs               = 30000
	RestoreScreenMs              = 1000
	DaemonStartingMs             = 5000
	DaemonGoneMs                 = 30000
	RestoredShownMs              = 86400000
	MaxFileBytes                 = 5368709120
	ChunkMaxBytes                = 4194304
	SingleChunkMaxBytes          = 1048576
	WorkerChunkBytes             = 4194304
	CommitMaxChanges             = 1000
	CommitMaxAffectedEntries     = 10000
	CommitBodyMaxBytes           = 8388608
	CommitContentMaxBytes        = 1073741824
	IdempotencyTtlMs             = 86400000
	BlobMissingQueryMax          = 1000
	BlobBatchMaxBytes            = 8388608
	BlobBatchMaxCount            = 256
	BlobBatchItemMaxBytes        = 1048576
	BlobRecheckAfterMs           = 259200000
	DownloadRequestMaxS          = 3600
	DownloadPartKeepS            = 259200
	UploadAnswerExtraMaxMs       = 120000
	PageMax                      = 1000
	HistoryPageMax               = 100
	HistoryRetentionDays         = 30
	HistoryGivePercent           = 85
	HistoryGiveUntilPercent      = 75
	HistoryGiveMinDays           = 1
	GcGraceDays                  = 7
	BlobTouchAfterDays           = 3
	GcIntervalHours              = 24
	GcEarlyPercent               = 90
	GcEarlyIntervalHours         = 1
	GcEarlyStepPercent           = 5
	GcStepBlobs                  = 20000
	IndexCheckpointIntervalHours = 24
	MaintenanceLookIntervalMs    = 1000
	S3TimeoutMs                  = 120000
	PathMaxBytes                 = 1024
	SegmentMaxBytes              = 255
	DeviceNameMaxChars           = 32
	DeviceCapabilitiesMax        = 64
	DisplayNameMaxChars          = 64
	FileLockDefaultTtlS          = 600
	FileLockMaxTtlS              = 3600
	EditingLockTtlS              = 120
	EditingLockRefreshS          = 60
	WebdavLockTimeoutDefaultS    = 600
	WebdavLockTimeoutMaxS        = 3600
	EditorMaxBytes               = 2097152
	DownloadPrefetchChunks       = 4
	DownloadMaxChunkReads        = 45000
	ZipMaxChunkReads             = 45000
	ZipMaxEntries                = 10000
	WebdavPutMaxBytes            = 100000000
	WebdavXmlBodyMaxBytes        = 65536
	WebdavDeadPropsMax           = 32
	WebdavDeadPropValueMaxBytes  = 4096
	WebdavDeadPropsTotalMaxBytes = 16384
	WebdavSeenTtlMs              = 86400000
	WebdavPropfindMaxEntries     = 10000
	WebdavQuotaAvailableBytes    = 1099511627776
	EventPayloadMaxBytes         = 262144
	EventTextPreviewBytes        = 65536
	TitleSecretMinBytes          = 4
	EphemeralEventTtlMs          = 3600000
	EphemeralFlushIntervalMs     = 100
	EphemeralBufferMaxEvents     = 2000
	EventsPageMax                = 200
	ReplayPageMaxBytes           = 524288
	ReplayMaxEvents              = 2000
	SessionEventRetentionDays    = 90
	PromptQueueMax               = 20
	PromptMaxBytes               = 65536
	PromptDeliveryAckTimeoutMs   = 10000
	SetupCodeTtlMs               = 600000
	EnrollmentCodeTtlMs          = 3600000
	WebauthnChallengeTtlMs       = 300000
	WebauthnTimeoutMs            = 120000
	WebSessionTtlDays            = 7
	WebSessionTouchIntervalMs    = 3600000
	TokenRotationOverlapMs       = 604800000
	AppPasswordFailuresMax       = 10
	LoginFailuresMax             = 20
	CodeFailuresMax              = 10
	RateWindowMs                 = 900000
	AppPasswordTouchIntervalMs   = 3600000
	AgentTokenWarnAfterDays      = 335
	HookFastPathMs               = 1000
	HookPermissionTimeoutS       = 3600
	HookSessionEndBudgetMs       = 500
	HookPromptMs                 = 8000
	HookComeBackMs               = 6000
	TerminalRestMs               = 5000
	TerminalFlushMs              = 10000
	HookAgainMs                  = 1000
	TerminalWatchMs              = 1000
	ConversationKeepBytes        = 67108864
	ClaudeCodeMinVersion         = "2.1.327"
	AcpProtocolVersion           = 1
	ClaudeAgentAcpVersion        = "0.118.1"
	WorkerRequestBodyMaxBytes    = 100000000
	WorkerCpuMs                  = 60000
	WorkerSubrequests            = 50000
	WorkerConcurrentFetches      = 6
	R2WritesPerKeyPerS           = 1
	R2KeyMaxBytes                = 1024
	DoSqlRowMaxBytes             = 8388608
	WsReceiveMaxBytes            = 33554432
	DoAutoResponseMaxChars       = 2048
	DoTagsPerSocket              = 10
	DoAttachmentMaxBytes         = 16384
	WindowsWebdavFileMaxBytes    = 50000000

	// Added by the contracts review round (DECISIONS.md §11).
	ViewerMaxSessionSubscriptions = 64
	SessionsChangedPageMax        = 200
	MachineSpaceMaxPercent        = 40
	ServerProjectsMaxChars        = 8000
	FlyTokenExpiryHours           = 8760
	MassDeleteWindowMs            = 600000
	MassChangeWindowMs            = 600000
	StorageBudgetBytes            = 9000000000
	BigFilesPercent               = 50
	StorageBudgetOldBytes         = 107374182400
	StorageWarnPercent            = 80
	AppPasswordDailyUploadBytes   = 5368709120
	WebDailyUploadBytes           = 10737418240
	HistoryMaxVersionsPerPath     = 500
	SessionEventsMaxBytes         = 268435456
	DoShards                      = 8
	DoPieceMaxBytes               = 1048576
	DoRoomBytes                   = 3500000000
	DoRoomReserveBytes            = 500000000
	BlobOverheadBytes             = 1100
	R2GbMonthMicrodollars         = 18500
	DoRowsReservePercent          = 10
	DoWaitReservePercent          = 40
	DoNowReservePercent           = 5
	DoDayMarginPercent            = 10
	RestsClockSlackMs             = 3600000
	DoMoveStepMaxBytes            = 16777216
	DoMoveOverlapMs               = 3600000
	DoBucketAnswerMs              = 15000
	DoKeepPercent                 = 50
	DoDropRowsPercent             = 50
	DoDropStepPercent             = 10
	DoMoveListMaxCount            = 1000
	DoLeftoverMaxAgeMs            = 86400000
	DoSessionVersionsMax          = 3
	WebdavDeadPropsSpaceMaxBytes  = 16777216
	LocksPerPrincipalMax          = 500
	WebdavLockInfinityMaxEntries  = 1000
	WebdavLockBlockMaxS           = 900
	ShareMaxFiles                 = 20
	ShareMaxBytes                 = 104857600
	ShareHoldMs                   = 600000
	WebSessionMaxAgeDays          = 30
	StepUpMaxAgeMs                = 300000
	StepUpApproveMaxAgeMs         = 900000
	AdminTokenTtlMs               = 3600000
	WebauthnOpenCeremoniesMax     = 1000
	AuthFailuresWarnPerWindow     = 200
	AwaitingInputMaxS             = 3600
	TurnMaxDurationS              = 14400
	MachineDailyRunMaxS           = 43200
	ApiSpendDailyMaxUsd           = 25

	// Added by a start on another device (DECISIONS.md §104).
	RunAskMs            = 10000
	RunDataFreshMaxMs   = 600000
	RunAnswerMs         = 45000
	RunSendMaxMs        = 60000
	RunFirstLookMs      = 10000
	RunSayMs            = 2000
	RunHeldLookMs       = 5000
	RunsWaitingMax      = 8
	RunWaitMaxMs        = 86400000
	RunSetupWaitMs      = 900000
	RunDataAskMs        = 300000
	RunCommandMaxChars  = 8000
	RunShellEnvMs       = 10000
	RunShellEnvKeepMs   = 3600000
	RunResultsAwakeMs   = 43200000
	FlushPendingMax     = 3
	DataRelayBatchBytes = 8388608
	RunLookMs           = 1000
	RunRetryMaxMs       = 30000
	RunNoWayMs          = 30000
	RunLaunchMs         = 30000
	RunLaunchLeaveMs    = 5000
	RunFollowMs         = 5000
	RunUnknownLookMs    = 600000
	RunResultsSendMs    = 60000
	RunResultsMax       = 8
	RunResultKeyBytes   = 4194304
	RunSmallAskMs       = 2000
	RunApartAskMs       = 86400000
	ToolFileMaxBytes    = 5242880
	ToolFileTries       = 5

	// Added by a start beside an open database (DECISIONS.md §119).
	DatabaseOfCommandHours = 24

	// Added by jobs (DECISIONS.md §48).
	JobMinMs            = 10000
	JobStopGraceMs      = 10000
	MachineJobsStopS    = 15
	JobLastWordsMs      = 1200
	JobSignalWaitMs     = 500
	JobCheckMs          = 2000
	AgentCommandMaxMs   = 7200000
	JobOutputMaxBytes   = 67108864
	JobOutputHeadBytes  = 1048576
	JobRecordMaxBytes   = 1048576
	JobsDiskMaxBytes    = 2147483648
	JobKeepDays         = 7
	JobCleanMs          = 3600000
	JobsRunningMax      = 64
	JobProcessesMax     = 12288 // so many more than the agents' user has when the command starts
	JobMemoryScore      = 500
	JobWorkedMs         = 60000
	JobWorkCpuMs        = 1000
	JobQuietMs          = 600000
	JobMaskMarginBytes  = 16384
	JobMaskMinChars     = 8
	JobToolChars        = 10000
	JobWaitMaxS         = 3600
	JobWaitGatherMs     = 60000
	JobWaitsMax         = 3
	JobProgressMs       = 5000
	JobNoteMax          = 5
	JobNameMaxChars     = 60
	JobResumeMaxPerHour = 3
	JobResumeMaxAgeMs   = 86400000
	JobScanMs           = 1000
	JobsReportMax       = 50
	JobReportMs         = 86400000
	// Added by the jobs of a device (DECISIONS.md §83).
	RunnerCalmMs    = 600000
	RunnerLeaveMs   = 2000
	RunnerAskMs     = 10000
	RunnerToldMs    = 1000
	JobsStopMaxMs   = 28000
	JobReadMaxBytes = 65536
	JobFindMaxChars = 100
	JobEndKeepBytes = 65536
	JobAnswerMs     = 10000
	JobRemoteWaitMs = 20000
	JobFormsMax     = 16
	JobAsksMax      = 8

	// Added by the integration settling round (docs/integration/decisions-router.md).
	CliPollIntervalMs         = 2000
	LocalProviderPollMs       = 1000
	JsonBodyMaxBytes          = 1048576
	SheetInputMaxBytes        = 20971520
	SheetDecompressedMaxBytes = 209715200
	SheetZipEntriesMax        = 10000
	SheetParseTimeoutMs       = 20000
	SheetRowsMax              = 2000
	SheetColumnsMax           = 200
	WebLastLookMaxBytes       = 204800
	WebLastLookMaxAgeMs       = 604800000
	WebLastLookSessionsMax    = 60
	LeaveSendMaxBytes         = 60000
	LeaveWaitMs               = 1000
	WebLastLookWriteAfterMs   = 2000
	WebRecordsWaitMs          = 30000
	WebShellFallbackMs        = 300
	WebSlowAfterMs            = 2000
	WebOfflineAfterMs         = 8000
	WebUndoMs                 = 10000
	WebSentLostAfterMs        = 6000
	WebStartReadFirstMs       = 700
	WebStartReadEveryMs       = 1500
	WebStartReadLongAfter     = 30
	WebStartReadLongMs        = 5000
	WebPhotoMaxEdgePx         = 2576
	WebRequestTimeoutMs       = 15000
	WebTapWaitMinMs           = 500
	WebTapRefusedMax          = 4
	WebTapSmallMaxBytes       = 8000
	WebTapLookPagesMax        = 5
	WebMachineFilesMax        = 5
	WebRefusedShowAfterMs     = 3600000
	WebdavXmlDepthMax         = 64
	WebdavIfConditionsMax     = 64
	ControlBodyMaxBytes       = 16777216
	WrapperBringBackPollMs    = 1000
	WrapperBringBackWaitMs    = 120000
	SetupRouterHealthWaitMs   = 300000
	SetupNewAddressMs         = 15000
	SetupRouterHealthAskMs    = 5000
	SetupHttpAttempts         = 5
	SetupHttpTimeoutMs        = 60000
	SetupArchiveMaxBytes      = 209715200
	SetupFlyAppNameAttempts   = 5
	SetupFlyLoginTimeoutMs    = 600000
	SetupFlyOrgTokenHours     = 24
	SetupOwnMachineOnlineMs   = 120000
	SetupLookMs               = 2000
	SetupLookSessions         = 500
	SetupLookHeadBytes        = 65536
	SetupNamesShown           = 4
	SetupRoomCheckMs          = 300000
	SetupNamesWaitMs          = 1000
	SetupKeepListMax          = 40
	SetupSignOutTimeoutMs     = 10000
	SetupR2PollMs             = 5000
	SetupR2WaitMs             = 1200000
	SetupCodesMax             = 3
	SetupLookAtOnce           = 16
	SetupHelpAfterMs          = 8000
	WranglerVersion           = "4.175.0"
	SetupToolTimeoutMs        = 900000
	SetupLinkHoldMs           = 300
	SetupHelloWaitMs          = 20000
	SetupWorkersAtOnce        = 8
	SetupUploadAttempts       = 2
	SetupNpmThreads           = 16
	SetupUploadMs             = 300000
	SetupProgramStopMs        = 2000
	SetupSameSignalMs         = 500
	SetupUserManagerMs        = 5000
	SetupWindowsAskMs         = 10000
	SetupProgramsEndMs        = 15000
	SetupLinkOpenerMs         = 3000
	SetupInotifyWatches       = 524288

	// Added by explicit modes and folder trust (DECISIONS.md §37, D-343, D-344), and PromptSetupWaitMs by removed
	// permissions (§91, D-908).
	SetModeWaitMs       = 30000
	AgentFollowUpMs     = 5000
	PromptSetupWaitMs   = 5000
	TrustItemsMax       = 256
	TrustNameMaxChars   = 64
	TrustNamesShown     = 2
	TrustFileMaxBytes   = 1048576
	TrustReadMaxBytes   = 268435456
	TrustTreeMaxEntries = 100000
	TrustGrantItemsMax  = 4096
	TrustListMaxPercent = 1

	// Added by npm tools on a laptop (DECISIONS.md §86, D-872).
	NpmMinReleaseAgeDays = 1
	NpmInstallTimeoutMs  = 300000
	NpmKillGraceMs       = 2000

	// Added by the agent's own sign-in on a machine (DECISIONS.md §39, D-355, D-357).
	AgentLoginWaitMs         = 900000
	AgentLoginWarnBeforeDays = 10
	AgentAuthCheckIntervalMs = 3600000
	AgentAuthCheckTimeoutMs  = 60000

	// Added by adding a server (DECISIONS.md §63).
	EnrollmentCodesOpenMax = 5
	EnrollAskIntervalMs    = 3000
	AddQuietMs             = 1800000
	MachinesMax            = 16
	AddListedMs            = 604800000
	AgreementWordsMax      = 40
	ServerDiskMinMb        = 8192
	ServerDiskLowMb        = 15360
	ServerMemoryLowMb      = 3072
	ServerCheckTimeoutS    = 10
	ServerClockOffMaxS     = 300
	ServerTextMaxChars     = 160
	DockerStartWaitS       = 60
	DockerAgainS           = 2
	AptWaitS               = 900
	AptAgainS              = 5
	ServerJoinWaitS        = 30
	InstallFollowS         = 1
	InstallLockTries       = 10
	SudoAgainS             = 60
	AddConnectTimeoutMs    = 15000
	AddReconnectMax        = 3
	AddShareIdleMs         = 600000
	AddLookTimeoutMs       = 90000
	AddLookAgainMs         = 5000
	AddReplyMaxBytes       = 65536
	AddLineMaxChars        = 1024
	AddErrorsMaxBytes      = 4096
	AddSignInSeenMs        = 20000
	AddGpuWaitMs           = 900000
	AddCallEndMs           = 2000

	// Added by joining a computer (DECISIONS.md §72).
	JoinDoorTtlMs       = 600000
	JoinDoorMaxTries    = 5
	JoinRequestTtlMs    = 600000
	JoinRequestsOpenMax = 3
	JoinNumberDigits    = 3
	JoinNumbersMax      = 3
	JoinPollMs          = 2000
	JoinDiskFreePercent = 15

	// Added by signed commands, changes and lists of machines (DECISIONS.md §127).
	TrustListMaxBytes   = 262144
	TrustNumberDigits   = 6
	TrustClockSlackMs   = 300000
	OrderValidMs        = 300000
	YesPageTtlMs        = 600000
	HereWaitsMax        = 20
	ReviewLinesMax      = 60
	ReviewLineMaxChars  = 200
	ReviewAroundLines   = 2
	YesPasswordMinChars = 8
	YesArgonPasses      = 3
	YesArgonMemoryKib   = 65536
	YesArgonLanes       = 4
	BringBackLookMs     = 2000
	// Of the list's keeping (trust.md §10, §11).
	TrustRetriesMax     = 3
	TrustAnswerMaxBytes = 1048576
	TrustAskAgainMs     = 3600000
	// Of joining and leaving (trust.md §15 to §18).
	RemovePullMaxMs = 30000
	// Of signed changes (state.md §18).
	StampClockMaxMs = 7258118400000
	StampPlaces     = 64
	SignAgainWaitMs = 600000
	StateCompareMax = 5000
	ChangeNotesMax  = 10000

	// Added by notifications (DECISIONS.md §40).
	NotifyDelayMs          = 6000
	NotifyTouchedMs        = 120000
	NotifyLongReplyMs      = 300000
	NotifySleepAfterMs     = 60000
	ViewerScreenIntervalMs = 30000
	OwnerCheckIntervalMs   = 15000
	PushTtlS               = 86400
	PushTokenTtlS          = 43200
	PushTokenRenewBeforeS  = 3600
	PushTimeoutMs          = 10000
	PushSendsPerRun        = 40
	PushPadBytes           = 1024
	PushNameMaxChars       = 40
	PushAddressesMax       = 20
	PushAddressIdleDays    = 90
	PushSeenIntervalMs     = 86400000
	PushEndpointMaxChars   = 2048

	// Added by the permission modes (DECISIONS.md §41): the web app's mode picker (D-143, D-375), the owner's yes (D-373).
	ModeChangeWaitMs   = 15000
	ModeKeptWaitMs     = 3000
	OwnerYesAheadMaxMs = 86400000

	// Added by agent profiles (DECISIONS.md §50, D-467, D-472, D-476).
	AgentScanMs             = 60000
	OwnAgentsMax            = 16
	OwnAgentFileMaxBytes    = 16384
	AgentProbeTimeoutMs     = 30000
	AgentHelloTimeoutMs     = 60000
	AgentHelloNoiseMaxBytes = 65536
	AgentHelloMaxBytes      = 16777216
	AgentFamilyLookMs       = 500
	AgentPackageMinAgeMs    = 604800000
	AgentSignInTimeoutMs    = 900000
	AgentSignInOpenWaitMs   = 2000
	AgentSignInLineMaxBytes = 65536
	AddedAgentsMax          = 10
	DeviceAgentModesMax     = 16
	AgentStartTimeoutMs     = 60000
	AgentSetUpWaitMs        = 300000
	AgentChangeTimeoutMs    = 300000
	AgentSlowMs             = 10000
	AgentLineMaxBytes       = 33554432
	AgentErrorMaxChars      = 300
	HandoverEarlierMax      = 16
	HandoverReadMaxMs       = 120000
	HandoverSweepMs         = 86400000
	AgentDownloadMaxBytes   = 1073741824
	AgentUnpackedMaxBytes   = 3221225472
	AgentFilesMax           = 100000
	HandoverWholeMaxBytes   = 131072
	HandoverRecentMaxBytes  = 49152
	HandoverPromptsMaxBytes = 16384
	HandoverRecentTurns     = 3
	HandoverResultMaxBytes  = 2000
	HandoverLineMaxBytes    = 300

	// Added by stopping and starting an own machine (power.md; DECISIONS.md §53, D-513, D-515 to D-519).
	HostFactsTimeoutMs     = 2000
	PowerCommandTimeoutMs  = 180000
	PowerReadTimeoutMs     = 30000
	PowerKillGraceMs       = 2000
	PowerOutputMaxBytes    = 1048576
	PowerMessageMaxChars   = 300
	PowerSignInsMax        = 10
	HostAnswerMs           = 10000
	HostBusyLoadHundredths = 50
	HostBusyGpuPercent     = 5
	WakePackets            = 3
	WakePacketGapMs        = 1000
	StartKeyCallTimeoutMs  = 20000
	StartKeyCheckMs        = 86400000
	StartKeyRetryMs        = 15000
	StartKeySettleMs       = 900000
	StartKeyAzureYears     = 1
	// Added by the order of a stop and a start (power.md §10 to §14; DECISIONS.md §76).
	PowerOrderTtlMs         = 60000
	PowerOrderKeptMs        = 86400000
	PowerSaveStallMs        = 60000
	PowerOffWaitMs          = 300000
	PowerStartMaxMs         = 900000
	PowerReadEveryMs        = 15000
	PowerProgressMinMs      = 2000
	PowerLockRetryMs        = 5000
	PowerLeftNamesMax       = 20
	PowerProgramsMax        = 20
	PowerProgramsEveryMs    = 60000
	PowerPlansMax           = 100
	PowerTellMs             = 2000
	PowerAdoptRetryMs       = 3600000
	StartKeyTapMs           = 600000
	StartKeyRenewMs         = 2592000000
	HostPieceTimeoutS       = 900
	HostPieceOutputMaxBytes = 65536
	HostPieceDockerTimeoutS = 120
	HostPiecesMax           = 100
	// Added by big files (DECISIONS.md §51).
	DataMinBytes        = 67108864
	DataPackMinFiles    = 20
	DataSettleMs        = 120000
	DataBatchBytes      = 67108864
	DataBatchPieces     = 4096
	DataShortLivedMs    = 86400000
	DiskReservePercent  = 15
	DiskReserveMaxBytes = 10737418240
	DataPipeOpenMs      = 15000
	DataPipeIdleMs      = 60000
	// A Mac starts a program in the background state within this, or it has too much to do for it.
	DataBackgroundStartMs = 1000
	// Until the other side of a data pipe has proven itself.
	DataPipeFirstFrameMaxBytes = 1024
	DataPipeUnprovenMax        = 4
	// Added by big files between devices (DECISIONS.md §78).
	DataSayMax                   = 100
	DataAnswerMs                 = 10000
	DataProgressMs               = 30000
	DataPlanEveryMs              = 1000
	DataStandstillMs             = 600000
	DataLookAfterEventMs         = 120000
	DataLookEveryMs              = 3600000
	DataRetryMs                  = 60000
	DataRetryMaxMs               = 3600000
	DataResendMinMs              = 86400000
	DataRefusedKeyMs             = 86400000
	DataResultsDayBytes          = 1073741824
	DataAutoOutboundMonthlyBytes = 107374182400
	DataOutboundKeptPercent      = 20
	DataSpeedWindowMs            = 300000
	DataViewMax                  = 1000
	DataVersionMax               = 1000000000
	DataPageMaxChars             = 600000
	DataLogMaxRows               = 100
	DataDeletedMax               = 10000
	DataMovedToMax               = 10
	DataLeftMax                  = 20
	DataUseMaxMs                 = 10000
	DataSaveAfterMs              = 5000
	DataOutSaveBytes             = 4294967296
	DataEndedMax                 = 200

	// Added by projects (DECISIONS.md §42).
	MovedLooksMax         = 5
	ProjectsPerSpaceMax   = 1000
	ProjectListMaxBytes   = 1048576
	ProjectFormerRootsMax = 5
	KeepHereFoldersMax    = 200
	KeepHereWaitMs        = 10000
	KeepHereAskMs         = 15000
	KeepHereAgainMs       = 60000
	KeepHereLookMs        = 1000
	TrayProjectsMax       = 15
	TrayProjectsLookMs    = 5000
	TrayProjectsOrderMs   = 600000
	ProjectActiveDays     = 30
	GitFileMaxBytes       = 4096
	// Added by the setup of a server's GPU (DECISIONS.md §55).
	GpuPciIdMin       = 7680
	GpuFabricMinCount = 8
	GpuToolkitVersion = "1.20.3-1"
	GpuDiskMinMb      = 2048
	GpuBootDiskMinMb  = 300
	GpuAptLockWaitS   = 1800
	GpuQueryTimeoutS  = 60
	GpuDockerWaitS    = 60
	GpuCheckTimeoutS  = 120
	GpuCheckBytes     = 16777216
	GpuNewServerMaxS  = 3600
	GpuTextMaxChars   = 160
	// Added by a card that a session uses (DECISIONS.md §77).
	GpuLineMaxChars        = 700
	GpuUnitMinGapMs        = 3600000
	GpuQuietEveryS         = 10
	GpuLookAgainTimeoutS   = 5
	GpuLateMaxS            = 600
	GpuTriesMax            = 2
	GpuSharedMemoryPercent = 50
	GpuStatusIntervalMs    = 300000
	GpuStateMaxBytes       = 4096
	// Added by environment values (DECISIONS.md §56, D-549).
	SealPadBytes             = 256
	ValueFileMaxBytes        = 65536
	ValueNamesMax            = 500
	ValueNameMaxChars        = 64
	ValueFilesPerProjectMax  = 50
	ValueScanEntriesMax      = 50000
	ValueFilesMax            = 2000
	ValueCopiesPerRequestMax = 8
	ValuesPassIntervalMs     = 30000
	ValuesReadyWaitMs        = 10000    // D-784
	ValuesLookIntervalMs     = 15000    // D-785
	ValuesSearchIntervalMs   = 1800000  // D-1767
	ValuesForgetAfterMs      = 86400000 // D-787
	ValuesLockPollMs         = 50
	ValueSecretMinBytes      = 8 // D-786
	ValueSecretPlainMinBytes = 16
	ValueSecretLineMinBytes  = 24
	// Added by values on the owner's computers (DECISIONS.md §89).
	ValueHaveFilesMax    = 500
	ValuesNewPlaceWaitMs = 3600000
	OwnerPlacesDays      = 90
	OwnerPlacesMax       = 32
	OwnerPlaceNoteMs     = 86400000
	OwnerKeysMax         = 0
	OwnerKeyAfterMs      = 10000

	// Added by a project's environment (DECISIONS.md §80, D-788 to D-801; environment.md).
	ProjectReadyWaitMs          = 300000
	ProjectReadyShowMs          = 1000
	ProjectReadyPollMs          = 200
	ProjectLooksMax             = 3
	ProjectRetryMaxMs           = 86400000
	ProjectJobsMax              = 2
	ProjectJobMemoryBytes       = 2147483648
	ProjectOomScoreAdj          = 500
	ProjectUnitsMax             = 8
	ProjectServicesMax          = 8
	ProjectFolderDepth          = 2
	ProjectFolderEntriesMax     = 10000
	ProjectFileReadMaxBytes     = 2097152
	ProjectLockReadMaxBytes     = 67108864
	ProjectYamlLineMaxBytes     = 16384
	ProjectAskedMaxBytes        = 256
	ProjectNamesMax             = 100
	ProjectNamesShownMax        = 10
	ProjectNameLookupsMax       = 2000
	ProjectComposeServicesMax   = 500
	ProjectRequirementsMax      = 32
	ProjectToolLimitMs          = 600000
	ProjectPackagesLimitMs      = 1800000
	ProjectSetupLimitMs         = 1800000
	ProjectSetupTriesMax        = 3
	ProjectAskLimitMs           = 60000
	ProjectAnswerMaxBytes       = 16777216
	ProjectCleanLimitMs         = 600000
	ProjectKillGraceMs          = 2000
	ProjectWordsMax             = 300
	ProjectTailBytes            = 65536
	ProjectIdleMs               = 180000
	ProjectIdleCPUMs            = 50
	ProjectRoomCheckMs          = 1000
	ProjectToolRoomBytes        = 1073741824
	ProjectPackagesRoomBytes    = 1073741824
	ProjectServiceRoomBytes     = 268435456
	ProjectArchiveMaxBytes      = 536870912
	ProjectArchiveUnpackedBytes = 2147483648
	ProjectVersionsMaxBytes     = 33554432
	ProjectFetchIdleMs          = 30000
	ProjectFetchTries           = 4
	ProjectServiceStartMs       = 60000
	ProjectServiceAskMs         = 5000
	ProjectServicesStopMs       = 5000
	PostgresSharedBuffers       = "32MB"
	RedisDatabaseMax            = 9999
	ProjectPython               = "3.13"
	ProjectPythonOldest         = "3.10"
	ProjectPnpm                 = "10.34.10"
	ProjectPnpmLock6            = "8.15.9"
	ProjectPnpmLock5            = "7.33.5"
	ProjectYarnClassic          = "1.22.22"
	ProjectYarn                 = "4.19.0"
	ProjectYarnLock4            = "3.0.2"
	ProjectYarnLock5            = "3.1.1"
	ProjectYarnLock6            = "3.8.7"
	ProjectYarnLock8            = "4.13.0"
	ProjectYarnLock9            = "4.14.1"
	ProjectBun                  = "1.5.0"
	ProjectPoetry               = "2.5.3"
	ProjectPoetryLock1          = "1.8.5"
	ProjectPackaging            = "26.3"
	ProjectSetuptools           = "82.0.0"
	ProjectPipenv               = "2024.4.1"
	GitAuthorMaxBytes           = 256

	// Added by projects that a new computer gets ready (DECISIONS.md §90, D-898 to D-905; environment.md §11).
	ProjectUv                  = "0.14.0"
	ComputerProjectDays        = 14
	ComputerListMs             = 300000
	ComputerLookMs             = 10000
	ComputerInstallQuietMs     = 60000
	ComputerListNamesMax       = 500
	ComputerRecordsMax         = 200
	ComputerInstallRoomPercent = 150
	ComputerInstallsMax        = 2
	ComputerInstallsCpus       = 8
	ComputerInstallsMemory     = 16000000000
	ComputerCopyFileMaxBytes   = 52428800
	HomebrewInstallTimeoutMs   = 1800000
	HomebrewIdleMs             = 600000

	// Added by the databases of a project on a new computer (DECISIONS.md §117, D-1150 to D-1159; environment.md §11.7).
	DatabaseFilesMax  = 4
	DatabaseReadMs    = 5000
	DatabaseReadTries = 3
	DatabaseRoomBytes = 2500000000

	// Added by what a machine says about itself (DECISIONS.md §62, D-610 to D-612).
	DeviceStatusIdleIntervalMs     = 300000
	DeviceCountsIntervalMs         = 15000
	DeviceReportStaleMs            = 90000
	DeviceReportSaveIntervalMs     = 60000
	DeviceSeenSaveIntervalMs       = 3600000
	DeviceAgentsMax                = 16
	DeviceWarningsMaxBytes         = 32768
	MachineSpaceIdlePullIntervalMs = 60000
	MachineIdlePullIntervalMs      = 300000
	HardwareTextMaxChars           = 64
	HardwareGpusMax                = 16
	HardwareCardMinBytes           = 3221225472
	HardwareCpusMax                = 8192
	HardwareBytesMax               = 1125899906842624
	HardwareReadTimeoutMs          = 60000
	DiskReadTimeoutMs              = 5000
	DiskFreeChangeBytes            = 1073741824
	DiskFreeChangePercent          = 2
	// Added by Codex (DECISIONS.md §59, D-570 to D-589).
	CutTextMaxBytes       = 32768
	LiveOutputMaxBytes    = 8192
	CodexMinVersion       = "0.171.0"
	CodexOldQuietMs       = 3600000
	CodexAcpVersion       = "2.16.1"
	CodexInstallTimeoutMs = 1200000
	AgentLockWaitMs       = 5000
	AgentSandboxCheckMs   = 30000
	AgentNamesMaxBytes    = 4194304
	CodexTrustMaxBytes    = 16777216
	TrustParseMaxBytes    = 134217728

	// Added by Windows computers (DECISIONS.md §46).
	WindowsSuspendNoticeMs  = 2000
	WindowsStandbyNoticeMs  = 3500
	WindowsLidSuspendWaitMs = 10000
	WindowsShutdownBudgetMs = 5000
	WindowsWatchBufferBytes = 65536
	WindowsPathWarnChars    = 260
	WindowsReplaceRetryMs   = 10
	WindowsReplaceWaitMs    = 2000
	WindowsSettingNoticeMs  = 1000
	WindowsTaskWaitMs       = 5000
	WindowsTaskbarWaitMs    = 10000
	WrapperResizePollMs     = 250
	DaemonLockRetryMs       = 2000
	SupervisorRestartMinMs  = 1000
	SupervisorRestartMaxMs  = 60000

	// Added by the tools for own copies (DECISIONS.md §82, D-826 to D-829).
	CopyChangesMaxBytes      = 1048576
	CopyChangesFileMaxBytes  = 131072
	CopyChangesFilesMax      = 500
	CopyChangesNamesMaxBytes = 16384
	CopyCloneMaxMs           = 60000
	// Added by forwarded ports (DECISIONS.md §54).
	PortScanIntervalMs         = 3000
	PortGoneAfterMs            = 10000
	PortsListMax               = 64
	PortReportsMax             = 6
	PortReportWindowMs         = 300000
	PortSystemFirst            = 32768
	PortLabelTimeoutMs         = 5000
	PortLabelTries             = 3
	PortLabelAnswerMaxBytes    = 1048576
	ForwardsMax                = 32
	ForwardIdleCloseHours      = 24
	ForwardFirstBytesWaitMs    = 50
	ForwardRequestHeadMaxBytes = 65536
	ForwardAnswerLingerMs      = 1000
	ForwardAcceptRetryMs       = 100
	ForwardPortCheckMs         = 2000
	PortProcessStopMs          = 2000
	ForwardDaySharePercent     = 60
	DayCountSaveMs             = 300000
	TunnelStreamsMax           = 256
	TunnelStreamBufferBytes    = 524288
	TunnelBufferBytes          = 33554432
	TunnelPieceBytes           = 65536
	TunnelGoneCheckMs          = 15000
	TunnelMessageMaxBytes      = 262144
	TunnelGatherMs             = 1
	TunnelMessageGapMs         = 10
	TunnelMessagesPerSecondMax = 400
	TunnelPingIntervalMs       = 20000
	TunnelDialTimeoutMs        = 5000
	// Added by own copies (copies.md, DECISIONS.md §57).
	CopyGitMinVersion       = "2.38.0"
	CopyNameMaxChars        = 40
	CopyIncludeFileMaxBytes = 1048576
	CopyCommitFileMaxBytes  = 104857600
	CopyPortBase            = 20000
	CopyPortBlockSize       = 10
	CopyScriptTimeoutMs     = 3600000
	CopyMergeRoundsMax      = 3
	CopySavedDays           = 30
	CopyLogLinesShown       = 40
)

// MachineStartRetryDelaysMs are the delays between machine start retries (config.md §9).
var MachineStartRetryDelaysMs = []int64{5000, 15000, 45000}

// RunnerRestartDelaysMs are the waits before the outer process of a server's runner starts the inner one again while a job
// runs; the last one repeats (config.md §9).
var RunnerRestartDelaysMs = []int64{1000, 5000, 15000, 60000}

// GiveBackDelaysMs are the waits before a device that gave a session back without any session.state gets it
// again, by how often it did; the last one repeats (config.md §9).
var GiveBackDelaysMs = []int64{0, 0, 5000, 15000, 60000}

// AgentInstallDelaysMs are the waits before a device tries a failed install of an agent again; the last one repeats
// (config.md §9).
var AgentInstallDelaysMs = []int64{60000, 300000, 1800000, 7200000}

// PushRetryDelaysMs are the delays before the router sends a push again (config.md §9).
var PushRetryDelaysMs = []int64{10000, 60000, 300000}

// GpuDriverBranches are the NVIDIA driver branches deploy/gpu.sh installs, in the order it tries them (config.md §9).
var GpuDriverBranches = []int64{580, 620}

// NpmRetryHours are the hours until an npm tool is tried again on a laptop: after the first failure, and after each later one.
var NpmRetryHours = []int64{1, 24}

// Free-plan values (config.md §9 "Free" column). DoRowsWrittenPerDay and DoRequestsPerDay have no
// Paid daily quota.
const (
	FreeBlobMissingQueryMax   = 900
	FreeDownloadMaxChunkReads = 900
	FreeZipMaxChunkReads      = 900
	FreeWebdavPutMaxBytes     = 8388608
	FreeWorkerCpuMs           = 10
	FreeWorkerSubrequests     = 1000
	FreeDoRowsWrittenPerDay   = 100000
	FreeDoRequestsPerDay      = 100000
)

// Defaults maps every config.md §9 name to its Paid-plan value: int64, string, []int64, or nil
// (no Paid value).
var Defaults = map[string]any{
	"deviceHeartbeatIntervalMs":    int64(DeviceHeartbeatIntervalMs),
	"viewerHeartbeatIntervalMs":    int64(ViewerHeartbeatIntervalMs),
	"offlineAfterMs":               int64(OfflineAfterMs),
	"duplicateCheckMs":             int64(DuplicateCheckMs),
	"newcomersMax":                 int64(NewcomersMax),
	"wsCloseGraceMs":               int64(WsCloseGraceMs),
	"presenceCheckIntervalMs":      int64(PresenceCheckIntervalMs),
	"deviceStatusMinIntervalMs":    int64(DeviceStatusMinIntervalMs),
	"wsMessageMaxBytes":            int64(WsMessageMaxBytes),
	"wsMaxInFlight":                int64(WsMaxInFlight),
	"ackTimeoutMs":                 int64(AckTimeoutMs),
	"reconnectBaseMs":              int64(ReconnectBaseMs),
	"hubGoneAfterMs":               int64(HubGoneAfterMs),
	"reconnectFactor":              int64(ReconnectFactor),
	"reconnectMaxMs":               int64(ReconnectMaxMs),
	"reconnectResetAfterMs":        int64(ReconnectResetAfterMs),
	"viewerSocketsMax":             int64(ViewerSocketsMax),
	"closeReasonMaxBytes":          int64(CloseReasonMaxBytes),
	"leaseTtlMs":                   int64(LeaseTtlMs),
	"leaseRenewIntervalMs":         int64(LeaseRenewIntervalMs),
	"selfFenceMarginMs":            int64(SelfFenceMarginMs),
	"leaseGrantAckTimeoutMs":       int64(LeaseGrantAckTimeoutMs),
	"leaseIdleReleaseMs":           int64(LeaseIdleReleaseMs),
	"giveBackDelaysMs":             GiveBackDelaysMs,
	"revokeDeadlineMs":             int64(RevokeDeadlineMs),
	"sleepFlushBudgetMs":           int64(SleepFlushBudgetMs),
	"sleepBudgetMarginMs":          int64(SleepBudgetMarginMs),
	"sleepReleaseGraceMs":          int64(SleepReleaseGraceMs),
	"freezeDetectMs":               int64(FreezeDetectMs),
	"acpCancelWaitMs":              int64(AcpCancelWaitMs),
	"agentExitWaitMs":              int64(AgentExitWaitMs),
	"continuationDetectMs":         int64(ContinuationDetectMs),
	"resumeRetryCount":             int64(ResumeRetryCount),
	"resumeRetryDelayMs":           int64(ResumeRetryDelayMs),
	"pendingPathsMax":              int64(PendingPathsMax),
	"handoffSyncStallMs":           int64(HandoffSyncStallMs),
	"machineStartTimeoutMs":        int64(MachineStartTimeoutMs),
	"machineStartRetryDelaysMs":    MachineStartRetryDelaysMs,
	"machineSetupTimeoutMs":        int64(MachineSetupTimeoutMs),
	"idleExitS":                    int64(IdleExitS),
	"machineStopTimeoutS":          int64(MachineStopTimeoutS),
	"flyRestartMaxRetries":         int64(FlyRestartMaxRetries),
	"flyWaitTimeoutS":              int64(FlyWaitTimeoutS),
	"flyActionRateLimitPerS":       int64(FlyActionRateLimitPerS),
	"flyVolumeSizeGb":              int64(FlyVolumeSizeGb),
	"flyFreeVolumeMaxGb":           int64(FlyFreeVolumeMaxGb),
	"runnerHealthIntervalMs":       int64(RunnerHealthIntervalMs),
	"claudeInstallTimeoutMs":       int64(ClaudeInstallTimeoutMs),
	"claudeVersionsKept":           int64(ClaudeVersionsKept),
	"logMaxBytes":                  int64(LogMaxBytes),
	"logFilesKept":                 int64(LogFilesKept),
	"fileSyncDebounceMs":           int64(FileSyncDebounceMs),
	"transcriptSyncDebounceMs":     int64(TranscriptSyncDebounceMs),
	"fullRescanIntervalS":          int64(FullRescanIntervalS),
	"hubBackAgainMax":              int64(HubBackAgainMax),
	"watchLimitedRescanS":          int64(WatchLimitedRescanS),
	"swapLookMs":                   int64(SwapLookMs),
	"arrivalOrderMaxS":             int64(ArrivalOrderMaxS),
	"massDeleteMinFiles":           int64(MassDeleteMinFiles),
	"massDeletePercent":            int64(MassDeletePercent),
	"guardConfirmationTtlDays":     int64(GuardConfirmationTtlDays),
	"uploadConcurrency":            int64(UploadConcurrency),
	"busyFileSyncMs":               int64(BusyFileSyncMs),
	"goneLookMs":                   int64(GoneLookMs),
	"syncCallGiveUpMs":             int64(SyncCallGiveUpMs),
	"toolListTimeoutMs":            int64(ToolListTimeoutMs),
	"blobSendTries":                int64(BlobSendTries),
	"watcherCatchUpMs":             int64(WatcherCatchUpMs),
	"unsentNamesWaitMs":            int64(UnsentNamesWaitMs),
	"gitLockRetryMs":               int64(GitLockRetryMs),
	"gitLockStartSlackMs":          int64(GitLockStartSlackMs),
	"gitLockMaxWaitMs":             int64(GitLockMaxWaitMs),
	"sessionRecentDays":            int64(SessionRecentDays),
	"keepSessionsDays":             int64(KeepSessionsDays),
	"sessionLazyWarnBytes":         int64(SessionLazyWarnBytes),
	"sessionBackfillDayBytes":      int64(SessionBackfillDayBytes),
	"sessionBackfillIdleMs":        int64(SessionBackfillIdleMs),
	"sessionStepBytes":             int64(SessionStepBytes),
	"sessionStepRetryMaxMs":        int64(SessionStepRetryMaxMs),
	"sessionStepSkipMs":            int64(SessionStepSkipMs),
	"configFileMaxBytes":           int64(ConfigFileMaxBytes),
	"uploadHoldRetryMs":            int64(UploadHoldRetryMs),
	"uploadRefusedRetryMs":         int64(UploadRefusedRetryMs),
	"syncProblemsMax":              int64(SyncProblemsMax),
	"syncTellIntervalMs":           int64(SyncTellIntervalMs),
	"rootLookIntervalMs":           int64(RootLookIntervalMs),
	"trayLookIntervalMs":           int64(TrayLookIntervalMs),
	"syncPauseMs":                  int64(SyncPauseMs),
	"syncPauseMaxMs":               int64(SyncPauseMaxMs),
	"historyListRows":              int64(HistoryListRows),
	"restoreGapMs":                 int64(RestoreGapMs),
	"uploadHoldSpreadMs":           int64(UploadHoldSpreadMs),
	"configDeleteWaitMs":           int64(ConfigDeleteWaitMs),
	"configLostResendHours":        int64(ConfigLostResendHours),
	"configCommitsPerHourMax":      int64(ConfigCommitsPerHourMax),
	"setupKeptDays":                int64(SetupKeptDays),
	"setupTextMergeMaxBytes":       int64(SetupTextMergeMaxBytes),
	"setupTextMergeMaxLines":       int64(SetupTextMergeMaxLines),
	"setupLastValuesMax":           int64(SetupLastValuesMax),
	"setupHeldMs":                  int64(SetupHeldMs),
	"setupDevicesMs":               int64(SetupDevicesMs),
	"setupAskAgainMs":              int64(SetupAskAgainMs),
	"setupMergeRetriesMax":         int64(SetupMergeRetriesMax),
	"setupOldCopyMs":               int64(SetupOldCopyMs),
	"setupConflictShownMs":         int64(SetupConflictShownMs),
	"setupWritesTogether":          int64(SetupWritesTogether),
	"restoreAskMs":                 int64(RestoreAskMs),
	"restoreAskWaitMs":             int64(RestoreAskWaitMs),
	"restoreSpeedMs":               int64(RestoreSpeedMs),
	"restoreScreenMs":              int64(RestoreScreenMs),
	"daemonStartingMs":             int64(DaemonStartingMs),
	"daemonGoneMs":                 int64(DaemonGoneMs),
	"restoredShownMs":              int64(RestoredShownMs),
	"maxFileBytes":                 int64(MaxFileBytes),
	"chunkMaxBytes":                int64(ChunkMaxBytes),
	"singleChunkMaxBytes":          int64(SingleChunkMaxBytes),
	"workerChunkBytes":             int64(WorkerChunkBytes),
	"commitMaxChanges":             int64(CommitMaxChanges),
	"commitMaxAffectedEntries":     int64(CommitMaxAffectedEntries),
	"commitBodyMaxBytes":           int64(CommitBodyMaxBytes),
	"commitContentMaxBytes":        int64(CommitContentMaxBytes),
	"idempotencyTtlMs":             int64(IdempotencyTtlMs),
	"blobMissingQueryMax":          int64(BlobMissingQueryMax),
	"blobBatchMaxBytes":            int64(BlobBatchMaxBytes),
	"blobBatchMaxCount":            int64(BlobBatchMaxCount),
	"blobBatchItemMaxBytes":        int64(BlobBatchItemMaxBytes),
	"blobRecheckAfterMs":           int64(BlobRecheckAfterMs),
	"downloadRequestMaxS":          int64(DownloadRequestMaxS),
	"downloadPartKeepS":            int64(DownloadPartKeepS),
	"uploadAnswerExtraMaxMs":       int64(UploadAnswerExtraMaxMs),
	"pageMax":                      int64(PageMax),
	"historyPageMax":               int64(HistoryPageMax),
	"historyRetentionDays":         int64(HistoryRetentionDays),
	"gcGraceDays":                  int64(GcGraceDays),
	"historyGivePercent":           int64(HistoryGivePercent),
	"historyGiveUntilPercent":      int64(HistoryGiveUntilPercent),
	"historyGiveMinDays":           int64(HistoryGiveMinDays),
	"blobTouchAfterDays":           int64(BlobTouchAfterDays),
	"gcIntervalHours":              int64(GcIntervalHours),
	"gcEarlyPercent":               int64(GcEarlyPercent),
	"gcEarlyIntervalHours":         int64(GcEarlyIntervalHours),
	"gcEarlyStepPercent":           int64(GcEarlyStepPercent),
	"gcStepBlobs":                  int64(GcStepBlobs),
	"indexCheckpointIntervalHours": int64(IndexCheckpointIntervalHours),
	"maintenanceLookIntervalMs":    int64(MaintenanceLookIntervalMs),
	"s3TimeoutMs":                  int64(S3TimeoutMs),
	"pathMaxBytes":                 int64(PathMaxBytes),
	"segmentMaxBytes":              int64(SegmentMaxBytes),
	"deviceNameMaxChars":           int64(DeviceNameMaxChars),
	"deviceCapabilitiesMax":        int64(DeviceCapabilitiesMax),
	"displayNameMaxChars":          int64(DisplayNameMaxChars),
	"fileLockDefaultTtlS":          int64(FileLockDefaultTtlS),
	"fileLockMaxTtlS":              int64(FileLockMaxTtlS),
	"editingLockTtlS":              int64(EditingLockTtlS),
	"editingLockRefreshS":          int64(EditingLockRefreshS),
	"webdavLockTimeoutDefaultS":    int64(WebdavLockTimeoutDefaultS),
	"webdavLockTimeoutMaxS":        int64(WebdavLockTimeoutMaxS),
	"editorMaxBytes":               int64(EditorMaxBytes),
	"downloadPrefetchChunks":       int64(DownloadPrefetchChunks),
	"downloadMaxChunkReads":        int64(DownloadMaxChunkReads),
	"zipMaxChunkReads":             int64(ZipMaxChunkReads),
	"zipMaxEntries":                int64(ZipMaxEntries),
	"webdavPutMaxBytes":            int64(WebdavPutMaxBytes),
	"webdavXmlBodyMaxBytes":        int64(WebdavXmlBodyMaxBytes),
	"webdavDeadPropsMax":           int64(WebdavDeadPropsMax),
	"webdavDeadPropValueMaxBytes":  int64(WebdavDeadPropValueMaxBytes),
	"webdavDeadPropsTotalMaxBytes": int64(WebdavDeadPropsTotalMaxBytes),
	"webdavSeenTtlMs":              int64(WebdavSeenTtlMs),
	"webdavPropfindMaxEntries":     int64(WebdavPropfindMaxEntries),
	"webdavQuotaAvailableBytes":    int64(WebdavQuotaAvailableBytes),
	"eventPayloadMaxBytes":         int64(EventPayloadMaxBytes),
	"eventTextPreviewBytes":        int64(EventTextPreviewBytes),
	"titleSecretMinBytes":          int64(TitleSecretMinBytes),
	"ephemeralEventTtlMs":          int64(EphemeralEventTtlMs),
	"ephemeralFlushIntervalMs":     int64(EphemeralFlushIntervalMs),
	"ephemeralBufferMaxEvents":     int64(EphemeralBufferMaxEvents),
	"eventsPageMax":                int64(EventsPageMax),
	"replayPageMaxBytes":           int64(ReplayPageMaxBytes),
	"replayMaxEvents":              int64(ReplayMaxEvents),
	"sessionEventRetentionDays":    int64(SessionEventRetentionDays),
	"promptQueueMax":               int64(PromptQueueMax),
	"promptMaxBytes":               int64(PromptMaxBytes),
	"promptDeliveryAckTimeoutMs":   int64(PromptDeliveryAckTimeoutMs),
	"setupCodeTtlMs":               int64(SetupCodeTtlMs),
	"enrollmentCodeTtlMs":          int64(EnrollmentCodeTtlMs),
	"webauthnChallengeTtlMs":       int64(WebauthnChallengeTtlMs),
	"webauthnTimeoutMs":            int64(WebauthnTimeoutMs),
	"webSessionTtlDays":            int64(WebSessionTtlDays),
	"webSessionTouchIntervalMs":    int64(WebSessionTouchIntervalMs),
	"tokenRotationOverlapMs":       int64(TokenRotationOverlapMs),
	"appPasswordFailuresMax":       int64(AppPasswordFailuresMax),
	"loginFailuresMax":             int64(LoginFailuresMax),
	"codeFailuresMax":              int64(CodeFailuresMax),
	"rateWindowMs":                 int64(RateWindowMs),
	"appPasswordTouchIntervalMs":   int64(AppPasswordTouchIntervalMs),
	"agentTokenWarnAfterDays":      int64(AgentTokenWarnAfterDays),
	"hookFastPathMs":               int64(HookFastPathMs),
	"hookPermissionTimeoutS":       int64(HookPermissionTimeoutS),
	"hookSessionEndBudgetMs":       int64(HookSessionEndBudgetMs),
	"hookPromptMs":                 int64(HookPromptMs),
	"hookComeBackMs":               int64(HookComeBackMs),
	"terminalRestMs":               int64(TerminalRestMs),
	"terminalFlushMs":              int64(TerminalFlushMs),
	"hookAgainMs":                  int64(HookAgainMs),
	"terminalWatchMs":              int64(TerminalWatchMs),
	"conversationKeepBytes":        int64(ConversationKeepBytes),
	"claudeCodeMinVersion":         ClaudeCodeMinVersion,
	"acpProtocolVersion":           int64(AcpProtocolVersion),
	"claudeAgentAcpVersion":        ClaudeAgentAcpVersion,
	"workerRequestBodyMaxBytes":    int64(WorkerRequestBodyMaxBytes),
	"workerCpuMs":                  int64(WorkerCpuMs),
	"workerSubrequests":            int64(WorkerSubrequests),
	"workerConcurrentFetches":      int64(WorkerConcurrentFetches),
	"doRowsWrittenPerDay":          nil,
	"doRequestsPerDay":             nil,
	"r2WritesPerKeyPerS":           int64(R2WritesPerKeyPerS),
	"r2KeyMaxBytes":                int64(R2KeyMaxBytes),
	"doSqlRowMaxBytes":             int64(DoSqlRowMaxBytes),
	"wsReceiveMaxBytes":            int64(WsReceiveMaxBytes),
	"doAutoResponseMaxChars":       int64(DoAutoResponseMaxChars),
	"doTagsPerSocket":              int64(DoTagsPerSocket),
	"doAttachmentMaxBytes":         int64(DoAttachmentMaxBytes),
	"windowsWebdavFileMaxBytes":    int64(WindowsWebdavFileMaxBytes),

	"viewerMaxSessionSubscriptions": int64(ViewerMaxSessionSubscriptions),
	"sessionsChangedPageMax":        int64(SessionsChangedPageMax),
	"machineSpaceMaxPercent":        int64(MachineSpaceMaxPercent),
	"serverProjectsMaxChars":        int64(ServerProjectsMaxChars),
	"flyTokenExpiryHours":           int64(FlyTokenExpiryHours),
	"massDeleteWindowMs":            int64(MassDeleteWindowMs),
	"massChangeWindowMs":            int64(MassChangeWindowMs),
	"storageBudgetBytes":            int64(StorageBudgetBytes),
	"bigFilesPercent":               int64(BigFilesPercent),
	"storageBudgetOldBytes":         int64(StorageBudgetOldBytes),
	"storageWarnPercent":            int64(StorageWarnPercent),
	"appPasswordDailyUploadBytes":   int64(AppPasswordDailyUploadBytes),
	"webDailyUploadBytes":           int64(WebDailyUploadBytes),
	"historyMaxVersionsPerPath":     int64(HistoryMaxVersionsPerPath),
	"sessionEventsMaxBytes":         int64(SessionEventsMaxBytes),
	"doShards":                      int64(DoShards),
	"doPieceMaxBytes":               int64(DoPieceMaxBytes),
	"doRoomBytes":                   int64(DoRoomBytes),
	"doRowsReservePercent":          int64(DoRowsReservePercent),
	"doRoomReserveBytes":            int64(DoRoomReserveBytes),
	"blobOverheadBytes":             int64(BlobOverheadBytes),
	"r2GbMonthMicrodollars":         int64(R2GbMonthMicrodollars),
	"doWaitReservePercent":          int64(DoWaitReservePercent),
	"doNowReservePercent":           int64(DoNowReservePercent),
	"doDayMarginPercent":            int64(DoDayMarginPercent),
	"restsClockSlackMs":             int64(RestsClockSlackMs),
	"doMoveStepMaxBytes":            int64(DoMoveStepMaxBytes),
	"doMoveOverlapMs":               int64(DoMoveOverlapMs),
	"doBucketAnswerMs":              int64(DoBucketAnswerMs),
	"doKeepPercent":                 int64(DoKeepPercent),
	"doDropRowsPercent":             int64(DoDropRowsPercent),
	"doDropStepPercent":             int64(DoDropStepPercent),
	"doMoveListMaxCount":            int64(DoMoveListMaxCount),
	"doLeftoverMaxAgeMs":            int64(DoLeftoverMaxAgeMs),
	"doSessionVersionsMax":          int64(DoSessionVersionsMax),
	"webdavDeadPropsSpaceMaxBytes":  int64(WebdavDeadPropsSpaceMaxBytes),
	"locksPerPrincipalMax":          int64(LocksPerPrincipalMax),
	"webdavLockInfinityMaxEntries":  int64(WebdavLockInfinityMaxEntries),
	"webdavLockBlockMaxS":           int64(WebdavLockBlockMaxS),
	"shareMaxFiles":                 int64(ShareMaxFiles),
	"shareMaxBytes":                 int64(ShareMaxBytes),
	"shareHoldMs":                   int64(ShareHoldMs),
	"webSessionMaxAgeDays":          int64(WebSessionMaxAgeDays),
	"stepUpMaxAgeMs":                int64(StepUpMaxAgeMs),
	"stepUpApproveMaxAgeMs":         int64(StepUpApproveMaxAgeMs),
	"adminTokenTtlMs":               int64(AdminTokenTtlMs),
	"webauthnOpenCeremoniesMax":     int64(WebauthnOpenCeremoniesMax),
	"authFailuresWarnPerWindow":     int64(AuthFailuresWarnPerWindow),
	"awaitingInputMaxS":             int64(AwaitingInputMaxS),
	"turnMaxDurationS":              int64(TurnMaxDurationS),
	"machineDailyRunMaxS":           int64(MachineDailyRunMaxS),
	"apiSpendDailyMaxUsd":           int64(ApiSpendDailyMaxUsd),

	"runAskMs":            int64(RunAskMs),
	"runDataFreshMaxMs":   int64(RunDataFreshMaxMs),
	"runAnswerMs":         int64(RunAnswerMs),
	"runSendMaxMs":        int64(RunSendMaxMs),
	"runFirstLookMs":      int64(RunFirstLookMs),
	"runSayMs":            int64(RunSayMs),
	"runHeldLookMs":       int64(RunHeldLookMs),
	"runsWaitingMax":      int64(RunsWaitingMax),
	"runWaitMaxMs":        int64(RunWaitMaxMs),
	"runSetupWaitMs":      int64(RunSetupWaitMs),
	"runDataAskMs":        int64(RunDataAskMs),
	"runCommandMaxChars":  int64(RunCommandMaxChars),
	"runShellEnvMs":       int64(RunShellEnvMs),
	"runShellEnvKeepMs":   int64(RunShellEnvKeepMs),
	"runResultsAwakeMs":   int64(RunResultsAwakeMs),
	"flushPendingMax":     int64(FlushPendingMax),
	"dataRelayBatchBytes": int64(DataRelayBatchBytes),
	"runLookMs":           int64(RunLookMs),
	"runRetryMaxMs":       int64(RunRetryMaxMs),
	"runNoWayMs":          int64(RunNoWayMs),
	"runLaunchMs":         int64(RunLaunchMs),
	"runLaunchLeaveMs":    int64(RunLaunchLeaveMs),
	"runFollowMs":         int64(RunFollowMs),
	"runUnknownLookMs":    int64(RunUnknownLookMs),
	"runResultsSendMs":    int64(RunResultsSendMs),
	"runResultsMax":       int64(RunResultsMax),
	"runResultKeyBytes":   int64(RunResultKeyBytes),
	"runSmallAskMs":       int64(RunSmallAskMs),
	"runApartAskMs":       int64(RunApartAskMs),
	"toolFileMaxBytes":    int64(ToolFileMaxBytes),
	"toolFileTries":       int64(ToolFileTries),

	"databaseOfCommandHours": int64(DatabaseOfCommandHours),

	"jobMinMs":            int64(JobMinMs),
	"jobStopGraceMs":      int64(JobStopGraceMs),
	"machineJobsStopS":    int64(MachineJobsStopS),
	"jobLastWordsMs":      int64(JobLastWordsMs),
	"jobSignalWaitMs":     int64(JobSignalWaitMs),
	"jobCheckMs":          int64(JobCheckMs),
	"agentCommandMaxMs":   int64(AgentCommandMaxMs),
	"jobOutputMaxBytes":   int64(JobOutputMaxBytes),
	"jobOutputHeadBytes":  int64(JobOutputHeadBytes),
	"jobRecordMaxBytes":   int64(JobRecordMaxBytes),
	"jobsDiskMaxBytes":    int64(JobsDiskMaxBytes),
	"jobKeepDays":         int64(JobKeepDays),
	"jobCleanMs":          int64(JobCleanMs),
	"jobsRunningMax":      int64(JobsRunningMax),
	"jobProcessesMax":     int64(JobProcessesMax),
	"jobMemoryScore":      int64(JobMemoryScore),
	"jobWorkedMs":         int64(JobWorkedMs),
	"jobWorkCpuMs":        int64(JobWorkCpuMs),
	"jobQuietMs":          int64(JobQuietMs),
	"jobMaskMarginBytes":  int64(JobMaskMarginBytes),
	"jobMaskMinChars":     int64(JobMaskMinChars),
	"jobToolChars":        int64(JobToolChars),
	"jobWaitMaxS":         int64(JobWaitMaxS),
	"jobWaitGatherMs":     int64(JobWaitGatherMs),
	"jobWaitsMax":         int64(JobWaitsMax),
	"jobProgressMs":       int64(JobProgressMs),
	"jobNoteMax":          int64(JobNoteMax),
	"jobNameMaxChars":     int64(JobNameMaxChars),
	"jobResumeMaxPerHour": int64(JobResumeMaxPerHour),
	"jobResumeMaxAgeMs":   int64(JobResumeMaxAgeMs),
	"jobScanMs":           int64(JobScanMs),
	"jobsReportMax":       int64(JobsReportMax),
	"jobReportMs":         int64(JobReportMs),

	"runnerRestartDelaysMs": RunnerRestartDelaysMs,
	"runnerCalmMs":          int64(RunnerCalmMs),
	"runnerLeaveMs":         int64(RunnerLeaveMs),
	"runnerAskMs":           int64(RunnerAskMs),
	"runnerToldMs":          int64(RunnerToldMs),
	"jobsStopMaxMs":         int64(JobsStopMaxMs),
	"jobReadMaxBytes":       int64(JobReadMaxBytes),
	"jobFindMaxChars":       int64(JobFindMaxChars),
	"jobEndKeepBytes":       int64(JobEndKeepBytes),
	"jobAnswerMs":           int64(JobAnswerMs),
	"jobRemoteWaitMs":       int64(JobRemoteWaitMs),
	"jobFormsMax":           int64(JobFormsMax),
	"jobAsksMax":            int64(JobAsksMax),

	"cliPollIntervalMs":         int64(CliPollIntervalMs),
	"localProviderPollMs":       int64(LocalProviderPollMs),
	"jsonBodyMaxBytes":          int64(JsonBodyMaxBytes),
	"sheetInputMaxBytes":        int64(SheetInputMaxBytes),
	"sheetDecompressedMaxBytes": int64(SheetDecompressedMaxBytes),
	"sheetZipEntriesMax":        int64(SheetZipEntriesMax),
	"sheetParseTimeoutMs":       int64(SheetParseTimeoutMs),
	"sheetRowsMax":              int64(SheetRowsMax),
	"sheetColumnsMax":           int64(SheetColumnsMax),
	"webLastLookMaxBytes":       int64(WebLastLookMaxBytes),
	"webLastLookMaxAgeMs":       int64(WebLastLookMaxAgeMs),
	"webLastLookSessionsMax":    int64(WebLastLookSessionsMax),
	"leaveSendMaxBytes":         int64(LeaveSendMaxBytes),
	"leaveWaitMs":               int64(LeaveWaitMs),
	"webLastLookWriteAfterMs":   int64(WebLastLookWriteAfterMs),
	"webRecordsWaitMs":          int64(WebRecordsWaitMs),
	"webShellFallbackMs":        int64(WebShellFallbackMs),
	"webSlowAfterMs":            int64(WebSlowAfterMs),
	"webOfflineAfterMs":         int64(WebOfflineAfterMs),
	"webUndoMs":                 int64(WebUndoMs),
	"webSentLostAfterMs":        int64(WebSentLostAfterMs),
	"webStartReadFirstMs":       int64(WebStartReadFirstMs),
	"webStartReadEveryMs":       int64(WebStartReadEveryMs),
	"webStartReadLongAfter":     int64(WebStartReadLongAfter),
	"webStartReadLongMs":        int64(WebStartReadLongMs),
	"webPhotoMaxEdgePx":         int64(WebPhotoMaxEdgePx),
	"webRequestTimeoutMs":       int64(WebRequestTimeoutMs),
	"webTapWaitMinMs":           int64(WebTapWaitMinMs),
	"webTapRefusedMax":          int64(WebTapRefusedMax),
	"webTapSmallMaxBytes":       int64(WebTapSmallMaxBytes),
	"webTapLookPagesMax":        int64(WebTapLookPagesMax),
	"webMachineFilesMax":        int64(WebMachineFilesMax),
	"webRefusedShowAfterMs":     int64(WebRefusedShowAfterMs),
	"webdavXmlDepthMax":         int64(WebdavXmlDepthMax),
	"webdavIfConditionsMax":     int64(WebdavIfConditionsMax),
	"controlBodyMaxBytes":       int64(ControlBodyMaxBytes),
	"wrapperBringBackPollMs":    int64(WrapperBringBackPollMs),
	"wrapperBringBackWaitMs":    int64(WrapperBringBackWaitMs),
	"setupRouterHealthWaitMs":   int64(SetupRouterHealthWaitMs),
	"setupNewAddressMs":         int64(SetupNewAddressMs),
	"setupRouterHealthAskMs":    int64(SetupRouterHealthAskMs),
	"setupHttpAttempts":         int64(SetupHttpAttempts),
	"setupHttpTimeoutMs":        int64(SetupHttpTimeoutMs),
	"setupArchiveMaxBytes":      int64(SetupArchiveMaxBytes),
	"setupFlyAppNameAttempts":   int64(SetupFlyAppNameAttempts),
	"setupFlyLoginTimeoutMs":    int64(SetupFlyLoginTimeoutMs),
	"setupFlyOrgTokenHours":     int64(SetupFlyOrgTokenHours),
	"setupOwnMachineOnlineMs":   int64(SetupOwnMachineOnlineMs),
	"setupLookMs":               int64(SetupLookMs),
	"setupLookSessions":         int64(SetupLookSessions),
	"setupLookHeadBytes":        int64(SetupLookHeadBytes),
	"setupNamesShown":           int64(SetupNamesShown),
	"setupRoomCheckMs":          int64(SetupRoomCheckMs),
	"setupNamesWaitMs":          int64(SetupNamesWaitMs),
	"setupKeepListMax":          int64(SetupKeepListMax),
	"setupSignOutTimeoutMs":     int64(SetupSignOutTimeoutMs),
	"setupR2PollMs":             int64(SetupR2PollMs),
	"setupR2WaitMs":             int64(SetupR2WaitMs),
	"setupCodesMax":             int64(SetupCodesMax),
	"setupLookAtOnce":           int64(SetupLookAtOnce),
	"setupHelpAfterMs":          int64(SetupHelpAfterMs),
	"wranglerVersion":           WranglerVersion,
	"setupToolTimeoutMs":        int64(SetupToolTimeoutMs),
	"setupLinkHoldMs":           int64(SetupLinkHoldMs),
	"setupHelloWaitMs":          int64(SetupHelloWaitMs),
	"setupWorkersAtOnce":        int64(SetupWorkersAtOnce),
	"setupUploadAttempts":       int64(SetupUploadAttempts),
	"setupNpmThreads":           int64(SetupNpmThreads),
	"setupUploadMs":             int64(SetupUploadMs),
	"setupProgramStopMs":        int64(SetupProgramStopMs),
	"setupSameSignalMs":         int64(SetupSameSignalMs),
	"setupUserManagerMs":        int64(SetupUserManagerMs),
	"setupWindowsAskMs":         int64(SetupWindowsAskMs),
	"setupProgramsEndMs":        int64(SetupProgramsEndMs),
	"setupLinkOpenerMs":         int64(SetupLinkOpenerMs),
	"setupInotifyWatches":       int64(SetupInotifyWatches),
	"setModeWaitMs":             int64(SetModeWaitMs),
	"agentFollowUpMs":           int64(AgentFollowUpMs),
	"promptSetupWaitMs":         int64(PromptSetupWaitMs),
	"trustItemsMax":             int64(TrustItemsMax),
	"trustNameMaxChars":         int64(TrustNameMaxChars),
	"trustNamesShown":           int64(TrustNamesShown),
	"trustFileMaxBytes":         int64(TrustFileMaxBytes),
	"trustReadMaxBytes":         int64(TrustReadMaxBytes),
	"trustTreeMaxEntries":       int64(TrustTreeMaxEntries),
	"trustGrantItemsMax":        int64(TrustGrantItemsMax),
	"trustListMaxPercent":       int64(TrustListMaxPercent),
	"npmMinReleaseAgeDays":      int64(NpmMinReleaseAgeDays),
	"npmInstallTimeoutMs":       int64(NpmInstallTimeoutMs),
	"npmKillGraceMs":            int64(NpmKillGraceMs),
	"npmRetryHours":             NpmRetryHours,
	"agentLoginWaitMs":          int64(AgentLoginWaitMs),
	"agentLoginWarnBeforeDays":  int64(AgentLoginWarnBeforeDays),
	"agentAuthCheckIntervalMs":  int64(AgentAuthCheckIntervalMs),
	"agentAuthCheckTimeoutMs":   int64(AgentAuthCheckTimeoutMs),

	"enrollmentCodesOpenMax": int64(EnrollmentCodesOpenMax),
	"enrollAskIntervalMs":    int64(EnrollAskIntervalMs),
	"addQuietMs":             int64(AddQuietMs),
	"machinesMax":            int64(MachinesMax),
	"addListedMs":            int64(AddListedMs),
	"agreementWordsMax":      int64(AgreementWordsMax),
	"serverDiskMinMb":        int64(ServerDiskMinMb),
	"serverDiskLowMb":        int64(ServerDiskLowMb),
	"serverMemoryLowMb":      int64(ServerMemoryLowMb),
	"serverCheckTimeoutS":    int64(ServerCheckTimeoutS),
	"serverClockOffMaxS":     int64(ServerClockOffMaxS),
	"serverTextMaxChars":     int64(ServerTextMaxChars),
	"dockerStartWaitS":       int64(DockerStartWaitS),
	"dockerAgainS":           int64(DockerAgainS),
	"aptWaitS":               int64(AptWaitS),
	"aptAgainS":              int64(AptAgainS),
	"serverJoinWaitS":        int64(ServerJoinWaitS),
	"installFollowS":         int64(InstallFollowS),
	"installLockTries":       int64(InstallLockTries),
	"sudoAgainS":             int64(SudoAgainS),
	"addConnectTimeoutMs":    int64(AddConnectTimeoutMs),
	"addReconnectMax":        int64(AddReconnectMax),
	"addShareIdleMs":         int64(AddShareIdleMs),
	"addLookTimeoutMs":       int64(AddLookTimeoutMs),
	"addLookAgainMs":         int64(AddLookAgainMs),
	"addReplyMaxBytes":       int64(AddReplyMaxBytes),
	"addLineMaxChars":        int64(AddLineMaxChars),
	"addErrorsMaxBytes":      int64(AddErrorsMaxBytes),
	"addSignInSeenMs":        int64(AddSignInSeenMs),
	"addGpuWaitMs":           int64(AddGpuWaitMs),
	"addCallEndMs":           int64(AddCallEndMs),

	"joinDoorTtlMs":       int64(JoinDoorTtlMs),
	"joinDoorMaxTries":    int64(JoinDoorMaxTries),
	"joinRequestTtlMs":    int64(JoinRequestTtlMs),
	"joinRequestsOpenMax": int64(JoinRequestsOpenMax),
	"joinNumberDigits":    int64(JoinNumberDigits),
	"joinNumbersMax":      int64(JoinNumbersMax),
	"joinPollMs":          int64(JoinPollMs),
	"joinDiskFreePercent": int64(JoinDiskFreePercent),

	"trustListMaxBytes":   int64(TrustListMaxBytes),
	"trustNumberDigits":   int64(TrustNumberDigits),
	"trustClockSlackMs":   int64(TrustClockSlackMs),
	"orderValidMs":        int64(OrderValidMs),
	"yesPageTtlMs":        int64(YesPageTtlMs),
	"hereWaitsMax":        int64(HereWaitsMax),
	"reviewLinesMax":      int64(ReviewLinesMax),
	"reviewLineMaxChars":  int64(ReviewLineMaxChars),
	"reviewAroundLines":   int64(ReviewAroundLines),
	"yesPasswordMinChars": int64(YesPasswordMinChars),
	"yesArgonPasses":      int64(YesArgonPasses),
	"yesArgonMemoryKib":   int64(YesArgonMemoryKib),
	"yesArgonLanes":       int64(YesArgonLanes),
	"bringBackLookMs":     int64(BringBackLookMs),
	"trustRetriesMax":     int64(TrustRetriesMax),
	"trustAnswerMaxBytes": int64(TrustAnswerMaxBytes),
	"trustAskAgainMs":     int64(TrustAskAgainMs),
	"removePullMaxMs":     int64(RemovePullMaxMs),
	"stampClockMaxMs":     int64(StampClockMaxMs),
	"stampPlaces":         int64(StampPlaces),
	"signAgainWaitMs":     int64(SignAgainWaitMs),
	"stateCompareMax":     int64(StateCompareMax),
	"changeNotesMax":      int64(ChangeNotesMax),

	"notifyDelayMs":           int64(NotifyDelayMs),
	"notifyTouchedMs":         int64(NotifyTouchedMs),
	"notifyLongReplyMs":       int64(NotifyLongReplyMs),
	"notifySleepAfterMs":      int64(NotifySleepAfterMs),
	"viewerScreenIntervalMs":  int64(ViewerScreenIntervalMs),
	"ownerCheckIntervalMs":    int64(OwnerCheckIntervalMs),
	"pushTtlS":                int64(PushTtlS),
	"pushTokenTtlS":           int64(PushTokenTtlS),
	"pushTokenRenewBeforeS":   int64(PushTokenRenewBeforeS),
	"pushTimeoutMs":           int64(PushTimeoutMs),
	"pushRetryDelaysMs":       PushRetryDelaysMs,
	"pushSendsPerRun":         int64(PushSendsPerRun),
	"pushPadBytes":            int64(PushPadBytes),
	"pushNameMaxChars":        int64(PushNameMaxChars),
	"pushAddressesMax":        int64(PushAddressesMax),
	"pushAddressIdleDays":     int64(PushAddressIdleDays),
	"pushSeenIntervalMs":      int64(PushSeenIntervalMs),
	"pushEndpointMaxChars":    int64(PushEndpointMaxChars),
	"modeChangeWaitMs":        int64(ModeChangeWaitMs),
	"modeKeptWaitMs":          int64(ModeKeptWaitMs),
	"ownerYesAheadMaxMs":      int64(OwnerYesAheadMaxMs),
	"agentScanMs":             int64(AgentScanMs),
	"ownAgentsMax":            int64(OwnAgentsMax),
	"ownAgentFileMaxBytes":    int64(OwnAgentFileMaxBytes),
	"agentProbeTimeoutMs":     int64(AgentProbeTimeoutMs),
	"agentHelloTimeoutMs":     int64(AgentHelloTimeoutMs),
	"agentHelloNoiseMaxBytes": int64(AgentHelloNoiseMaxBytes),
	"agentHelloMaxBytes":      int64(AgentHelloMaxBytes),
	"agentFamilyLookMs":       int64(AgentFamilyLookMs),
	"agentPackageMinAgeMs":    int64(AgentPackageMinAgeMs),
	"agentSignInTimeoutMs":    int64(AgentSignInTimeoutMs),
	"agentSignInOpenWaitMs":   int64(AgentSignInOpenWaitMs),
	"agentSignInLineMaxBytes": int64(AgentSignInLineMaxBytes),
	"addedAgentsMax":          int64(AddedAgentsMax),
	"deviceAgentModesMax":     int64(DeviceAgentModesMax),
	"agentStartTimeoutMs":     int64(AgentStartTimeoutMs),
	"agentSetUpWaitMs":        int64(AgentSetUpWaitMs),
	"agentChangeTimeoutMs":    int64(AgentChangeTimeoutMs),
	"agentSlowMs":             int64(AgentSlowMs),
	"agentLineMaxBytes":       int64(AgentLineMaxBytes),
	"agentErrorMaxChars":      int64(AgentErrorMaxChars),
	"agentInstallDelaysMs":    AgentInstallDelaysMs,
	"handoverEarlierMax":      int64(HandoverEarlierMax),
	"handoverReadMaxMs":       int64(HandoverReadMaxMs),
	"handoverSweepMs":         int64(HandoverSweepMs),
	"agentDownloadMaxBytes":   int64(AgentDownloadMaxBytes),
	"agentUnpackedMaxBytes":   int64(AgentUnpackedMaxBytes),
	"agentFilesMax":           int64(AgentFilesMax),
	"handoverWholeMaxBytes":   int64(HandoverWholeMaxBytes),
	"handoverRecentMaxBytes":  int64(HandoverRecentMaxBytes),
	"handoverPromptsMaxBytes": int64(HandoverPromptsMaxBytes),
	"handoverRecentTurns":     int64(HandoverRecentTurns),
	"handoverResultMaxBytes":  int64(HandoverResultMaxBytes),
	"handoverLineMaxBytes":    int64(HandoverLineMaxBytes),

	"hostFactsTimeoutMs":      int64(HostFactsTimeoutMs),
	"powerCommandTimeoutMs":   int64(PowerCommandTimeoutMs),
	"powerReadTimeoutMs":      int64(PowerReadTimeoutMs),
	"powerKillGraceMs":        int64(PowerKillGraceMs),
	"powerOutputMaxBytes":     int64(PowerOutputMaxBytes),
	"powerMessageMaxChars":    int64(PowerMessageMaxChars),
	"powerSignInsMax":         int64(PowerSignInsMax),
	"hostAnswerMs":            int64(HostAnswerMs),
	"hostBusyLoadHundredths":  int64(HostBusyLoadHundredths),
	"hostBusyGpuPercent":      int64(HostBusyGpuPercent),
	"wakePackets":             int64(WakePackets),
	"wakePacketGapMs":         int64(WakePacketGapMs),
	"startKeyCallTimeoutMs":   int64(StartKeyCallTimeoutMs),
	"startKeyCheckMs":         int64(StartKeyCheckMs),
	"startKeyRetryMs":         int64(StartKeyRetryMs),
	"startKeySettleMs":        int64(StartKeySettleMs),
	"startKeyAzureYears":      int64(StartKeyAzureYears),
	"powerOrderTtlMs":         int64(PowerOrderTtlMs),
	"powerOrderKeptMs":        int64(PowerOrderKeptMs),
	"powerSaveStallMs":        int64(PowerSaveStallMs),
	"powerOffWaitMs":          int64(PowerOffWaitMs),
	"powerStartMaxMs":         int64(PowerStartMaxMs),
	"powerReadEveryMs":        int64(PowerReadEveryMs),
	"powerProgressMinMs":      int64(PowerProgressMinMs),
	"powerLockRetryMs":        int64(PowerLockRetryMs),
	"powerLeftNamesMax":       int64(PowerLeftNamesMax),
	"powerProgramsMax":        int64(PowerProgramsMax),
	"powerProgramsEveryMs":    int64(PowerProgramsEveryMs),
	"powerPlansMax":           int64(PowerPlansMax),
	"powerTellMs":             int64(PowerTellMs),
	"powerAdoptRetryMs":       int64(PowerAdoptRetryMs),
	"startKeyTapMs":           int64(StartKeyTapMs),
	"startKeyRenewMs":         int64(StartKeyRenewMs),
	"hostPieceTimeoutS":       int64(HostPieceTimeoutS),
	"hostPieceOutputMaxBytes": int64(HostPieceOutputMaxBytes),
	"hostPieceDockerTimeoutS": int64(HostPieceDockerTimeoutS),
	"hostPiecesMax":           int64(HostPiecesMax),
	"dataMinBytes":            int64(DataMinBytes),
	"dataPackMinFiles":        int64(DataPackMinFiles),
	"dataSettleMs":            int64(DataSettleMs),
	"dataBatchBytes":          int64(DataBatchBytes),
	"dataBatchPieces":         int64(DataBatchPieces),
	"dataShortLivedMs":        int64(DataShortLivedMs),
	"diskReservePercent":      int64(DiskReservePercent),
	"diskReserveMaxBytes":     int64(DiskReserveMaxBytes),
	"dataPipeOpenMs":          int64(DataPipeOpenMs),
	"dataPipeIdleMs":          int64(DataPipeIdleMs),
	"dataBackgroundStartMs":   int64(DataBackgroundStartMs),

	"dataPipeFirstFrameMaxBytes": int64(DataPipeFirstFrameMaxBytes),
	"dataPipeUnprovenMax":        int64(DataPipeUnprovenMax),

	"dataSayMax":                   int64(DataSayMax),
	"dataAnswerMs":                 int64(DataAnswerMs),
	"dataProgressMs":               int64(DataProgressMs),
	"dataPlanEveryMs":              int64(DataPlanEveryMs),
	"dataStandstillMs":             int64(DataStandstillMs),
	"dataLookAfterEventMs":         int64(DataLookAfterEventMs),
	"dataLookEveryMs":              int64(DataLookEveryMs),
	"dataRefusedKeyMs":             int64(DataRefusedKeyMs),
	"dataRetryMs":                  int64(DataRetryMs),
	"dataRetryMaxMs":               int64(DataRetryMaxMs),
	"dataResendMinMs":              int64(DataResendMinMs),
	"dataResultsDayBytes":          int64(DataResultsDayBytes),
	"dataAutoOutboundMonthlyBytes": int64(DataAutoOutboundMonthlyBytes),
	"dataOutboundKeptPercent":      int64(DataOutboundKeptPercent),
	"dataSpeedWindowMs":            int64(DataSpeedWindowMs),
	"dataViewMax":                  int64(DataViewMax),
	"dataVersionMax":               int64(DataVersionMax),
	"dataPageMaxChars":             int64(DataPageMaxChars),
	"dataLogMaxRows":               int64(DataLogMaxRows),
	"dataDeletedMax":               int64(DataDeletedMax),
	"dataMovedToMax":               int64(DataMovedToMax),
	"dataLeftMax":                  int64(DataLeftMax),
	"dataUseMaxMs":                 int64(DataUseMaxMs),
	"dataSaveAfterMs":              int64(DataSaveAfterMs),
	"dataOutSaveBytes":             int64(DataOutSaveBytes),
	"dataEndedMax":                 int64(DataEndedMax),

	"movedLooksMax":            int64(MovedLooksMax),
	"projectsPerSpaceMax":      int64(ProjectsPerSpaceMax),
	"projectListMaxBytes":      int64(ProjectListMaxBytes),
	"projectFormerRootsMax":    int64(ProjectFormerRootsMax),
	"keepHereFoldersMax":       int64(KeepHereFoldersMax),
	"keepHereWaitMs":           int64(KeepHereWaitMs),
	"keepHereAskMs":            int64(KeepHereAskMs),
	"keepHereAgainMs":          int64(KeepHereAgainMs),
	"keepHereLookMs":           int64(KeepHereLookMs),
	"trayProjectsMax":          int64(TrayProjectsMax),
	"trayProjectsLookMs":       int64(TrayProjectsLookMs),
	"trayProjectsOrderMs":      int64(TrayProjectsOrderMs),
	"projectActiveDays":        int64(ProjectActiveDays),
	"gitFileMaxBytes":          int64(GitFileMaxBytes),
	"gpuDriverBranches":        GpuDriverBranches,
	"gpuPciIdMin":              int64(GpuPciIdMin),
	"gpuFabricMinCount":        int64(GpuFabricMinCount),
	"gpuToolkitVersion":        GpuToolkitVersion,
	"gpuDiskMinMb":             int64(GpuDiskMinMb),
	"gpuBootDiskMinMb":         int64(GpuBootDiskMinMb),
	"gpuAptLockWaitS":          int64(GpuAptLockWaitS),
	"gpuQueryTimeoutS":         int64(GpuQueryTimeoutS),
	"gpuDockerWaitS":           int64(GpuDockerWaitS),
	"gpuCheckTimeoutS":         int64(GpuCheckTimeoutS),
	"gpuCheckBytes":            int64(GpuCheckBytes),
	"gpuNewServerMaxS":         int64(GpuNewServerMaxS),
	"gpuTextMaxChars":          int64(GpuTextMaxChars),
	"gpuLineMaxChars":          int64(GpuLineMaxChars),
	"gpuUnitMinGapMs":          int64(GpuUnitMinGapMs),
	"gpuQuietEveryS":           int64(GpuQuietEveryS),
	"gpuLookAgainTimeoutS":     int64(GpuLookAgainTimeoutS),
	"gpuLateMaxS":              int64(GpuLateMaxS),
	"gpuTriesMax":              int64(GpuTriesMax),
	"gpuSharedMemoryPercent":   int64(GpuSharedMemoryPercent),
	"gpuStatusIntervalMs":      int64(GpuStatusIntervalMs),
	"gpuStateMaxBytes":         int64(GpuStateMaxBytes),
	"sealPadBytes":             int64(SealPadBytes),
	"valueFileMaxBytes":        int64(ValueFileMaxBytes),
	"valueNamesMax":            int64(ValueNamesMax),
	"valueNameMaxChars":        int64(ValueNameMaxChars),
	"valueFilesPerProjectMax":  int64(ValueFilesPerProjectMax),
	"valueScanEntriesMax":      int64(ValueScanEntriesMax),
	"valueFilesMax":            int64(ValueFilesMax),
	"valueCopiesPerRequestMax": int64(ValueCopiesPerRequestMax),
	"valuesPassIntervalMs":     int64(ValuesPassIntervalMs),
	"valuesReadyWaitMs":        int64(ValuesReadyWaitMs),
	"valuesLookIntervalMs":     int64(ValuesLookIntervalMs),
	"valuesSearchIntervalMs":   int64(ValuesSearchIntervalMs),
	"valuesForgetAfterMs":      int64(ValuesForgetAfterMs),
	"valuesLockPollMs":         int64(ValuesLockPollMs),
	"valueSecretMinBytes":      int64(ValueSecretMinBytes),
	"valueSecretPlainMinBytes": int64(ValueSecretPlainMinBytes),
	"valueSecretLineMinBytes":  int64(ValueSecretLineMinBytes),
	"valueHaveFilesMax":        int64(ValueHaveFilesMax),
	"valuesNewPlaceWaitMs":     int64(ValuesNewPlaceWaitMs),
	"ownerPlacesDays":          int64(OwnerPlacesDays),
	"ownerPlacesMax":           int64(OwnerPlacesMax),
	"ownerPlaceNoteMs":         int64(OwnerPlaceNoteMs),
	"ownerKeysMax":             int64(OwnerKeysMax),
	"ownerKeyAfterMs":          int64(OwnerKeyAfterMs),

	"projectReadyWaitMs":          int64(ProjectReadyWaitMs),
	"projectReadyShowMs":          int64(ProjectReadyShowMs),
	"projectReadyPollMs":          int64(ProjectReadyPollMs),
	"projectLooksMax":             int64(ProjectLooksMax),
	"projectRetryMaxMs":           int64(ProjectRetryMaxMs),
	"projectJobsMax":              int64(ProjectJobsMax),
	"projectJobMemoryBytes":       int64(ProjectJobMemoryBytes),
	"projectOomScoreAdj":          int64(ProjectOomScoreAdj),
	"projectUnitsMax":             int64(ProjectUnitsMax),
	"projectServicesMax":          int64(ProjectServicesMax),
	"projectFolderDepth":          int64(ProjectFolderDepth),
	"projectFolderEntriesMax":     int64(ProjectFolderEntriesMax),
	"projectFileReadMaxBytes":     int64(ProjectFileReadMaxBytes),
	"projectLockReadMaxBytes":     int64(ProjectLockReadMaxBytes),
	"projectYamlLineMaxBytes":     int64(ProjectYamlLineMaxBytes),
	"projectAskedMaxBytes":        int64(ProjectAskedMaxBytes),
	"projectNamesMax":             int64(ProjectNamesMax),
	"projectNamesShownMax":        int64(ProjectNamesShownMax),
	"projectNameLookupsMax":       int64(ProjectNameLookupsMax),
	"projectComposeServicesMax":   int64(ProjectComposeServicesMax),
	"projectRequirementsMax":      int64(ProjectRequirementsMax),
	"projectToolLimitMs":          int64(ProjectToolLimitMs),
	"projectPackagesLimitMs":      int64(ProjectPackagesLimitMs),
	"projectSetupLimitMs":         int64(ProjectSetupLimitMs),
	"projectSetupTriesMax":        int64(ProjectSetupTriesMax),
	"projectAskLimitMs":           int64(ProjectAskLimitMs),
	"projectAnswerMaxBytes":       int64(ProjectAnswerMaxBytes),
	"projectCleanLimitMs":         int64(ProjectCleanLimitMs),
	"projectKillGraceMs":          int64(ProjectKillGraceMs),
	"projectWordsMax":             int64(ProjectWordsMax),
	"projectTailBytes":            int64(ProjectTailBytes),
	"projectIdleMs":               int64(ProjectIdleMs),
	"projectIdleCpuMs":            int64(ProjectIdleCPUMs),
	"projectRoomCheckMs":          int64(ProjectRoomCheckMs),
	"projectToolRoomBytes":        int64(ProjectToolRoomBytes),
	"projectPackagesRoomBytes":    int64(ProjectPackagesRoomBytes),
	"projectServiceRoomBytes":     int64(ProjectServiceRoomBytes),
	"projectArchiveMaxBytes":      int64(ProjectArchiveMaxBytes),
	"projectArchiveUnpackedBytes": int64(ProjectArchiveUnpackedBytes),
	"projectVersionsMaxBytes":     int64(ProjectVersionsMaxBytes),
	"projectFetchIdleMs":          int64(ProjectFetchIdleMs),
	"projectFetchTries":           int64(ProjectFetchTries),
	"projectServiceStartMs":       int64(ProjectServiceStartMs),
	"projectServiceAskMs":         int64(ProjectServiceAskMs),
	"projectServicesStopMs":       int64(ProjectServicesStopMs),
	"postgresSharedBuffers":       PostgresSharedBuffers,
	"redisDatabaseMax":            int64(RedisDatabaseMax),
	"projectPython":               ProjectPython,
	"projectPythonOldest":         ProjectPythonOldest,
	"projectPnpm":                 ProjectPnpm,
	"projectPnpmLock6":            ProjectPnpmLock6,
	"projectPnpmLock5":            ProjectPnpmLock5,
	"projectYarnClassic":          ProjectYarnClassic,
	"projectYarn":                 ProjectYarn,
	"projectYarnLock4":            ProjectYarnLock4,
	"projectYarnLock5":            ProjectYarnLock5,
	"projectYarnLock6":            ProjectYarnLock6,
	"projectYarnLock8":            ProjectYarnLock8,
	"projectYarnLock9":            ProjectYarnLock9,
	"projectBun":                  ProjectBun,
	"projectPoetry":               ProjectPoetry,
	"projectPoetryLock1":          ProjectPoetryLock1,
	"projectPackaging":            ProjectPackaging,
	"projectSetuptools":           ProjectSetuptools,
	"projectPipenv":               ProjectPipenv,
	"gitAuthorMaxBytes":           int64(GitAuthorMaxBytes),

	"projectUv":                  ProjectUv,
	"computerProjectDays":        int64(ComputerProjectDays),
	"computerListMs":             int64(ComputerListMs),
	"computerLookMs":             int64(ComputerLookMs),
	"computerInstallQuietMs":     int64(ComputerInstallQuietMs),
	"computerListNamesMax":       int64(ComputerListNamesMax),
	"computerRecordsMax":         int64(ComputerRecordsMax),
	"computerInstallRoomPercent": int64(ComputerInstallRoomPercent),
	"computerInstallsMax":        int64(ComputerInstallsMax),
	"computerInstallsCpus":       int64(ComputerInstallsCpus),
	"computerInstallsMemory":     int64(ComputerInstallsMemory),
	"computerCopyFileMaxBytes":   int64(ComputerCopyFileMaxBytes),
	"homebrewInstallTimeoutMs":   int64(HomebrewInstallTimeoutMs),
	"homebrewIdleMs":             int64(HomebrewIdleMs),

	"databaseFilesMax":  int64(DatabaseFilesMax),
	"databaseReadMs":    int64(DatabaseReadMs),
	"databaseReadTries": int64(DatabaseReadTries),
	"databaseRoomBytes": int64(DatabaseRoomBytes),

	"deviceStatusIdleIntervalMs":     int64(DeviceStatusIdleIntervalMs),
	"deviceCountsIntervalMs":         int64(DeviceCountsIntervalMs),
	"deviceReportStaleMs":            int64(DeviceReportStaleMs),
	"deviceReportSaveIntervalMs":     int64(DeviceReportSaveIntervalMs),
	"deviceSeenSaveIntervalMs":       int64(DeviceSeenSaveIntervalMs),
	"deviceAgentsMax":                int64(DeviceAgentsMax),
	"deviceWarningsMaxBytes":         int64(DeviceWarningsMaxBytes),
	"machineSpaceIdlePullIntervalMs": int64(MachineSpaceIdlePullIntervalMs),
	"machineIdlePullIntervalMs":      int64(MachineIdlePullIntervalMs),
	"hardwareTextMaxChars":           int64(HardwareTextMaxChars),
	"hardwareGpusMax":                int64(HardwareGpusMax),
	"hardwareCardMinBytes":           int64(HardwareCardMinBytes),
	"hardwareCpusMax":                int64(HardwareCpusMax),
	"hardwareBytesMax":               int64(HardwareBytesMax),
	"hardwareReadTimeoutMs":          int64(HardwareReadTimeoutMs),
	"diskReadTimeoutMs":              int64(DiskReadTimeoutMs),
	"diskFreeChangeBytes":            int64(DiskFreeChangeBytes),
	"diskFreeChangePercent":          int64(DiskFreeChangePercent),

	"cutTextMaxBytes":       int64(CutTextMaxBytes),
	"liveOutputMaxBytes":    int64(LiveOutputMaxBytes),
	"codexMinVersion":       CodexMinVersion,
	"codexOldQuietMs":       int64(CodexOldQuietMs),
	"codexAcpVersion":       CodexAcpVersion,
	"codexInstallTimeoutMs": int64(CodexInstallTimeoutMs),
	"agentLockWaitMs":       int64(AgentLockWaitMs),
	"agentSandboxCheckMs":   int64(AgentSandboxCheckMs),
	"agentNamesMaxBytes":    int64(AgentNamesMaxBytes),
	"codexTrustMaxBytes":    int64(CodexTrustMaxBytes),
	"trustParseMaxBytes":    int64(TrustParseMaxBytes),

	"windowsSuspendNoticeMs":  int64(WindowsSuspendNoticeMs),
	"windowsStandbyNoticeMs":  int64(WindowsStandbyNoticeMs),
	"windowsLidSuspendWaitMs": int64(WindowsLidSuspendWaitMs),
	"windowsShutdownBudgetMs": int64(WindowsShutdownBudgetMs),
	"windowsWatchBufferBytes": int64(WindowsWatchBufferBytes),
	"windowsPathWarnChars":    int64(WindowsPathWarnChars),
	"windowsReplaceRetryMs":   int64(WindowsReplaceRetryMs),
	"windowsReplaceWaitMs":    int64(WindowsReplaceWaitMs),
	"windowsSettingNoticeMs":  int64(WindowsSettingNoticeMs),
	"windowsTaskWaitMs":       int64(WindowsTaskWaitMs),
	"windowsTaskbarWaitMs":    int64(WindowsTaskbarWaitMs),
	"wrapperResizePollMs":     int64(WrapperResizePollMs),
	"daemonLockRetryMs":       int64(DaemonLockRetryMs),
	"supervisorRestartMinMs":  int64(SupervisorRestartMinMs),
	"supervisorRestartMaxMs":  int64(SupervisorRestartMaxMs),

	"copyChangesMaxBytes":      int64(CopyChangesMaxBytes),
	"copyChangesFileMaxBytes":  int64(CopyChangesFileMaxBytes),
	"copyChangesFilesMax":      int64(CopyChangesFilesMax),
	"copyChangesNamesMaxBytes": int64(CopyChangesNamesMaxBytes),
	"copyCloneMaxMs":           int64(CopyCloneMaxMs),

	"portScanIntervalMs":         int64(PortScanIntervalMs),
	"portGoneAfterMs":            int64(PortGoneAfterMs),
	"portsListMax":               int64(PortsListMax),
	"portReportsMax":             int64(PortReportsMax),
	"portReportWindowMs":         int64(PortReportWindowMs),
	"portSystemFirst":            int64(PortSystemFirst),
	"portLabelTimeoutMs":         int64(PortLabelTimeoutMs),
	"portLabelTries":             int64(PortLabelTries),
	"portLabelAnswerMaxBytes":    int64(PortLabelAnswerMaxBytes),
	"forwardsMax":                int64(ForwardsMax),
	"forwardIdleCloseHours":      int64(ForwardIdleCloseHours),
	"forwardFirstBytesWaitMs":    int64(ForwardFirstBytesWaitMs),
	"forwardRequestHeadMaxBytes": int64(ForwardRequestHeadMaxBytes),
	"forwardAnswerLingerMs":      int64(ForwardAnswerLingerMs),
	"forwardAcceptRetryMs":       int64(ForwardAcceptRetryMs),
	"forwardPortCheckMs":         int64(ForwardPortCheckMs),
	"portProcessStopMs":          int64(PortProcessStopMs),
	"forwardDaySharePercent":     int64(ForwardDaySharePercent),
	"dayCountSaveMs":             int64(DayCountSaveMs),
	"tunnelStreamsMax":           int64(TunnelStreamsMax),
	"tunnelStreamBufferBytes":    int64(TunnelStreamBufferBytes),
	"tunnelBufferBytes":          int64(TunnelBufferBytes),
	"tunnelPieceBytes":           int64(TunnelPieceBytes),
	"tunnelGoneCheckMs":          int64(TunnelGoneCheckMs),
	"tunnelMessageMaxBytes":      int64(TunnelMessageMaxBytes),
	"tunnelGatherMs":             int64(TunnelGatherMs),
	"tunnelMessageGapMs":         int64(TunnelMessageGapMs),
	"tunnelMessagesPerSecondMax": int64(TunnelMessagesPerSecondMax),
	"tunnelPingIntervalMs":       int64(TunnelPingIntervalMs),
	"tunnelDialTimeoutMs":        int64(TunnelDialTimeoutMs),

	"copyGitMinVersion":       CopyGitMinVersion,
	"copyNameMaxChars":        int64(CopyNameMaxChars),
	"copyIncludeFileMaxBytes": int64(CopyIncludeFileMaxBytes),
	"copyCommitFileMaxBytes":  int64(CopyCommitFileMaxBytes),
	"copyPortBase":            int64(CopyPortBase),
	"copyPortBlockSize":       int64(CopyPortBlockSize),
	"copyScriptTimeoutMs":     int64(CopyScriptTimeoutMs),
	"copyMergeRoundsMax":      int64(CopyMergeRoundsMax),
	"copySavedDays":           int64(CopySavedDays),
	"copyLogLinesShown":       int64(CopyLogLinesShown),
}

// FreePlanDefaults maps the config.md §9 names whose Free-plan value differs.
var FreePlanDefaults = map[string]int64{
	"blobMissingQueryMax":   FreeBlobMissingQueryMax,
	"downloadMaxChunkReads": FreeDownloadMaxChunkReads,
	"zipMaxChunkReads":      FreeZipMaxChunkReads,
	"webdavPutMaxBytes":     FreeWebdavPutMaxBytes,
	"workerCpuMs":           FreeWorkerCpuMs,
	"workerSubrequests":     FreeWorkerSubrequests,
	"doRowsWrittenPerDay":   FreeDoRowsWrittenPerDay,
	"doRequestsPerDay":      FreeDoRequestsPerDay,
}

// DefaultFor returns the value of a config.md §9 name under plan (nil for unknown names).
func DefaultFor(name string, plan Plan) any {
	if plan == PlanFree {
		if v, ok := FreePlanDefaults[name]; ok {
			return v
		}
	}
	return Defaults[name]
}

// CapsFor returns the effective plan caps reported in GET /v1/status and welcome (config.md §8).
func CapsFor(plan Plan) Caps {
	c := Caps{
		Plan:                  plan,
		WebdavPutMaxBytes:     WebdavPutMaxBytes,
		DownloadMaxChunkReads: DownloadMaxChunkReads,
		ZipMaxChunkReads:      ZipMaxChunkReads,
		BlobBatchMaxCount:     BlobBatchMaxCount,
		BlobMissingQueryMax:   BlobMissingQueryMax,
		WorkerCPUMs:           WorkerCpuMs,
	}
	if plan == PlanFree {
		c.WebdavPutMaxBytes = FreeWebdavPutMaxBytes
		c.DownloadMaxChunkReads = FreeDownloadMaxChunkReads
		c.ZipMaxChunkReads = FreeZipMaxChunkReads
		c.BlobMissingQueryMax = FreeBlobMissingQueryMax
		c.WorkerCPUMs = FreeWorkerCpuMs
	}
	return c
}
