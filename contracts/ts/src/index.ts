// Lunafold protocol v1 contracts for TypeScript (router, web page, providers).
//
// Every exported type mirrors a def of the same name in contracts/schema/*.json; the schemas and
// contracts/*.md are the source of truth. Readers ignore unknown fields (contracts/DECISIONS.md D-1);
// writers send exactly the fields declared here. ACP payloads follow the vendored ACP schema
// (contracts/schema/vendor/acp-schema-v1.39.0.json); the Acp* types below cover only the fields
// Lunafold reads and pass every other field through.
import pathRules from "../../examples/state/PathRules.json" with { type: "json" };

export * from "./copies.ts";

// ---------------------------------------------------------------------------------------------
// Versions, names and wire constants
// ---------------------------------------------------------------------------------------------

export const PROTOCOL_VERSION = 1 as const;
/** Placeholder `$id` base of the JSON Schemas; not a real host. */
export const SCHEMA_BASE = "https://schema.lunafold.invalid/v1/";
export const ACP_SCHEMA_VERSION = "1.39.0";
/** Path of the vendored ACP schema, relative to contracts/schema/ and to SCHEMA_BASE. */
export const ACP_SCHEMA_FILE = "vendor/acp-schema-v1.39.0.json";
export const WS_SUBPROTOCOL = "lunafold.v1";
/** `GET /v1/ws/tunnel` (stream.md §12.2), and the one text message on it: both sides are there, send. */
export const TUNNEL_SUBPROTOCOL = "lunafold.tunnel.v1";
export const TUNNEL_READY = '{"v":1,"type":"tunnel.ready"}';
export const SESSION_COOKIE = "__Host-lf_session";
/** Cookie-authenticated mutating requests must carry `Lunafold-Request: 1` (auth.md). */
export const REQUEST_HEADER = "Lunafold-Request";
export const REQUEST_HEADER_VALUE = "1";
/** An upload that can wait carries `Lunafold-Upload: wait`; without it the router takes it for one that cannot (files-api.md §5). */
export const UPLOAD_HEADER = "Lunafold-Upload";
export const UPLOAD_HEADER_WAIT = "wait";
export const BLOB_BATCH_CONTENT_TYPE = "application/vnd.lunafold.blob-batch";
export const PROJECT_URL = "https://github.com/hazemdawahi/lunafold";
export const MACHINE_IMAGE = "ghcr.io/hazemdawahi/lunafold-machine";
export const NPM_PACKAGE = "lunafold";
export const KEYCHAIN_SERVICE = "lunafold";
export const KEYCHAIN_ACCOUNTS = ["device-token"] as const;
export const ACP_CLIENT_NAME = "lunafold";
export const ACP_CLIENT_TITLE = "Lunafold";
/** Scheme of image prompt blocks whose bytes were offloaded to a blob: `lunafold-blob:<sha256>`. */
export const BLOB_URI_SCHEME = "lunafold-blob:";

/** `lunafold/<version> (<os>/<arch>; <laptop|machine>) +https://github.com/hazemdawahi/lunafold` */
export function userAgent(version: Semver, os: Os, arch: Arch, kind: DeviceKind): string {
  return `lunafold/${version} (${os}/${arch}; ${kind}) +${PROJECT_URL}`;
}

export const TOKEN_PREFIXES = {
  device: "lfd_",
  admin: "lfa_",
  bootstrap: "lfb_",
  setupCode: "lfs_",
  enrollmentCode: "lfe_",
  joinProof: "lfj_",
  appPassword: "lfp-",
} as const;

export const ID_PREFIXES = {
  deployment: "dep_",
  device: "dev_",
  space: "spc_",
  project: "prj_",
  appPassword: "apw_",
  passkey: "psk_",
  webSession: "wss_",
  confirmation: "cnf_",
  lock: "lck_",
  prompt: "prm_",
  permissionRequest: "per_",
  elicitationRequest: "eli_",
  turn: "trn_",
  job: "job_",
  run: "run_",
  sessionRequest: "req_",
  wrapper: "wrp_",
  ceremony: "cer_",
  valuesYes: "yes_",
  agentNamespace: "agt_",
  adminTokenRequest: "atr_",
  pushAddress: "psh_",
  dataTransfer: "dtr_",
  serverAdd: "add_",
  joinRequest: "jrq_",
  forward: "fwd_",
  kept: "kep_",
} as const;

/** Path tokens written into synced agent state instead of machine-specific absolute paths. */
export const PATH_TOKENS = {
  space: (spaceId: SpaceId) => `@@LF_SPACE:${spaceId}@@`,
  claudeConfig: "@@LF_CLAUDE_CONFIG@@",
  home: "@@LF_HOME@@",
  tmp: "@@LF_TMP@@",
  escape: "@@LF_ESC@@",
} as const;

export const CLOSE_CODES = {
  normal: 1000,
  going_away: 1001,
  too_big: 1009,
  internal: 1011,
  invalid_message: 4000,
  unsupported_version: 4001,
  unauthorized: 4401,
  forbidden: 4403,
  replaced: 4409,
  rate_limited: 4429,
  server_error: 4500,
  unavailable: 4503,
} as const;
export type CloseCodeName = keyof typeof CLOSE_CODES;

// ---------------------------------------------------------------------------------------------
// Defaults (config.md §9). Kinds: L = fixed limit/timing, S = owner setting default,
// O = laptop override default, P = platform fact. FREE_PLAN_DEFAULTS replaces values on Free.
// ---------------------------------------------------------------------------------------------

export const DEFAULTS = {
  deviceHeartbeatIntervalMs: 10000,
  viewerHeartbeatIntervalMs: 25000,
  offlineAfterMs: 30000,
  duplicateCheckMs: 15000,
  newcomersMax: 8,
  wsCloseGraceMs: 20000,
  presenceCheckIntervalMs: 10000,
  deviceStatusMinIntervalMs: 5000,
  deviceStatusIdleIntervalMs: 300000,
  deviceCountsIntervalMs: 15000,
  deviceReportStaleMs: 90000,
  deviceReportSaveIntervalMs: 60000,
  deviceSeenSaveIntervalMs: 3600000,
  deviceAgentsMax: 16,
  deviceWarningsMaxBytes: 32768,
  machineSpaceIdlePullIntervalMs: 60000,
  machineIdlePullIntervalMs: 300000,
  hardwareTextMaxChars: 64,
  hardwareGpusMax: 16,
  hardwareCardMinBytes: 3221225472,
  hardwareCpusMax: 8192,
  hardwareBytesMax: 1125899906842624,
  hardwareReadTimeoutMs: 60000,
  diskReadTimeoutMs: 5000,
  diskFreeChangeBytes: 1073741824,
  diskFreeChangePercent: 2,
  wsMessageMaxBytes: 1048576,
  wsMaxInFlight: 8,
  ackTimeoutMs: 15000,
  reconnectBaseMs: 1000,
  reconnectFactor: 2,
  reconnectMaxMs: 30000,
  hubGoneAfterMs: 600000,
  reconnectResetAfterMs: 60000,
  viewerSocketsMax: 32,
  viewerMaxSessionSubscriptions: 64,
  sessionsChangedPageMax: 200,
  closeReasonMaxBytes: 123,
  leaseTtlMs: 60000,
  leaseRenewIntervalMs: 20000,
  selfFenceMarginMs: 15000,
  leaseGrantAckTimeoutMs: 10000,
  leaseIdleReleaseMs: 30000,
  giveBackDelaysMs: [0, 0, 5000, 15000, 60000],
  revokeDeadlineMs: 30000,
  sleepFlushBudgetMs: 20000,
  sleepBudgetMarginMs: 500,
  sleepReleaseGraceMs: 3000,
  freezeDetectMs: 5000,
  acpCancelWaitMs: 5000,
  agentExitWaitMs: 5000,
  continuationDetectMs: 5000,
  cutTextMaxBytes: 32768,
  resumeRetryCount: 3,
  resumeRetryDelayMs: 2000,
  pendingPathsMax: 100,
  handoffSyncStallMs: 60000,
  machineStartTimeoutMs: 90000,
  machineStartRetryDelaysMs: [5000, 15000, 45000],
  machineSetupTimeoutMs: 120000,
  idleExitS: 600,
  machineStopTimeoutS: 30,
  flyRestartMaxRetries: 3,
  flyWaitTimeoutS: 60,
  flyActionRateLimitPerS: 1,
  flyVolumeSizeGb: 10,
  flyFreeVolumeMaxGb: 5,
  runnerHealthIntervalMs: 10000,
  claudeInstallTimeoutMs: 300000,
  claudeVersionsKept: 3,
  machineSpaceMaxPercent: 40,
  serverProjectsMaxChars: 8000,
  flyTokenExpiryHours: 8760,
  logMaxBytes: 10485760,
  logFilesKept: 5,
  fileSyncDebounceMs: 2000,
  transcriptSyncDebounceMs: 1000,
  fullRescanIntervalS: 3600,
  hubBackAgainMax: 10,
  watchLimitedRescanS: 120,
  swapLookMs: 10,
  arrivalOrderMaxS: 60,
  massDeleteMinFiles: 50,
  massDeletePercent: 30,
  massDeleteWindowMs: 600000,
  massChangeWindowMs: 600000,
  guardConfirmationTtlDays: 7,
  uploadConcurrency: 4,
  busyFileSyncMs: 60000,
  goneLookMs: 250,
  syncCallGiveUpMs: 120000,
  toolListTimeoutMs: 20000,
  blobSendTries: 3,
  watcherCatchUpMs: 1000,
  unsentNamesWaitMs: 300,
  gitLockRetryMs: 2000,
  gitLockStartSlackMs: 2000,
  gitLockMaxWaitMs: 600000,
  movedLooksMax: 5,
  sessionRecentDays: 14,
  keepSessionsDays: 3650,
  sessionLazyWarnBytes: 524288000,
  sessionBackfillDayBytes: 4294967296,
  sessionBackfillIdleMs: 5000,
  sessionStepBytes: 67108864,
  sessionStepRetryMaxMs: 300000,
  sessionStepSkipMs: 3600000,
  uploadHoldRetryMs: 600000,
  uploadHoldSpreadMs: 60000,
  uploadRefusedRetryMs: 900000,
  syncProblemsMax: 20,
  syncTellIntervalMs: 1000,
  rootLookIntervalMs: 60000,
  trayLookIntervalMs: 300000,
  syncPauseMs: 7200000,
  syncPauseMaxMs: 86400000,
  historyListRows: 20,
  restoreGapMs: 600000,
  configFileMaxBytes: 16777216,
  configDeleteWaitMs: 300000,
  configLostResendHours: 24,
  configCommitsPerHourMax: 30,
  setupKeptDays: 30,
  setupTextMergeMaxBytes: 1048576,
  setupTextMergeMaxLines: 20000,
  setupLastValuesMax: 2,
  setupHeldMs: 86400000,
  setupDevicesMs: 3600000,
  setupAskAgainMs: 60000,
  setupMergeRetriesMax: 3,
  setupOldCopyMs: 60000,
  setupConflictShownMs: 86400000,
  setupWritesTogether: 128,
  restoreAskMs: 30000,
  restoreAskWaitMs: 2000,
  restoreSpeedMs: 30000,
  restoreScreenMs: 1000,
  daemonStartingMs: 5000,
  daemonGoneMs: 30000,
  restoredShownMs: 86400000,
  maxFileBytes: 5368709120,
  chunkMaxBytes: 4194304,
  singleChunkMaxBytes: 1048576,
  workerChunkBytes: 4194304,
  commitMaxChanges: 1000,
  commitMaxAffectedEntries: 10000,
  commitBodyMaxBytes: 8388608,
  commitContentMaxBytes: 1073741824,
  idempotencyTtlMs: 86400000,
  blobMissingQueryMax: 1000,
  blobBatchMaxBytes: 8388608,
  blobBatchMaxCount: 256,
  blobBatchItemMaxBytes: 1048576,
  blobRecheckAfterMs: 259200000,
  downloadRequestMaxS: 3600,
  downloadPartKeepS: 259200,
  uploadAnswerExtraMaxMs: 120000,
  pageMax: 1000,
  historyPageMax: 100,
  historyRetentionDays: 30,
  historyGivePercent: 85,
  historyGiveUntilPercent: 75,
  historyGiveMinDays: 1,
  gcGraceDays: 7,
  blobTouchAfterDays: 3,
  gcIntervalHours: 24,
  gcEarlyPercent: 90,
  gcEarlyIntervalHours: 1,
  gcEarlyStepPercent: 5,
  gcStepBlobs: 20000,
  indexCheckpointIntervalHours: 24,
  maintenanceLookIntervalMs: 1000,
  s3TimeoutMs: 120000,
  pathMaxBytes: 1024,
  segmentMaxBytes: 255,
  deviceNameMaxChars: 32,
  deviceCapabilitiesMax: 64,
  displayNameMaxChars: 64,
  storageBudgetBytes: 9000000000,
  bigFilesPercent: 50,
  storageBudgetOldBytes: 107374182400,
  storageWarnPercent: 80,
  appPasswordDailyUploadBytes: 5368709120,
  webDailyUploadBytes: 10737418240,
  stepUpApproveMaxAgeMs: 900000,
  historyMaxVersionsPerPath: 500,
  sessionEventsMaxBytes: 268435456,
  dataMinBytes: 67108864,
  dataPackMinFiles: 20,
  dataSettleMs: 120000,
  dataBatchBytes: 67108864,
  dataBatchPieces: 4096,
  dataShortLivedMs: 86400000,
  diskReservePercent: 15,
  diskReserveMaxBytes: 10737418240,
  dataPipeOpenMs: 15000,
  dataBackgroundStartMs: 1000,
  dataPipeIdleMs: 60000,
  dataPipeFirstFrameMaxBytes: 1024,
  dataPipeUnprovenMax: 4,
  dataSayMax: 100,
  dataAnswerMs: 10000,
  dataProgressMs: 30000,
  dataPlanEveryMs: 1000,
  dataStandstillMs: 600000,
  dataLookAfterEventMs: 120000,
  dataLookEveryMs: 3600000,
  dataRetryMs: 60000,
  dataRetryMaxMs: 3600000,
  dataResendMinMs: 86400000,
  dataRefusedKeyMs: 86400000,
  dataResultsDayBytes: 1073741824,
  dataAutoOutboundMonthlyBytes: 107374182400,
  dataOutboundKeptPercent: 20,
  dataSpeedWindowMs: 300000,
  dataViewMax: 1000,
  dataVersionMax: 1000000000,
  dataPageMaxChars: 600000,
  dataLogMaxRows: 100,
  dataDeletedMax: 10000,
  dataMovedToMax: 10,
  dataLeftMax: 20,
  dataUseMaxMs: 10000,
  dataSaveAfterMs: 5000,
  dataOutSaveBytes: 4294967296,
  dataEndedMax: 200,
  doShards: 8,
  doPieceMaxBytes: 1048576,
  doRoomBytes: 3500000000,
  doRoomReserveBytes: 500000000,
  blobOverheadBytes: 1100,
  r2GbMonthMicrodollars: 18500,
  doRowsReservePercent: 10,
  doWaitReservePercent: 40,
  doNowReservePercent: 5,
  doDayMarginPercent: 10,
  restsClockSlackMs: 3600000,
  doMoveStepMaxBytes: 16777216,
  doMoveOverlapMs: 3600000,
  doBucketAnswerMs: 15000,
  doKeepPercent: 50,
  doDropRowsPercent: 50,
  doDropStepPercent: 10,
  doMoveListMaxCount: 1000,
  doLeftoverMaxAgeMs: 86400000,
  doSessionVersionsMax: 3,
  fileLockDefaultTtlS: 600,
  fileLockMaxTtlS: 3600,
  locksPerPrincipalMax: 500,
  editingLockTtlS: 120,
  editingLockRefreshS: 60,
  webdavLockTimeoutDefaultS: 600,
  webdavLockTimeoutMaxS: 3600,
  webdavLockInfinityMaxEntries: 1000,
  webdavLockBlockMaxS: 900,
  editorMaxBytes: 2097152,
  downloadPrefetchChunks: 4,
  downloadMaxChunkReads: 45000,
  zipMaxChunkReads: 45000,
  zipMaxEntries: 10000,
  shareMaxFiles: 20,
  shareMaxBytes: 104857600,
  shareHoldMs: 600000,
  webdavPutMaxBytes: 100000000,
  webdavXmlBodyMaxBytes: 65536,
  webdavDeadPropsMax: 32,
  webdavDeadPropValueMaxBytes: 4096,
  webdavDeadPropsTotalMaxBytes: 16384,
  webdavDeadPropsSpaceMaxBytes: 16777216,
  webdavSeenTtlMs: 86400000,
  webdavPropfindMaxEntries: 10000,
  webdavQuotaAvailableBytes: 1099511627776,
  eventPayloadMaxBytes: 262144,
  eventTextPreviewBytes: 65536,
  titleSecretMinBytes: 4,
  ephemeralEventTtlMs: 3600000,
  ephemeralFlushIntervalMs: 100,
  ephemeralBufferMaxEvents: 2000,
  liveOutputMaxBytes: 8192,
  eventsPageMax: 200,
  replayPageMaxBytes: 524288,
  replayMaxEvents: 2000,
  sessionEventRetentionDays: 90,
  promptQueueMax: 20,
  promptMaxBytes: 65536,
  promptDeliveryAckTimeoutMs: 10000,
  setupCodeTtlMs: 600000,
  enrollmentCodeTtlMs: 3600000,
  webauthnChallengeTtlMs: 300000,
  webauthnTimeoutMs: 120000,
  webSessionTtlDays: 7,
  webSessionMaxAgeDays: 30,
  webSessionTouchIntervalMs: 3600000,
  stepUpMaxAgeMs: 300000,
  tokenRotationOverlapMs: 604800000,
  adminTokenTtlMs: 3600000,
  webauthnOpenCeremoniesMax: 1000,
  authFailuresWarnPerWindow: 200,
  appPasswordFailuresMax: 10,
  loginFailuresMax: 20,
  codeFailuresMax: 10,
  rateWindowMs: 900000,
  appPasswordTouchIntervalMs: 3600000,
  cliPollIntervalMs: 2000,
  agentTokenWarnAfterDays: 335,
  agentLoginWaitMs: 900000,
  agentLoginWarnBeforeDays: 10,
  agentAuthCheckIntervalMs: 3600000,
  agentAuthCheckTimeoutMs: 60000,
  enrollmentCodesOpenMax: 5,
  enrollAskIntervalMs: 3000,
  addQuietMs: 1800000,
  machinesMax: 16,
  addListedMs: 604800000,
  agreementWordsMax: 40,
  serverDiskMinMb: 8192,
  serverDiskLowMb: 15360,
  serverMemoryLowMb: 3072,
  serverCheckTimeoutS: 10,
  serverClockOffMaxS: 300,
  serverTextMaxChars: 160,
  dockerStartWaitS: 60,
  dockerAgainS: 2,
  aptWaitS: 900,
  aptAgainS: 5,
  serverJoinWaitS: 30,
  installFollowS: 1,
  installLockTries: 10,
  sudoAgainS: 60,
  addConnectTimeoutMs: 15000,
  addReconnectMax: 3,
  addShareIdleMs: 600000,
  addLookTimeoutMs: 90000,
  addLookAgainMs: 5000,
  addReplyMaxBytes: 65536,
  addLineMaxChars: 1024,
  addErrorsMaxBytes: 4096,
  addSignInSeenMs: 20000,
  addGpuWaitMs: 900000,
  addCallEndMs: 2000,
  joinDoorTtlMs: 600000,
  joinDoorMaxTries: 5,
  joinRequestTtlMs: 600000,
  joinRequestsOpenMax: 3,
  joinNumberDigits: 3,
  joinNumbersMax: 3,
  joinPollMs: 2000,
  joinDiskFreePercent: 15,
  trustListMaxBytes: 262144,
  trustNumberDigits: 6,
  trustClockSlackMs: 300000,
  orderValidMs: 300000,
  yesPageTtlMs: 600000,
  hereWaitsMax: 20,
  reviewLinesMax: 60,
  reviewLineMaxChars: 200,
  reviewAroundLines: 2,
  yesPasswordMinChars: 8,
  yesArgonPasses: 3,
  yesArgonMemoryKib: 65536,
  yesArgonLanes: 4,
  bringBackLookMs: 2000,
  trustRetriesMax: 3,
  trustAnswerMaxBytes: 1_048_576,
  trustAskAgainMs: 3_600_000,
  removePullMaxMs: 30_000,
  stampClockMaxMs: 7_258_118_400_000,
  stampPlaces: 64,
  signAgainWaitMs: 600000,
  stateCompareMax: 5000,
  changeNotesMax: 10000,
  awaitingInputMaxS: 3600,
  turnMaxDurationS: 14400,
  machineDailyRunMaxS: 43200,
  apiSpendDailyMaxUsd: 25,
  runAskMs: 10000,
  runDataFreshMaxMs: 600000,
  runAnswerMs: 45000,
  runSendMaxMs: 60000,
  runFirstLookMs: 10000,
  runSayMs: 2000,
  runHeldLookMs: 5000,
  runsWaitingMax: 8,
  runWaitMaxMs: 86400000,
  runSetupWaitMs: 900000,
  runDataAskMs: 300000,
  runCommandMaxChars: 8000,
  runShellEnvMs: 10000,
  runShellEnvKeepMs: 3600000,
  runResultsAwakeMs: 43200000,
  flushPendingMax: 3,
  dataRelayBatchBytes: 8388608,
  runLookMs: 1000,
  runRetryMaxMs: 30000,
  runNoWayMs: 30000,
  runLaunchMs: 30000,
  runLaunchLeaveMs: 5000,
  runFollowMs: 5000,
  runUnknownLookMs: 600000,
  runResultsSendMs: 60000,
  runResultsMax: 8,
  runResultKeyBytes: 4194304,
  runSmallAskMs: 2000,
  runApartAskMs: 86400000,
  toolFileMaxBytes: 5242880,
  toolFileTries: 5,
  databaseOfCommandHours: 24,
  jobMinMs: 10000,
  jobStopGraceMs: 10000,
  machineJobsStopS: 15,
  jobLastWordsMs: 1200,
  jobSignalWaitMs: 500,
  jobCheckMs: 2000,
  agentCommandMaxMs: 7200000,
  jobOutputMaxBytes: 67108864,
  jobOutputHeadBytes: 1048576,
  jobRecordMaxBytes: 1048576,
  jobsDiskMaxBytes: 2147483648,
  jobKeepDays: 7,
  jobCleanMs: 3600000,
  jobsRunningMax: 64,
  jobProcessesMax: 12288,
  jobMemoryScore: 500,
  jobWorkedMs: 60000,
  jobWorkCpuMs: 1000,
  jobQuietMs: 600000,
  jobMaskMarginBytes: 16384,
  jobMaskMinChars: 8,
  jobToolChars: 10000,
  jobWaitMaxS: 3600,
  jobWaitGatherMs: 60000,
  jobWaitsMax: 3,
  jobProgressMs: 5000,
  jobNoteMax: 5,
  jobNameMaxChars: 60,
  jobResumeMaxPerHour: 3,
  jobResumeMaxAgeMs: 86400000,
  jobScanMs: 1000,
  jobsReportMax: 50,
  jobReportMs: 86400000,
  runnerRestartDelaysMs: [1000, 5000, 15000, 60000],
  runnerCalmMs: 600000,
  runnerLeaveMs: 2000,
  runnerAskMs: 10000,
  runnerToldMs: 1000,
  jobsStopMaxMs: 28000,
  jobReadMaxBytes: 65536,
  jobFindMaxChars: 100,
  jobEndKeepBytes: 65536,
  jobAnswerMs: 10000,
  jobRemoteWaitMs: 20000,
  jobFormsMax: 16,
  jobAsksMax: 8,
  hookFastPathMs: 1000,
  hookPermissionTimeoutS: 3600,
  hookSessionEndBudgetMs: 500,
  hookPromptMs: 8000,
  hookComeBackMs: 6000,
  terminalRestMs: 5000,
  terminalFlushMs: 10000,
  hookAgainMs: 1000,
  terminalWatchMs: 1000,
  conversationKeepBytes: 67108864,
  claudeCodeMinVersion: "2.1.327",
  acpProtocolVersion: 1,
  claudeAgentAcpVersion: "0.118.1",
  setModeWaitMs: 30000,
  agentFollowUpMs: 5000,
  promptSetupWaitMs: 5000,
  trustItemsMax: 256,
  trustNameMaxChars: 64,
  trustNamesShown: 2,
  trustFileMaxBytes: 1048576,
  trustReadMaxBytes: 268435456,
  trustTreeMaxEntries: 100000,
  trustGrantItemsMax: 4096,
  trustListMaxPercent: 1,
  npmMinReleaseAgeDays: 1,
  npmInstallTimeoutMs: 300000,
  npmKillGraceMs: 2000,
  npmRetryHours: [1, 24],
  agentScanMs: 60000,
  ownAgentsMax: 16,
  ownAgentFileMaxBytes: 16384,
  agentProbeTimeoutMs: 30000,
  agentHelloTimeoutMs: 60000,
  agentHelloNoiseMaxBytes: 65536,
  agentHelloMaxBytes: 16777216,
  agentFamilyLookMs: 500,
  agentPackageMinAgeMs: 604800000,
  agentSignInTimeoutMs: 900000,
  agentSignInOpenWaitMs: 2000,
  agentSignInLineMaxBytes: 65536,
  addedAgentsMax: 10,
  deviceAgentModesMax: 16,
  agentStartTimeoutMs: 60000,
  agentSetUpWaitMs: 300000,
  agentChangeTimeoutMs: 300000,
  agentInstallDelaysMs: [60000, 300000, 1800000, 7200000],
  agentSlowMs: 10000,
  agentLineMaxBytes: 33554432,
  agentErrorMaxChars: 300,
  handoverEarlierMax: 16,
  handoverReadMaxMs: 120000,
  handoverSweepMs: 86400000,
  agentDownloadMaxBytes: 1073741824,
  agentUnpackedMaxBytes: 3221225472,
  agentFilesMax: 100000,
  handoverWholeMaxBytes: 131072,
  handoverRecentMaxBytes: 49152,
  handoverPromptsMaxBytes: 16384,
  handoverRecentTurns: 3,
  handoverResultMaxBytes: 2000,
  handoverLineMaxBytes: 300,
  projectsPerSpaceMax: 1000,
  projectListMaxBytes: 1048576,
  keepHereFoldersMax: 200,
  keepHereWaitMs: 10000,
  keepHereAskMs: 15000,
  keepHereAgainMs: 60000,
  keepHereLookMs: 1000,
  trayProjectsMax: 15,
  trayProjectsLookMs: 5000,
  trayProjectsOrderMs: 600000,
  projectFormerRootsMax: 5,
  projectActiveDays: 30,
  gitFileMaxBytes: 4096,
  sealPadBytes: 256,
  valueFileMaxBytes: 65536,
  valueNamesMax: 500,
  valueNameMaxChars: 64,
  valueFilesPerProjectMax: 50,
  valueScanEntriesMax: 50000,
  valueFilesMax: 2000,
  valueCopiesPerRequestMax: 8,
  valuesPassIntervalMs: 30000,
  codexMinVersion: "0.171.0",
  codexOldQuietMs: 3600000,
  codexAcpVersion: "2.16.1",
  codexInstallTimeoutMs: 1200000,
  agentLockWaitMs: 5000,
  agentSandboxCheckMs: 30000,
  agentNamesMaxBytes: 4194304,
  codexTrustMaxBytes: 16777216,
  trustParseMaxBytes: 134217728,
  valuesReadyWaitMs: 10000,
  valuesLookIntervalMs: 15000,
  valuesSearchIntervalMs: 1800000,
  valuesForgetAfterMs: 86400000,
  valuesLockPollMs: 50,
  valueSecretMinBytes: 8,
  valueSecretPlainMinBytes: 16,
  valueSecretLineMinBytes: 24,
  valueHaveFilesMax: 500,
  valuesNewPlaceWaitMs: 3600000,
  ownerPlacesDays: 90,
  ownerPlacesMax: 32,
  ownerPlaceNoteMs: 86400000,
  ownerKeysMax: 0,
  ownerKeyAfterMs: 10000,
  copyChangesMaxBytes: 1048576,
  copyChangesFileMaxBytes: 131072,
  copyChangesFilesMax: 500,
  copyChangesNamesMaxBytes: 16384,
  copyCloneMaxMs: 60000,
  workerRequestBodyMaxBytes: 100000000,
  workerCpuMs: 60000,
  workerSubrequests: 50000,
  workerConcurrentFetches: 6,
  /** No Paid daily quota (config.md §9 "—"). */
  doRowsWrittenPerDay: null,
  /** No Paid daily quota (config.md §9 "—"). */
  doRequestsPerDay: null,
  r2WritesPerKeyPerS: 1,
  r2KeyMaxBytes: 1024,
  doSqlRowMaxBytes: 8388608,
  wsReceiveMaxBytes: 33554432,
  doAutoResponseMaxChars: 2048,
  doTagsPerSocket: 10,
  doAttachmentMaxBytes: 16384,
  windowsWebdavFileMaxBytes: 50000000,
  localProviderPollMs: 1000,
  hostFactsTimeoutMs: 2000,
  powerCommandTimeoutMs: 180000,
  powerReadTimeoutMs: 30000,
  powerKillGraceMs: 2000,
  powerOutputMaxBytes: 1048576,
  powerMessageMaxChars: 300,
  powerSignInsMax: 10,
  hostAnswerMs: 10000,
  hostBusyLoadHundredths: 50,
  hostBusyGpuPercent: 5,
  wakePackets: 3,
  wakePacketGapMs: 1000,
  startKeyCallTimeoutMs: 20000,
  startKeyCheckMs: 86400000,
  startKeyRetryMs: 15000,
  startKeySettleMs: 900000,
  startKeyAzureYears: 1,
  powerOrderTtlMs: 60000,
  powerOrderKeptMs: 86400000,
  powerSaveStallMs: 60000,
  powerOffWaitMs: 300000,
  powerStartMaxMs: 900000,
  powerReadEveryMs: 15000,
  powerProgressMinMs: 2000,
  powerLockRetryMs: 5000,
  powerLeftNamesMax: 20,
  powerProgramsMax: 20,
  powerProgramsEveryMs: 60000,
  powerPlansMax: 100,
  powerTellMs: 2000,
  powerAdoptRetryMs: 3600000,
  startKeyTapMs: 600000,
  startKeyRenewMs: 2592000000,
  hostPieceTimeoutS: 900,
  hostPieceOutputMaxBytes: 65536,
  hostPieceDockerTimeoutS: 120,
  hostPiecesMax: 100,
  jsonBodyMaxBytes: 1048576,
  sheetInputMaxBytes: 20971520,
  sheetDecompressedMaxBytes: 209715200,
  sheetZipEntriesMax: 10000,
  sheetParseTimeoutMs: 20000,
  sheetRowsMax: 2000,
  sheetColumnsMax: 200,
  modeChangeWaitMs: 15000,
  modeKeptWaitMs: 3000,
  ownerYesAheadMaxMs: 86400000,
  webLastLookMaxBytes: 204800,
  webLastLookMaxAgeMs: 604800000,
  webLastLookSessionsMax: 60,
  leaveSendMaxBytes: 60000,
  leaveWaitMs: 1000,
  webLastLookWriteAfterMs: 2000,
  webRecordsWaitMs: 30000,
  webShellFallbackMs: 300,
  webSlowAfterMs: 2000,
  webOfflineAfterMs: 8000,
  webUndoMs: 10000,
  webSentLostAfterMs: 6000,
  webStartReadFirstMs: 700,
  webStartReadEveryMs: 1500,
  webStartReadLongAfter: 30,
  webStartReadLongMs: 5000,
  webPhotoMaxEdgePx: 2576,
  webRequestTimeoutMs: 15000,
  webTapWaitMinMs: 500,
  webTapRefusedMax: 4,
  webTapSmallMaxBytes: 8000,
  webTapLookPagesMax: 5,
  webMachineFilesMax: 5,
  webRefusedShowAfterMs: 3600000,
  webdavXmlDepthMax: 64,
  webdavIfConditionsMax: 64,
  controlBodyMaxBytes: 16777216,
  wrapperBringBackPollMs: 1000,
  wrapperBringBackWaitMs: 120000,
  setupRouterHealthWaitMs: 300000,
  setupNewAddressMs: 15000,
  setupRouterHealthAskMs: 5000,
  setupHttpAttempts: 5,
  setupHttpTimeoutMs: 60000,
  setupArchiveMaxBytes: 209715200,
  setupFlyAppNameAttempts: 5,
  setupFlyLoginTimeoutMs: 600000,
  setupFlyOrgTokenHours: 24,
  setupOwnMachineOnlineMs: 120000,
  setupLookMs: 2000,
  setupLookSessions: 500,
  setupLookHeadBytes: 65536,
  setupNamesShown: 4,
  setupRoomCheckMs: 300000,
  setupNamesWaitMs: 1000,
  setupKeepListMax: 40,
  setupSignOutTimeoutMs: 10000,
  setupR2PollMs: 5000,
  setupR2WaitMs: 1200000,
  setupCodesMax: 3,
  setupLookAtOnce: 16,
  setupHelpAfterMs: 8000,
  wranglerVersion: "4.175.0",
  setupToolTimeoutMs: 900000,
  setupLinkHoldMs: 300,
  setupHelloWaitMs: 20_000,
  setupWorkersAtOnce: 8,
  setupUploadAttempts: 2,
  setupNpmThreads: 16,
  setupUploadMs: 300000,
  setupProgramStopMs: 2000,
  setupSameSignalMs: 500,
  setupUserManagerMs: 5000,
  setupWindowsAskMs: 10_000,
  setupProgramsEndMs: 15_000,
  setupLinkOpenerMs: 3000,
  setupInotifyWatches: 524288,
  notifyDelayMs: 6000,
  notifyTouchedMs: 120000,
  notifyLongReplyMs: 300000,
  notifySleepAfterMs: 60000,
  viewerScreenIntervalMs: 30000,
  ownerCheckIntervalMs: 15000,
  pushTtlS: 86400,
  pushTokenTtlS: 43200,
  pushTokenRenewBeforeS: 3600,
  pushTimeoutMs: 10000,
  pushRetryDelaysMs: [10000, 60000, 300000],
  pushSendsPerRun: 40,
  pushPadBytes: 1024,
  pushNameMaxChars: 40,
  pushAddressesMax: 20,
  pushAddressIdleDays: 90,
  pushSeenIntervalMs: 86400000,
  pushEndpointMaxChars: 2048,
  gpuDriverBranches: [580, 620],
  gpuPciIdMin: 7680,
  gpuFabricMinCount: 8,
  gpuToolkitVersion: "1.20.3-1",
  gpuDiskMinMb: 2048,
  gpuBootDiskMinMb: 300,
  gpuAptLockWaitS: 1800,
  gpuQueryTimeoutS: 60,
  gpuDockerWaitS: 60,
  gpuCheckTimeoutS: 120,
  gpuCheckBytes: 16777216,
  gpuNewServerMaxS: 3600,
  gpuTextMaxChars: 160,
  gpuLineMaxChars: 700,
  gpuUnitMinGapMs: 3600000,
  gpuQuietEveryS: 10,
  gpuLookAgainTimeoutS: 5,
  gpuLateMaxS: 600,
  gpuTriesMax: 2,
  gpuSharedMemoryPercent: 50,
  gpuStatusIntervalMs: 300000,
  gpuStateMaxBytes: 4096,
  windowsSuspendNoticeMs: 2000,
  windowsStandbyNoticeMs: 3500,
  windowsLidSuspendWaitMs: 10000,
  windowsShutdownBudgetMs: 5000,
  windowsWatchBufferBytes: 65536,
  windowsPathWarnChars: 260,
  windowsReplaceRetryMs: 10,
  windowsReplaceWaitMs: 2000,
  windowsSettingNoticeMs: 1000,
  windowsTaskWaitMs: 5000,
  windowsTaskbarWaitMs: 10000,
  wrapperResizePollMs: 250,
  daemonLockRetryMs: 2000,
  supervisorRestartMinMs: 1000,
  supervisorRestartMaxMs: 60000,
  portScanIntervalMs: 3000,
  portGoneAfterMs: 10000,
  portsListMax: 64,
  portReportsMax: 6,
  portReportWindowMs: 300000,
  portSystemFirst: 32768,
  portLabelTimeoutMs: 5000,
  portLabelTries: 3,
  portLabelAnswerMaxBytes: 1048576,
  forwardsMax: 32,
  forwardIdleCloseHours: 24,
  forwardFirstBytesWaitMs: 50,
  forwardRequestHeadMaxBytes: 65536,
  forwardAnswerLingerMs: 1000,
  forwardAcceptRetryMs: 100,
  forwardPortCheckMs: 2000,
  portProcessStopMs: 2000,
  forwardDaySharePercent: 60,
  dayCountSaveMs: 300000,
  tunnelStreamsMax: 256,
  tunnelStreamBufferBytes: 524288,
  tunnelBufferBytes: 33554432,
  tunnelPieceBytes: 65536,
  tunnelGoneCheckMs: 15000,
  tunnelMessageMaxBytes: 262144,
  tunnelGatherMs: 1,
  tunnelMessageGapMs: 10,
  tunnelMessagesPerSecondMax: 400,
  tunnelPingIntervalMs: 20000,
  tunnelDialTimeoutMs: 5000,
  copyGitMinVersion: "2.38.0",
  copyNameMaxChars: 40,
  copyIncludeFileMaxBytes: 1048576,
  copyCommitFileMaxBytes: 104857600,
  copyPortBase: 20000,
  copyPortBlockSize: 10,
  copyScriptTimeoutMs: 3600000,
  copyMergeRoundsMax: 3,
  copySavedDays: 30,
  copyLogLinesShown: 40,
} as const;
export type DefaultName = keyof typeof DEFAULTS;

/** The rows `project` of config.md §9. Only a machine uses them, so they stay out of `DEFAULTS`, which the web app loads whole. */
export const PROJECT_DEFAULTS = {
  projectReadyWaitMs: 300000,
  projectReadyShowMs: 1000,
  projectReadyPollMs: 200,
  projectLooksMax: 3,
  projectRetryMaxMs: 86400000,
  projectJobsMax: 2,
  projectJobMemoryBytes: 2147483648,
  projectOomScoreAdj: 500,
  projectUnitsMax: 8,
  projectServicesMax: 8,
  projectFolderDepth: 2,
  projectFolderEntriesMax: 10000,
  projectFileReadMaxBytes: 2097152,
  projectLockReadMaxBytes: 67108864,
  projectYamlLineMaxBytes: 16384,
  projectAskedMaxBytes: 256,
  projectNamesMax: 100,
  projectNamesShownMax: 10,
  projectNameLookupsMax: 2000,
  projectComposeServicesMax: 500,
  projectRequirementsMax: 32,
  projectToolLimitMs: 600000,
  projectPackagesLimitMs: 1800000,
  projectSetupLimitMs: 1800000,
  projectSetupTriesMax: 3,
  projectAskLimitMs: 60000,
  projectAnswerMaxBytes: 16777216,
  projectCleanLimitMs: 600000,
  projectKillGraceMs: 2000,
  projectWordsMax: 300,
  projectTailBytes: 65536,
  projectIdleMs: 180000,
  projectIdleCpuMs: 50,
  projectRoomCheckMs: 1000,
  projectToolRoomBytes: 1073741824,
  projectPackagesRoomBytes: 1073741824,
  projectServiceRoomBytes: 268435456,
  projectArchiveMaxBytes: 536870912,
  projectArchiveUnpackedBytes: 2147483648,
  projectVersionsMaxBytes: 33554432,
  projectFetchIdleMs: 30000,
  projectFetchTries: 4,
  projectServiceStartMs: 60000,
  projectServiceAskMs: 5000,
  projectServicesStopMs: 5000,
  postgresSharedBuffers: "32MB",
  redisDatabaseMax: 9999,
  projectPython: "3.13",
  projectPythonOldest: "3.10",
  projectPnpm: "10.34.10",
  projectPnpmLock6: "8.15.9",
  projectPnpmLock5: "7.33.5",
  projectYarnClassic: "1.22.22",
  projectYarn: "4.19.0",
  projectYarnLock4: "3.0.2",
  projectYarnLock5: "3.1.1",
  projectYarnLock6: "3.8.7",
  projectYarnLock8: "4.13.0",
  projectYarnLock9: "4.14.1",
  projectBun: "1.5.0",
  projectPoetry: "2.5.3",
  projectPoetryLock1: "1.8.5",
  projectPackaging: "26.3",
  projectSetuptools: "82.0.0",
  projectPipenv: "2024.4.1",
  gitAuthorMaxBytes: 256,
  // Projects that a new computer gets ready (DECISIONS.md §90; environment.md §11).
  projectUv: "0.14.0",
  computerProjectDays: 14,
  computerListMs: 300_000,
  computerLookMs: 10_000,
  computerInstallQuietMs: 60_000,
  computerListNamesMax: 500,
  computerRecordsMax: 200,
  computerInstallRoomPercent: 150,
  computerInstallsMax: 2,
  computerInstallsCpus: 8,
  computerInstallsMemory: 16_000_000_000,
  computerCopyFileMaxBytes: 52_428_800,
  homebrewInstallTimeoutMs: 1_800_000,
  homebrewIdleMs: 600_000,
  // The databases of a project on a new computer (DECISIONS.md §117; environment.md §11.7).
  databaseFilesMax: 4,
  databaseReadMs: 5_000,
  databaseReadTries: 3,
  databaseRoomBytes: 2_500_000_000,
} as const;

export const FREE_PLAN_DEFAULTS = {
  blobMissingQueryMax: 900,
  downloadMaxChunkReads: 900,
  zipMaxChunkReads: 900,
  webdavPutMaxBytes: 8388608,
  workerCpuMs: 10,
  workerSubrequests: 1000,
  doRowsWrittenPerDay: 100000,
  doRequestsPerDay: 100000,
} as const satisfies Partial<Record<DefaultName, number>>;

/** Value of a default under a plan. */
export function defaultFor<K extends DefaultName>(name: K, plan: Plan): (typeof DEFAULTS)[K] | number {
  if (plan === "free" && name in FREE_PLAN_DEFAULTS) {
    return FREE_PLAN_DEFAULTS[name as keyof typeof FREE_PLAN_DEFAULTS];
  }
  return DEFAULTS[name];
}

/** Effective plan caps as reported in `GET /v1/status` and `welcome` (config.md §9). */
export function capsFor(plan: Plan): Caps {
  const free = plan === "free";
  return {
    plan,
    webdavPutMaxBytes: free ? FREE_PLAN_DEFAULTS.webdavPutMaxBytes : DEFAULTS.webdavPutMaxBytes,
    downloadMaxChunkReads: free ? FREE_PLAN_DEFAULTS.downloadMaxChunkReads : DEFAULTS.downloadMaxChunkReads,
    zipMaxChunkReads: free ? FREE_PLAN_DEFAULTS.zipMaxChunkReads : DEFAULTS.zipMaxChunkReads,
    blobBatchMaxCount: DEFAULTS.blobBatchMaxCount,
    blobMissingQueryMax: free ? FREE_PLAN_DEFAULTS.blobMissingQueryMax : DEFAULTS.blobMissingQueryMax,
    workerCpuMs: free ? FREE_PLAN_DEFAULTS.workerCpuMs : DEFAULTS.workerCpuMs,
  };
}

// ---------------------------------------------------------------------------------------------
// Errors and warnings (files-api.md §3.2, stream.md §11, modes.md §3)
// ---------------------------------------------------------------------------------------------

export interface ErrorCodeInfo {
  /** HTTP status; null for codes only used in WebSocket `error` frames or session/status fields. */
  readonly status: number | null;
  readonly retryable: boolean;
}

export const ERROR_CODES = {
  bad_request: { status: 400, retryable: false },
  upgrade_required: { status: 426, retryable: false },
  invalid_path: { status: 400, retryable: false },
  unsupported_version: { status: 400, retryable: false },
  unauthorized: { status: 401, retryable: false },
  code_invalid: { status: 401, retryable: false },
  forbidden: { status: 403, retryable: false },
  origin_mismatch: { status: 403, retryable: false },
  csrf_required: { status: 403, retryable: false },
  space_not_allowed: { status: 403, retryable: false },
  read_only: { status: 403, retryable: false },
  too_many_entries: { status: 403, retryable: false },
  protected_path: { status: 403, retryable: false },
  step_up_required: { status: 403, retryable: false },
  bootstrap_disabled: { status: 403, retryable: false },
  not_found: { status: 404, retryable: false },
  session_not_found: { status: 404, retryable: false },
  method_not_allowed: { status: 405, retryable: false },
  conflict: { status: 409, retryable: false },
  stale_epoch: { status: 409, retryable: false },
  lease_held: { status: 409, retryable: true },
  /** Only from a router older than D-451. */
  mode_forbids: { status: 409, retryable: false },
  mass_delete_guard: { status: 409, retryable: false },
  case_conflict: { status: 409, retryable: false },
  dir_not_empty: { status: 409, retryable: false },
  parent_missing: { status: 409, retryable: false },
  parent_not_dir: { status: 409, retryable: false },
  not_git_authority: { status: 409, retryable: false },
  input_closed: { status: 409, retryable: false },
  already_exists: { status: 409, retryable: false },
  already_bootstrapped: { status: 409, retryable: false },
  already_resolved: { status: 409, retryable: false },
  invalid_state: { status: 409, retryable: false },
  open_in_terminal: { status: 409, retryable: false },
  folder_moved: { status: 409, retryable: false },
  queue_full: { status: 409, retryable: false },
  start_key_unavailable: { status: 409, retryable: false },
  laptop_not_present: { status: 409, retryable: true },
  machine_unavailable: { status: 409, retryable: true },
  state_unavailable: { status: 409, retryable: true },
  machine_not_configured: { status: 409, retryable: false },
  machine_always_on: { status: 409, retryable: false },
  machine_busy: { status: 409, retryable: true },
  would_erase: { status: 409, retryable: false },
  machine_lease_conflict: { status: 409, retryable: true },
  feed_expired: { status: 410, retryable: false },
  events_purged: { status: 410, retryable: false },
  expired: { status: 410, retryable: false },
  precondition_failed: { status: 412, retryable: false },
  too_large: { status: 413, retryable: false },
  zip_too_large: { status: 413, retryable: false },
  unsupported_media_type: { status: 415, retryable: false },
  range_not_satisfiable: { status: 416, retryable: false },
  invalid_request: { status: 422, retryable: false },
  idempotency_mismatch: { status: 422, retryable: false },
  idempotency_expired: { status: 422, retryable: false },
  digest_mismatch: { status: 422, retryable: false },
  never_synced_path: { status: 422, retryable: false },
  invalid_agent_path: { status: 422, retryable: false },
  start_key_refused: { status: 422, retryable: false },
  locked: { status: 423, retryable: true },
  rate_limited: { status: 429, retryable: true },
  upload_budget_exceeded: { status: 429, retryable: false },
  internal: { status: 500, retryable: true },
  blob_missing: { status: 500, retryable: false },
  not_supported: { status: 501, retryable: false },
  provider_error: { status: 502, retryable: true },
  provider_auth_failed: { status: 502, retryable: false },
  machine_not_found: { status: 502, retryable: false },
  machine_crashed: { status: 502, retryable: true },
  unavailable: { status: 503, retryable: true },
  platform_quota_exceeded: { status: 503, retryable: true },
  provider_unavailable: { status: 503, retryable: true },
  provider_rate_limited: { status: 503, retryable: true },
  machine_insufficient_capacity: { status: 503, retryable: true },
  machine_start_timeout: { status: 504, retryable: true },
  insufficient_storage: { status: 507, retryable: false },
  resume_failed: { status: null, retryable: false },
  sync_timeout: { status: null, retryable: false },
  agent_start_failed: { status: null, retryable: false },
  agent_crashed: { status: null, retryable: false },
  install_failed: { status: null, retryable: false },
  create_failed: { status: null, retryable: false },
  agent_auth_missing: { status: null, retryable: false },
  agent_auth_failed: { status: null, retryable: false },
  mode_not_allowed: { status: null, retryable: false },
  trust_required: { status: null, retryable: false },
  agent_not_available: { status: 409, retryable: false },
  agent_not_signed_in: { status: 409, retryable: false },
  agent_install_failed: { status: null, retryable: false },
  invalid_message: { status: null, retryable: false },
  not_lease_holder: { status: null, retryable: false },
  replay_too_large: { status: null, retryable: false },
  unknown_request: { status: null, retryable: false },
} as const satisfies Record<string, ErrorCodeInfo>;
export type ErrorCode = keyof typeof ERROR_CODES;

export const WARNING_CODES = [
  "invalid_name",
  "git_locked",
  "settings_contains_secret",
  "session_large",
  "config_files_skipped",
  "duplicate_instance",
  "hooks_disabled",
  "claude_version_skew",
  "agent_token_expiring",
  "agent_login_expiring",
  "api_key_billing",
  "free_plan_quota",
  "bic_blocked",
  "multiple_credentials",
  "mirror_unavailable",
  "tool_install_failed",
  "machine_setup_failed",
  "trees_not_persistent",
  "machine_setup_slow",
  "lease_lost_edits",
  "delete_kept",
  "conflict_branch",
  "agent_auth_failed",
  "protected_change_pending",
  "project_file_contains_secret",
  "security_event",
  "unsafe_path",
  "gitdir_outside_space",
  "auth_failures_high",
  "app_password_exposed",
  "storage_over_budget",
  "cleanup_failing",
  "start_key_failed",
  "projects_too_many",
  "values_not_written",
  "setup_held",
  "setup_conflict",
  "stays_on_server",
  "change_not_used",
] as const;
export type WarningCode = (typeof WARNING_CODES)[number];

/**
 * Why a change is not on a device: `details.rule` of `unsafe_path` (files-api.md §3.2). Not in the list: a rule of a name that the
 * path breaks (§2.2), and no rule at all, for a path under a link.
 */
export const UNSAFE_PATH_RULES = [
  "name_collision",
  "kept_local",
  "link",
  "file_in_the_way",
  "disk_refused",
  "no_permission",
  "blob_missing",
  "git_locked",
  "write_failed",
  "not_syncable",
  "newer_elsewhere",
  "big_files_closed",
  "refused_folder",
  "in_use",
  "half",
  "only_git",
  "computers_only",
  "symlink_unsupported",
  "windows_char",
  "windows_reserved",
  "windows_trailing",
  "windows_short_name",
  "disk_full",
] as const;
export type UnsafePathRule = (typeof UNSAFE_PATH_RULES)[number];

// ---------------------------------------------------------------------------------------------
// common.json
// ---------------------------------------------------------------------------------------------

/** Lowercase Crockford ULID, 26 chars. */
export type Ulid = string;
export type DeploymentId = string;
export type DeviceId = string;
export type SpaceId = string;
/** Made by the router and never changed (state.md §17.2). */
export type ProjectId = string;
export type AppPasswordId = string;
export type PasskeyId = string;
export type WebSessionId = string;
export type ConfirmationId = string;
export type LockId = string;
export type PromptId = string;
export type PermissionRequestId = string;
export type ElicitationRequestId = string;
export type TurnId = string;
export type SessionRequestId = string;
export type WrapperId = string;
export type CeremonyId = string;
export type AddId = string;
export type ForwardId = string;
export type KeptId = string;
/** 1–65535 */
export type Port = number;
/** `spc_<ulid>` or `agt_<agent kind>`. */
export type NamespaceId = string;
export type AgentKind = string;
/** The agent's own session id (Claude Code: a UUID). */
export type SessionId = string;
/** `dev_`/`apw_`/`wss_` id, or `router`. */
export type WriterId = string;
export type DeviceOrRouterId = string;
export type Sha256 = string;
export type Crc32 = string;
/** Quoted content id: `"<contentId>"`. */
export type Etag = string;
export type TimestampMs = number;
export type Seq = number;
export type Epoch = number;
export type Bytes = number;
export type Count = number;
export type IdempotencyKey = string;
export type Semver = string;
/** Relative path (state.md §5): NFC, `/`-separated, no `.`/`..` segments, ≤ 1024 bytes. */
export type RelPath = string;
/** RelPath or "" (the root). */
export type RelPathOrRoot = string;
/** Absolute path on the device: `/…`, or on Windows `C:\…` (D-420). */
export type AbsPath = string;
export type DeviceName = string;
export type DisplayName = string;
export type DeviceKind = "laptop" | "machine";
export type Os = "darwin" | "linux" | "windows";
export type Arch = "arm64" | "amd64";
export type EmptyObject = Record<string, never>;
export type JsonObject = { [key: string]: unknown };

export interface ErrorBody {
  code: ErrorCode;
  message: string;
  retryable: boolean;
  retryAfterMs?: number;
  details?: JsonObject;
}
export interface ErrorResponse {
  error: ErrorBody;
}
export type PrincipalKind = "device" | "admin" | "web_session" | "app_password" | "router";
export interface Principal {
  kind: PrincipalKind;
  id: string;
  name: string;
}
export interface PrincipalRef {
  kind: PrincipalKind;
  id: string;
}
export interface Warning {
  code: WarningCode;
  message: string;
  details: JsonObject | null;
  deviceId: DeviceId | null;
}

// ---------------------------------------------------------------------------------------------
// ACP (vendored schema-v1.39.0). Only the fields Lunafold reads are typed.
// ---------------------------------------------------------------------------------------------

export type AcpMeta = JsonObject | null;
export interface AcpTextContent {
  type: "text";
  text: string;
  annotations?: unknown;
  _meta?: AcpMeta;
}
export interface AcpImageContent {
  type: "image";
  data: string;
  mimeType: string;
  uri?: string | null;
  annotations?: unknown;
  _meta?: AcpMeta;
}
export interface AcpAudioContent {
  type: "audio";
  data: string;
  mimeType: string;
  annotations?: unknown;
  _meta?: AcpMeta;
}
export interface AcpResourceLink {
  type: "resource_link";
  uri: string;
  name: string;
  [key: string]: unknown;
}
export interface AcpEmbeddedResource {
  type: "resource";
  resource: JsonObject;
  [key: string]: unknown;
}
export type AcpContentBlock = AcpTextContent | AcpImageContent | AcpAudioContent | AcpResourceLink | AcpEmbeddedResource;

export type AcpSessionUpdateKind =
  | "user_message_chunk"
  | "agent_message_chunk"
  | "agent_thought_chunk"
  | "tool_call"
  | "tool_call_update"
  | "plan"
  | "plan_update"
  | "plan_removed"
  | "available_commands_update"
  | "current_mode_update"
  | "config_option_update"
  | "session_info_update"
  | "usage_update"
  | "notice"
  | "compaction_update"
  | "compaction_summary_chunk"
  | "subagent_update"
  | "session_message"
  | "session_message_chunk";
export interface AcpSessionUpdate {
  sessionUpdate: AcpSessionUpdateKind;
  [key: string]: unknown;
}
export type AcpToolKind = "read" | "edit" | "delete" | "move" | "search" | "execute" | "think" | "fetch" | "switch_mode" | "other";
export type AcpToolCallStatus = "pending" | "in_progress" | "completed" | "failed";
export interface AcpToolCallUpdate {
  toolCallId: string;
  title?: string | null;
  kind?: AcpToolKind | null;
  status?: AcpToolCallStatus | null;
  content?: unknown[] | null;
  locations?: unknown[] | null;
  rawInput?: unknown;
  rawOutput?: unknown;
  [key: string]: unknown;
}
export type AcpPermissionOptionKind = "allow_once" | "allow_always" | "reject_once" | "reject_always";
export interface AcpPermissionOption {
  optionId: string;
  name: string;
  kind: AcpPermissionOptionKind;
  _meta?: AcpMeta;
}
export type AcpRequestPermissionOutcome = { outcome: "cancelled" } | { outcome: "selected"; optionId: string; _meta?: AcpMeta };
export type AcpCreateElicitationResponse =
  | { action: "accept"; content?: JsonObject | null; _meta?: AcpMeta }
  | { action: "decline"; _meta?: AcpMeta }
  | { action: "cancel"; _meta?: AcpMeta };
export interface AcpElicitationSchema {
  type?: "object";
  properties?: { [name: string]: JsonObject };
  required?: string[] | null;
  _meta?: AcpMeta;
}
export interface AcpSessionMode {
  id: string;
  name: string;
  description?: string | null;
  _meta?: AcpMeta;
}
export interface AcpSessionModeState {
  currentModeId: string;
  availableModes: AcpSessionMode[];
  _meta?: AcpMeta;
}
export interface AcpAvailableCommand {
  name: string;
  description: string;
  input?: unknown;
  _meta?: AcpMeta;
}
export interface AcpSessionConfigOption {
  id: string;
  name: string;
  type: string;
  [key: string]: unknown;
}
export type AcpStopReason = "end_turn" | "max_tokens" | "max_turn_requests" | "refusal" | "cancelled";

// ---------------------------------------------------------------------------------------------
// state.json
// ---------------------------------------------------------------------------------------------

export interface Chunk {
  sha256: Sha256;
  size: number;
}
export type EntryKind = "file" | "dir" | "symlink";
export interface ConflictOf {
  path: RelPath;
  deviceName: string;
  at: TimestampMs;
}
export interface Entry {
  path: RelPathOrRoot;
  kind: EntryKind;
  version: Seq;
  size: Bytes;
  mtimeMs: number;
  exec: boolean;
  /** Files only; present in the index, the change feed and single-entry reads. */
  chunks?: Chunk[];
  /** Files only. */
  crc32?: Crc32;
  /** Files and symlinks. */
  contentId?: Sha256;
  /** Null for directories. */
  etag: Etag | null;
  /** Symlinks only. */
  target?: string;
  deviceId: WriterId;
  deviceName: string;
  committedAt: TimestampMs;
  conflictOf: ConflictOf | null;
  /**
   * Only in the router's answers: the file is a big file by now (data-moves.md §4.5), and this entry stays as it was for
   * devices that do not know those. A device with the capability `data` leaves it alone.
   */
  data?: true;
  /** Beside `data`, only while the way for big files is asleep at the router (data-moves.md §2.1): the machine that has the newer version. */
  dataOn?: string;
  /** Only in the router's answers: a big file had this path, and ended as this version, with this entry or before it (data-moves.md §4.5). */
  wasData?: number;
  /** A laptop committed this never-synced-list path under its per-space override (state.md §10.3). */
  neverSyncOverride?: true;
  /** The result of a command that was asked for by its name: a device writes it although git ignores the path (state.md §10.5). */
  result?: true;
  /** Only with `result`: its command was cut off soon after it wrote it, so it can be half of a file. A device keeps the one before. */
  cut?: true;
  /** This SQLite database went up with its -wal, in one commit and with one stamp: neither lands without the other (state.md §18.11). */
  wal?: true;
  /** Whose bytes these are, when the writer only renamed, copied or touched the file (state.md §4.1). */
  bytesFrom?: WriterId;
  /** What the machine that wrote it signed (state.md §18), as it came. Absent: nothing did. */
  signed?: ChangeSigned;
}
/** Entry whose `chunks` is always present for files. */
export type EntryWithChunks = Entry;
export type Base = { version: number } | { etag: Etag } | { absent: true } | { any: true };
export interface ClientGuard {
  reason: "batch_threshold";
}
export type OnConflict = "fail" | "conflict_copy";
export interface CommitOptions {
  autoParents?: boolean;
  force?: boolean;
  lockTokens?: LockToken[];
  clientGuard?: ClientGuard | null;
  onConflict?: OnConflict;
  /** Web session with a fresh step-up only: allow protected-path changes (state.md §10.4). */
  allowProtected?: true;
}
export interface PutChange {
  op: "put";
  path: RelPath;
  base: Base;
  kind: "file" | "symlink";
  size: Bytes;
  chunks?: Chunk[];
  crc32?: Crc32;
  contentId: Sha256;
  exec?: boolean;
  mtimeMs: number;
  target?: string;
  conflictOf?: ConflictOf;
  /** It was a big file until now, at this version, and is an ordinary one with this commit (data-moves.md §4.5). */
  fromData?: number;
  /** Laptops only (state.md §10.3). */
  neverSyncOverride?: true;
  /** Devices only: the result of a command that was asked for by its name (state.md §10.5). */
  result?: true;
  /** Only with `result`: it can be half of a file. */
  cut?: true;
  /** This SQLite database goes up with its -wal in this commit (state.md §18.11). */
  wal?: true;
  /** The other writer whose bytes these are, when this device only renamed, copied or touched the file (state.md §4.1). */
  bytesFrom?: WriterId;
  /** This device's signature over the change (state.md §18.1). */
  signed?: ChangeSigned;
}
export interface MkdirChange {
  op: "mkdir";
  path: RelPath;
  base: Base;
  mtimeMs: number;
  /** A big file was here until now, at this version, and the folder takes its place (data-moves.md §4.5). */
  fromData?: number;
  /** The path this folder had before it was renamed or moved: devices, and a WebDAV MOVE in parts (state.md §4.1). */
  movedFrom?: RelPath;
  /** The version of its entry there, as the device knew it: when another one is there by now, `movedFrom` does not count. */
  movedFromVersion?: Seq;
  /** With `movedFrom`: the namespace seq the device had applied. A folder in this one that another writer wrote after it did not move. */
  seenSeq?: Seq;
  /** As in a put. */
  signed?: ChangeSigned;
}
export interface DeleteChange {
  op: "delete";
  path: RelPath;
  base: Base;
  recursive?: boolean;
  /** With `recursive: true`: the namespace seq the writer had applied; entries written after it stay (state.md §4.1). */
  seenSeq?: Seq;
  /** As in a put. */
  signed?: ChangeSigned;
}
export interface MoveChange {
  op: "move";
  from: RelPath;
  to: RelPath;
  base: Base;
  toBase?: Base;
  mtimeMs?: number;
}
export interface CopyChange {
  op: "copy";
  from: RelPath;
  to: RelPath;
  base?: Base;
  toBase?: Base;
}
/** The entry, or the delete, that is there gets another signature and stays as it is (state.md §18.8). */
export interface SignAgainChange {
  op: "sign";
  path: RelPath;
  base: Base;
  signed: ChangeSigned;
}
export type Change = PutChange | MkdirChange | DeleteChange | MoveChange | CopyChange;
export interface CommitRequest {
  idempotencyKey: IdempotencyKey;
  /** A computer may send a SignAgainChange as well: the hub looks at those first (state.md §18.8). */
  changes: Change[];
  /** sessionId → epoch, for writes into an agent namespace (fencing). */
  epochs?: { [sessionId: string]: number };
  /** sessionId → the stored version of its transcript this copy goes on from, 0: none (state.md §13.4). */
  seen?: { [sessionId: string]: number };
  options?: CommitOptions;
  message?: string;
}
export type CommitOp = "put" | "mkdir" | "delete" | "move" | "copy";
export interface CommitResultItem {
  op: CommitOp;
  path: RelPath;
  entry: Entry | null;
  previous: Entry | null;
  affected: Count;
  /** A recursive delete with `seenSeq` only, when it left entries in place (state.md §4.3). */
  kept?: KeptEntries;
}
/** The entries a recursive delete left because they were written after its `seenSeq`: how many, and the first 20 paths. */
export interface KeptEntries {
  count: Count;
  paths: RelPath[];
}
export interface ConflictCopy {
  requestedPath: RelPath;
  path: RelPath;
}
export interface CommitResult {
  seq: number;
  committedAt: TimestampMs;
  results: CommitResultItem[];
  conflictCopy: ConflictCopy | null;
}
export interface ChangeItem {
  path: RelPath;
  op: "put" | "mkdir" | "delete";
  entry: EntryWithChunks | null;
  movedFrom: RelPath | null;
  /** Of a delete: as `wasData` of an entry. The big file ended before it. */
  wasData?: number;
  /** Of a delete: an entry has its own (state.md §18.6). */
  signed?: ChangeSigned;
}
export interface ChangeRecord {
  seq: number;
  committedAt: TimestampMs;
  deviceId: WriterId;
  deviceName: string;
  message: string | null;
  items: ChangeItem[];
}
export interface ChangesPage {
  head: Seq;
  changes: ChangeRecord[];
  nextSince: Seq;
  hasMore: boolean;
  /** Only for a server: the folders of this space that are kept on one computer. Nothing at or below them is in the answer (keep-here.md §5). */
  kept?: RelPath[];
}
export type HistoryOp = "put" | "mkdir" | "delete" | "move_in" | "move_out" | "copy_in" | "restore";
export interface HistoryVersion {
  seq: number;
  op: HistoryOp;
  entry: Entry | null;
  deviceId: WriterId;
  deviceName: string;
  committedAt: TimestampMs;
  message: string | null;
  /** Of a delete: an entry has its own. */
  signed?: ChangeSigned;
}
export interface HistoryPage {
  versions: HistoryVersion[];
  nextBeforeSeq: number | null;
}
export interface RestoreRequest {
  idempotencyKey: IdempotencyKey;
  path: RelPath;
  seq: number;
  to?: RelPath;
  recursive?: boolean;
  base?: Base;
}
export interface DeletedItem {
  path: RelPath;
  deletedSeq: number;
  deletedAt: TimestampMs;
  deviceName: string;
  lastEntry: Entry;
  /** The delete's. */
  signed?: ChangeSigned;
}
export interface DeletedPage {
  items: DeletedItem[];
  nextCursor: string | null;
}
/** `urn:uuid:<uuid v4, lowercase>` */
export type LockToken = string;
export type LockDepth = 0 | "infinity";
export type LockScope = "exclusive" | "shared";
export type LockKind = "advisory" | "webdav";
export type LockReason = "open_in_app" | "uploading" | "agent_writing" | "user" | "editing" | "webdav";
export type LockHolderKind = "device" | "app_password" | "web_session" | "admin";
export interface LockHolder {
  kind: LockHolderKind;
  id: string;
  name: string;
}
export interface Lock {
  lockId: LockId;
  /** Null in listings for locks the caller does not hold. */
  token: LockToken | null;
  namespace: NamespaceId;
  path: RelPathOrRoot;
  depth: LockDepth;
  scope: LockScope;
  kind: LockKind;
  reason: LockReason;
  informational: boolean;
  holder: LockHolder;
  owner: string | null;
  timeoutS: number;
  createdAt: TimestampMs;
  expiresAt: TimestampMs;
  lockNull: boolean;
  baseEtag: Etag | null;
  /** Made by the router for a folder that is kept on one computer: in no list of locks, and no token opens it (state.md §11.3). */
  kept?: true;
}
export type GuardReason = "server_threshold" | "client_batch_threshold" | "mass_change" | "recent_other_writer";
export type GuardState = "pending" | "confirmed" | "rejected" | "expired" | "failed";
export interface GuardConfirmation {
  confirmationId: ConfirmationId;
  namespace: NamespaceId;
  principal: Principal;
  reason: GuardReason;
  deleteCount: Count;
  trackedCount: Count;
  threshold: Count;
  samplePaths: RelPath[];
  state: GuardState;
  createdAt: TimestampMs;
  expiresAt: TimestampMs;
  resolvedSeq: number | null;
  /** Reason `mass_change`: overwrites counted in the window. */
  changeCount?: Count;
}
export interface CheckpointManifest {
  namespace: NamespaceId;
  seq: Seq;
  parts: string[];
  createdAt: TimestampMs;
}
export type RedactionReason =
  | "credential_var"
  | "secret_name"
  | "secret_value"
  | "dropped_key"
  | "lunafold_hook"
  | "url_credentials";
/** Test vector of `enc` (state.md §16); examples/state/EncVectors.json is normative. */
export interface EncVector {
  name: string;
  input: string;
  output: string;
  linuxFallback?: string;
}
export interface EncVectors {
  vectors: EncVector[];
}

/** examples/state/CopyNames.json: names of copies, and of files that are none, by language. Go and TypeScript run all. */
export interface CopyNames {
  cases: { from: string; path: RelPath; neverSynced: boolean }[];
}
/** examples/state/WithinCases.json: the rule of server-projects.md §1 by its cases. */
export interface WithinCases {
  cases: {
    name: string;
    within: RelPathOrRoot[];
    path: RelPath;
    /** `delete`: a change that does not say what it deletes. */
    kind: "file" | "dir" | "symlink" | "delete";
    caseInsensitive: boolean;
    in: boolean;
  }[];
}

/** Never-synced (state.md §10.3) and protected (§10.4) path patterns; examples/state/PathRules.json is normative. */
export interface PathRules {
  neverSynced: string[];
  neverSyncedExceptions: string[];
  /**
   * What a conflict copy (§8), a file manager, a browser, an editor or a person adds to the name of a copy, before its
   * last extension or at its end (§10.3, D-561), matched without regard to case. The name it is a copy of is groups 1
   * and 2.
   */
  copyEnding: string;
  protected: string[];
  protectedExceptions: string[];
  /** Below a data folder that git ignores these stay on their device (data.md §2.1, row 7). The router does nothing with them. */
  private?: string[];
  privateExceptions?: string[];
}
export const PATH_RULES: PathRules = pathRules;

/** A pattern split into segments, compiled once: "**" or a segment glob. */
export type PathRule = (RegExp | "**")[];
export const compileRules = (patterns: string[]): PathRule[] =>
  patterns.map((p) =>
    p
      .replace(/\/$/, "")
      .split("/")
      .map((s) => (s === "**" ? "**" : new RegExp(`^${s.replace(/[.+^${}()|[\]\\?]/g, "\\$&").replaceAll("*", "[^/]*")}$`))),
  );
const matchesAt = (rule: PathRule, k: number, segs: string[], i: number): boolean => {
  if (k === rule.length) return true;
  const s = rule[k]!;
  if (s === "**") {
    for (let j = i; j <= segs.length; j++) if (matchesAt(rule, k + 1, segs, j)) return true;
    return false;
  }
  return i < segs.length && s.test(segs[i]!) && matchesAt(rule, k + 1, segs, i + 1);
};
/** True when, at some segment, a rule matches (the entry and everything below it) and no exception does. */
export const matchRules = (path: RelPath, rules: PathRule[], exceptions: PathRule[]): boolean => {
  const segs = path.split("/");
  const at = (list: PathRule[], i: number) => list.some((r) => matchesAt(r, 0, segs, i));
  return segs.some((_, i) => at(rules, i) && !at(exceptions, i));
};
/** What the router protects: the list, and the script that only servers run, which no computer holds for review. */
export const ROUTER_PROTECTED = [...PATH_RULES.protected, ".lunafold/setup.sh"];
const RULES = {
  neverSynced: compileRules(PATH_RULES.neverSynced),
  neverSyncedExceptions: compileRules(PATH_RULES.neverSyncedExceptions),
  protected: compileRules(ROUTER_PROTECTED),
  protectedExceptions: compileRules(PATH_RULES.protectedExceptions),
};

const COPY_ENDING = new RegExp(PATH_RULES.copyEnding, "i");
/** One round of conflict and copy endings taken off every name: the path that `path` is a copy of (state.md §10.3). */
export const withoutCopyEnding = (path: RelPath): RelPath =>
  path
    .split("/")
    .map((s) => s.replace(COPY_ENDING, "$1$2"))
    .join("/");
/** Whether `listed` holds for `path` or for what it is a copy of: an ending takes no name off the list (D-561). */
export const listedOrCopy = (path: RelPath, listed: (p: RelPath) => boolean): boolean => {
  if (listed(path)) return true;
  const of = withoutCopyEnding(path);
  return of !== path && listedOrCopy(of, listed);
};
/**
 * `path` without what is below a folder `refs` in a `.git`: the names of branches and tags, and of their logs. Such a file holds
 * the id of a commit, whatever its name is, so the branch `kubeconfig-new` syncs (state.md §10.3, D-1209).
 */
export const aboveRefs = (path: RelPath): RelPath => path.replace(/((?:^|\/)\.git\/(?:.*?\/)??refs)\/.*$/s, "$1");
/** state.md §10.3 (space paths). */
export const isNeverSynced = (path: RelPath) =>
  listedOrCopy(path, (p) => matchRules(aboveRefs(p), RULES.neverSynced, RULES.neverSyncedExceptions));
/** state.md §10.4 (space paths), as the router and the web app see it. */
export const isProtected = (path: RelPath) => matchRules(path, RULES.protected, RULES.protectedExceptions);
export interface Redaction {
  file: "settings.json" | "claude.json";
  /** JSON Pointer into the file. */
  keyPath: string;
  reason: RedactionReason;
}
export interface Redactions {
  generatedAt: TimestampMs;
  items: Redaction[];
}
/** Why a path of the config-class trees is not synced (state.md §13.5). */
export type SkipReason = "cache_dir" | "git_dir" | "mac_binary" | "too_large" | "has_key";
export interface SkippedItem {
  /** Logical path: the folder for `cache_dir` and for a `.git` folder. */
  path: RelPath;
  reason: SkipReason;
  /** The file's size; absent for folders. */
  bytes?: number;
}
/** Agent namespace `config/skipped.json` (state.md §13.5): names only, sorted by path. */
export interface SkippedFiles {
  generatedAt: TimestampMs;
  items: SkippedItem[];
}
export type SyncClass = "session" | "shared" | "config" | "conflicts" | "local";

// ---------------------------------------------------------------------------------------------
// machine.json
// ---------------------------------------------------------------------------------------------

export type ProviderKind = "fly" | "own" | "local";
export type ProviderState = "stopped" | "starting" | "started" | "stopping" | "failed" | "destroyed" | "always_on" | "unknown";
export type SizeId = "small" | "medium" | "large";
export interface SizeOption {
  id: SizeId;
  label: string;
  cpuKind: "shared" | "performance";
  cpus: number;
  memoryMb: number;
  regionMultiplier: number;
  pricePerHourUsd: number;
  pricePerMonthUsd: number;
  available: boolean;
  /** A string when `available` is false, else null. */
  unavailableReason: string | null;
}
export interface ProviderExit {
  exitCode: number;
  oomKilled: boolean;
  at: TimestampMs;
}
export interface ProviderStatus {
  state: ProviderState;
  providerState: string;
  region: string | null;
  size: SizeOption | null;
  image: string | null;
  updatedAt: TimestampMs;
  lastExit: ProviderExit | null;
}
export interface LocalProviderResizeRequest {
  size: SizeId;
}
export interface RunnerHealth {
  ts: TimestampMs;
  state: "starting" | "ready" | "draining" | "error";
  routerConnected: boolean;
  leases: Count;
  version: Semver;
  /** The home the agents run in (machine.md §1.3, §1.8). */
  agentHome?: string;
  /** Nothing of an agent is under way (machine.md §7.9). */
  quiet?: true;
  /** How the sync of this server is; absent before anything runs. */
  sync?: Required<Pick<DaemonStatus, "spaces" | "guards" | "warnings" | "agentFiles">> & Pick<DaemonStatus, "unsigned">;
}

// ---------------------------------------------------------------------------------------------
// power.json
// ---------------------------------------------------------------------------------------------

export * from "./power.ts";

// ---------------------------------------------------------------------------------------------
// A new computer joins (auth.md §4.7): bodies in files-api.json, the statement in auth.json
// ---------------------------------------------------------------------------------------------

import type { JoinRequest } from "./join.ts";
import type { ChangeSigned } from "./signed.ts";
import type { CompareRequest } from "./signed-files.ts";
import type { OwnerKeyAsk, SealKey, ValuesApart, WrappedKey } from "./values.ts";
export * from "./join.ts";

// ---------------------------------------------------------------------------------------------
// trust.json: what machines sign and the list of machines (trust.md)
// ---------------------------------------------------------------------------------------------

export * from "./signed.ts";
export * from "./trust-wire.ts";
export * from "./signed-files.ts";

// ---------------------------------------------------------------------------------------------
// data.json: big files (data.md). The capability `data` switches them on (data-moves.md §2).
// ---------------------------------------------------------------------------------------------

/** The names of data.md §2.2, compared folded; examples/data/DataNames.json is normative. */
export interface DataNames {
  inputFolders: string[];
  resultFolders: string[];
  otherFolders: string[];
  weightsExtensions: string[];
}
/** One big file, or the small files of a data folder. */
export type DataKind = "file" | "pack";
/** The record of a data set (data.md §4.1). */
export interface DataSet {
  spaceId: SpaceId;
  /** The file, or the pack's folder. */
  path: RelPath;
  kind: DataKind;
  version: number;
  manifestId: Sha256;
  size: Bytes;
  files: number;
  /** Where the data set first appeared. */
  origin: DeviceId;
  /** Made the current version. */
  home: DeviceId;
  changedAt: TimestampMs;
  /** The last version that a laptop or the origin made. Only such a one takes files out of a pack. */
  goneIn: number;
  /** Deleted everywhere. */
  deletedAt?: TimestampMs;
  /** With `deletedAt`: not deleted, but an ordinary file again since this version of its index entry (data-moves.md §4.5). */
  entry?: Seq;
  /** A conflict copy, which stays on its device until somebody asks for it. */
  conflictOf?: ConflictOf;
}
interface DataChangeBase {
  spaceId: SpaceId;
  path: RelPath;
  kind: DataKind;
  /** The version the copy was; 0: none. */
  base: number;
}
interface DataVersion {
  manifestId: Sha256;
  size: Bytes;
  files: number;
}
/** What a device says about its copy (data.md §4.2). */
/** The index entry at the path of a big file, as the device knows it (data-moves.md §4.5). */
export interface DataEntryRef {
  version: Seq;
  /** The file still has the bytes of that version, as the file sync wrote or sent them. */
  same?: true;
}
export type DataChange =
  | (DataChangeBase & DataVersion & {
      op: "put";
      conflictOf?: ConflictOf;
      entry?: DataEntryRef;
      /** The file's own time, of a pack its youngest one's: what is newest comes first. */
      changedAt?: TimestampMs;
      /** How long ago the youngest file of this version last changed on that disk; absent when nobody knows. */
      ageMs?: number;
    })
  | (DataChangeBase & DataVersion & { op: "move"; from: RelPath; changedAt?: TimestampMs })
  | (DataChangeBase & { op: "delete" | "drop" });
/** `dtr_<ulid>` */
export type DataTransferId = string;
/** What both ends of a transfer know beforehand (data.md §6.5). The secret is never logged. */
export interface DataTransfer {
  transferId: DataTransferId;
  set: DataSet;
  from: DeviceId;
  to: DeviceId;
  /** 32 random bytes as hex. */
  secret: string;
}
/** A message frame of the data pipe (data.md §6.4). */
export type DataPipeMessage =
  | { type: "hello"; v: 1; transferId: DataTransferId; challenge: string }
  | { type: "proof"; mac: string; /** From the machine only. */ challenge?: string }
  | { type: "want"; manifest: true }
  | { type: "want"; from: number; count: number }
  | { type: "done"; whole: boolean }
  | { type: "fail"; code: ErrorCode; message: string };
/** Test vectors of the manifest (data.md §3) and the proof (§6.5); examples/data/DataVectors.json is normative. */
export interface DataVectors {
  manifests: { name: string; kind: DataKind; text: string; manifestId: Sha256; size: Bytes; files: number; pieces: Count }[];
  proofs: {
    secret: string;
    transferId: DataTransferId;
    laptopChallenge: string;
    machineChallenge: string;
    laptopMac: string;
    machineMac: string;
  }[];
}

export * from "./data-moves.ts";
import type { DataCancel, DataChanged, DataHold, DataMoved, DataReport, DataSay, DataTransferOrder, DataViewChanged } from "./data-moves.ts";

// ---------------------------------------------------------------------------------------------
// agents.json
// ---------------------------------------------------------------------------------------------

export type AuthKind = "subscription" | "api_key" | "cloud_provider" | "other" | "none";
export interface AgentAuthStatus {
  agent: AgentKind;
  kind: AuthKind;
  method: string | null;
  ok: boolean;
  cliVersion: Semver | null;
  adapterVersion: Semver | null;
  credentialSetAt: TimestampMs | null;
  /** A stored login's latest expected end (agents.md §3.6); null when none is known. */
  loginExpiresAt: TimestampMs | null;
  warnings: WarningCode[];
  checkedAt: TimestampMs;
  /** Absent from a device without the capability `agents`: `ok` then says all that is known (agents.md §3.12). */
  state?: AgentState;
  /** Why it is `failed` or `unsupported`, or why the last sign-in did not work. A code, never words of the agent. */
  problem?: AgentProblem;
  /** The modes the agent has on this device; absent while they are not known. */
  modes?: AgentModeName[];
  /** The modes in which a web page may start it here; a session starts in the first. Empty: from no page. */
  phoneModes?: string[];
  /** The ways to sign in that work on this device; absent when there is none. */
  signIn?: AgentSignInMethod[];
  /** A sign-in runs and waits for the person; absent means false. */
  signingIn?: boolean;
  /** The name of an agent the person added with a file (agent-profiles.md §8); absent for any other. Remote text. */
  name?: string;
}
/** A reader takes a value it does not know as `failed`. */
export type AgentState = "installing" | "ready" | "sign_in" | "failed" | "unsupported";
/** Why an agent cannot be used on a device (agents.md §3.12); a reader takes one it does not know as `other`. */
export const AGENT_PROBLEMS = [
  "no_build",
  "outdated",
  "node_missing",
  "disk_full",
  "download_failed",
  "no_answer",
  "wrong_version",
  "program_too_old",
  "program_too_new",
  "no_mode",
  "own_file_wrong",
  "sign_in_failed",
  "other",
] as const;
export type AgentProblem = (typeof AGENT_PROBLEMS)[number];
export interface AgentModeName {
  id: string;
  name: string;
}
export interface AgentSignInMethod {
  id: string;
  name: string;
  /** `here`: the agent opens the maker's page on that computer by itself. `terminal`: it asks in a terminal window. */
  where: "here" | "terminal";
}
export type AgentSignInWay = "browser" | "code";
/** Why a sign-in ended without a login (agents.md §3.11). A reader takes a word it does not know as `failed`. */
export type AgentSignInWhy = "left" | "refused" | "ran_out" | "no_network" | "code_off" | "not_installed" | "failed";
/** One line between the two halves of a sign-in on a machine (agents.md §3.11). A line with another `t` is left out. */
export type AgentSignInLine =
  | { t: "hello"; v: 1; way: AgentSignInWay }
  | { t: "answer"; query: string }
  | { t: "cancel" }
  | { t: "open"; url: string }
  | { t: "code"; url: string; code: string; /** By the machine's clock. */ endsAt: TimestampMs }
  | { t: "answered"; status: number }
  | { t: "done"; ok: true }
  | { t: "done"; ok: false; why: AgentSignInWhy };
export interface NpmPackage {
  name: string;
  version: Semver;
  /** Whether it came from npm's public registry (agents.md §5.1); absent: not known. */
  source?: "public" | "other";
}
export interface ToolingManifest {
  generatedAt: TimestampMs;
  claudeCodeVersion: Semver | null;
  node: { version: Semver };
  npmGlobals: NpmPackage[];
  /** git's author on this computer (agents.md §5); absent when its name or its address is not set. */
  git?: { name: string; email: string };
  /** What Homebrew has on this Mac (environment.md §11.1); absent without Homebrew. */
  homebrew?: HomebrewList;
  /** The runtimes in the home folder (environment.md §11.1); at most computerListNamesMax. */
  runtimes?: Runtime[];
  /** The lock files that this computer installed (environment.md §11.2); at most computerRecordsMax. */
  installed?: InstalledLock[];
  /** The databases of projects that ran in Docker here (environment.md §11.1); at most computerRecordsMax. */
  databases?: ListedDatabase[];
}
/** What the owner asked Homebrew for; each list has at most computerListNamesMax entries. `taps` are not Homebrew's own. */
export interface HomebrewList {
  formulae: HomebrewPackage[];
  casks: HomebrewPackage[];
  taps: string[];
}
export interface HomebrewPackage {
  name: string;
  version: string;
  /** Absent for Homebrew's own. */
  tap?: string;
  /** On the disk, in whole megabytes; absent: not known. */
  bytes?: Bytes;
  /** Homebrew starts it as a service at each sign-in; only a formula of Postgres, Redis or Valkey has it. */
  started?: true;
}
/** A database of a project that ran in Docker on this computer (environment.md §11.1). A reader leaves out an entry whose
 * kind it does not know. */
export interface ListedDatabase {
  spaceId: SpaceId;
  /** Its Compose files in the space, 1 to databaseFilesMax in Compose's order; of Supabase its config.toml. */
  files: RelPath[];
  /** Its name in these files; absent for supabase, and only there. */
  service?: string;
  kind: "postgres" | "redis" | "mysql" | "mongodb" | "supabase";
  /** When it was seen running last. */
  at: TimestampMs;
}
/** One runtime in the home folder, and the program that keeps it there. Readers leave out names they do not know. */
export interface Runtime {
  name: "node" | "python" | "bun" | "rust";
  version: string;
  manager: "nvm" | "fnm" | "volta" | "uv" | "bun" | "rustup";
  bytes?: Bytes;
}
/** That a computer installed the packages of one lock file (environment.md §11.2). */
export interface InstalledLock {
  spaceId: SpaceId;
  /** The lock file's path in the space. */
  lock: RelPath;
  /** Of the lock file's bytes. */
  sha256: Sha256;
  /** Digest of the other files that decide what the install makes. */
  reads: Sha256;
  /** `yarn` is yarn 1. */
  manager: "npm" | "pnpm" | "yarn" | "uv";
  /** The Node or Python that it was installed with, as far as it is known. */
  runtime?: string;
  /** The computer's system and processor in Go's names, such as "darwin/arm64": an install leaves out packages by it. */
  system?: string;
  /** The owner switched the install scripts of packages off there. */
  noScripts?: true;
  /** Of what the install made, in whole megabytes. */
  bytes: Bytes;
  /** No file of the project that a server wrote after this commit was here at the install. */
  seq: Seq;
  /** When the install ended. */
  at: TimestampMs;
}
/** The client capabilities Lunafold announces in ACP `initialize` (agents.md §2). */
export const ACP_CLIENT_CAPABILITIES = {
  fs: { readTextFile: false, writeTextFile: false },
  terminal: false,
  auth: { terminal: false },
  elicitation: { form: {} },
  session: { compaction: {}, notices: {} },
} as const;
export interface AcpInitializeParams {
  protocolVersion: 1;
  clientInfo: { name: typeof ACP_CLIENT_NAME; title: typeof ACP_CLIENT_TITLE; version: Semver };
  clientCapabilities: typeof ACP_CLIENT_CAPABILITIES;
}

// ---------------------------------------------------------------------------------------------
// auth.json
// ---------------------------------------------------------------------------------------------

export type DeviceToken = string;
export type AdminToken = string;
export type BootstrapToken = string;
export type SetupCode = string;
export type EnrollmentCode = string;
/** 43 characters base64url: 32 random bytes that a new server makes for itself (auth.md §3.1). */
export type EnrollClaim = string;
export type WebSessionSecret = string;
export type AppPasswordSecret = string;
export interface Passkey {
  passkeyId: PasskeyId;
  name: DisplayName;
  createdAt: TimestampMs;
  lastUsedAt: TimestampMs | null;
  backedUp: boolean;
  deviceType: "singleDevice" | "multiDevice";
  transports: string[];
}
export interface WebSession {
  webSessionId: WebSessionId;
  createdAt: TimestampMs;
  lastUsedAt: TimestampMs;
  expiresAt: TimestampMs;
  passkeyId: PasskeyId;
  userAgent: string;
  current: boolean;
  /** Last step-up passkey assertion in this session (auth.md §4.4). */
  stepUpAt?: TimestampMs;
}
export interface AppPassword {
  appPasswordId: AppPasswordId;
  name: DisplayName;
  /** Last 4 characters of the password. */
  hint: string;
  spaces: SpaceId[] | null;
  readOnly: boolean;
  createdAt: TimestampMs;
  lastUsedAt: TimestampMs | null;
}
/** Agent kind to its permission modes. */
export type AgentModes = Record<AgentKind, string[]>;
/** What the owner's passkey signs, parsed (auth.md §4.5); `ownerYesStatement` writes its one form. */
export interface OwnerYesStatement {
  lunafold: "owner-yes";
  v: 1;
  deploymentId: DeploymentId;
  /** The passkey that signs. */
  passkeyId: PasskeyId;
  modes: AgentModes;
  /** A yes that was taken back, and every older one, never counts again. */
  at: TimestampMs;
  /** 32 random bytes, base64url. */
  nonce: string;
}
/**
 * The one written form of a statement (auth.md §4.5): compact JSON in this order of keys, agents sorted by name. The
 * WebAuthn challenge is the SHA-256 of its UTF-8 bytes, and a reader accepts only a text that this writes again.
 */
export function ownerYesStatement(s: Omit<OwnerYesStatement, "lunafold" | "v">): string {
  const modes = Object.fromEntries(Object.entries(s.modes).sort(([a], [b]) => (a < b ? -1 : 1)));
  return JSON.stringify({ lunafold: "owner-yes", v: 1, deploymentId: s.deploymentId, passkeyId: s.passkeyId, modes, at: s.at, nonce: s.nonce });
}
/** The owner's yes: the statement as it was signed, and the WebAuthn assertion over its hash (base64url). */
export interface OwnerYes {
  statement: string;
  clientDataJSON: string;
  authenticatorData: string;
  signature: string;
}
export interface OwnerPasskey {
  passkeyId: PasskeyId;
  /** SubjectPublicKeyInfo (DER), base64url: P-256, Ed25519 or RSA. */
  publicKey: string;
}
/** What a device needs to check the owner's yes itself (auth.md §4.5). */
export interface OwnerProof {
  /** The deployment's passkeys, and the one that signed the yes that stands. */
  passkeys: OwnerPasskey[];
  /** Null: none was given, or the owner took it back. */
  yes: OwnerYes | null;
  /** With `yes: null`: no yes given at or before this time (its statement's `at`) counts any more. */
  endedAt?: TimestampMs;
}
/** WebAuthn JSON (W3C WebAuthn L3 §5.1.8/§5.1.9 toJSON forms); passed through to the browser. */
export interface PublicKeyCredentialCreationOptionsJSON {
  rp: { name: string; id?: string };
  user: { id: string; name: string; displayName: string };
  challenge: string;
  pubKeyCredParams: { alg: number; type: "public-key" }[];
  timeout?: number;
  excludeCredentials?: { id: string; type: string; transports?: string[] }[];
  authenticatorSelection?: JsonObject;
  attestation?: string;
  [key: string]: unknown;
}
export interface PublicKeyCredentialRequestOptionsJSON {
  challenge: string;
  timeout?: number;
  rpId?: string;
  allowCredentials?: JsonObject[];
  userVerification?: "required" | "preferred" | "discouraged";
  [key: string]: unknown;
}
export interface RegistrationResponseJSON {
  id: string;
  rawId: string;
  response: { clientDataJSON: string; attestationObject: string; [key: string]: unknown };
  type: "public-key";
  clientExtensionResults: JsonObject;
  authenticatorAttachment?: string;
}
export interface AuthenticationResponseJSON {
  id: string;
  rawId: string;
  response: { clientDataJSON: string; authenticatorData: string; signature: string; [key: string]: unknown };
  type: "public-key";
  clientExtensionResults: JsonObject;
  authenticatorAttachment?: string;
}

// ---------------------------------------------------------------------------------------------
// config.json
// ---------------------------------------------------------------------------------------------

/** Where a new session starts that names no device; it moves none. `auto` reads as `laptop` (modes.md §1, D-451). */
export type Mode = "auto" | "laptop" | "cloud";
export type PathMode = "mirror" | "rewrite";
export type Plan = "free" | "paid";
export type LogLevel = "debug" | "info" | "warn" | "error";
export type KeychainAccount = (typeof KEYCHAIN_ACCOUNTS)[number];
export interface Settings {
  mode: Mode;
  pathMode: PathMode;
  sessionRecentDays: number;
  massDeleteMinFiles: number;
  massDeletePercent: number;
  historyRetentionDays: number;
  webdavLockTimeoutDefaultS: number;
  storageBudgetBytes: number;
  awaitingInputMaxS: number;
  turnMaxDurationS: number;
  /** 0 = no limit. */
  machineDailyRunMaxS: number;
  /** 0 = no limit; only for `api_key` billing. */
  apiSpendDailyMaxUsd: number;
  machineSize: SizeId;
  machineRegion: string | null;
  /**
   * Agent kind to the permission mode the New session form starts on; an agent that is not named starts on the mode that
   * asks. The router never fills a mode in from it (files-api.md §10.3). A patch changes the agents it names.
   */
  newSessionModes?: Record<AgentKind, string>;
  /** `machines`: what the router has no room for stays on the owner's computers (config.md §6). Absent until he chose. */
  olderWork?: "machines";
  /** The agents the owner added, the first added first (files-api.md §12.1). Claude Code is always there and never in it. */
  agents?: AgentKind[];
}
/** `PATCH /v1/settings`; `mode` and `agents` have their own routes and `machineSize` changes through resize. */
export type SettingsPatch = Partial<Omit<Settings, "mode" | "machineSize" | "agents">>;
export interface Caps {
  plan: Plan;
  webdavPutMaxBytes: number;
  downloadMaxChunkReads: number;
  zipMaxChunkReads: number;
  blobBatchMaxCount: number;
  blobMissingQueryMax: number;
  workerCpuMs: number;
}
export interface LocalSpace {
  spaceId: SpaceId;
  path: AbsPath;
  name: DisplayName;
  /** Project-file globs this laptop syncs despite the never-synced list (state.md §10.3); laptop-local. */
  neverSyncOverrides?: string[];
}
/** Default of `LaptopConfig.remoteSessionModes`, and a machine's list (modes.md §6, D-342). */
export const DEFAULT_REMOTE_SESSION_MODES = ["default", "acceptEdits", "plan"] as const;
/** Mode of a session the web starts with none: the agent asks before it edits a file or runs a command (D-341). */
export const DEFAULT_SESSION_MODE = "default";
/**
 * Modes in which a model or nothing answers a permission question: on no list, and refused from the web (D-342), but for
 * OWNER_YES_MODES while the owner's yes stands.
 */
export const NEVER_REMOTE_SESSION_MODES = ["auto", "bypassPermissions", "dontAsk"] as const;
/**
 * The modes of NEVER_REMOTE_SESSION_MODES that the owner's yes opens (auth.md §4.5, D-370), in rising order: an agent
 * opened for one serves the ones before it too (modes.md §6.1).
 */
export const OWNER_YES_MODES = ["auto", "bypassPermissions"] as const;
/** Names of the permission modes, on screens and in what a device tells the owner (modes.md §6.1, D-370). */
export const SESSION_MODE_NAMES: Readonly<Record<string, string>> = {
  default: "Ask me",
  acceptEdits: "Accept edits",
  plan: "Plan",
  auto: "Auto mode",
  bypassPermissions: "Bypass permissions",
};
export interface ClaudeAgentConfig {
  enabled: boolean;
  executable?: AbsPath | null;
  configDir?: AbsPath | null;
  /** `@agentclientprotocol/claude-agent-acp@<x.y.z>` */
  acpAdapter: string;
}
export interface AgentsConfig {
  claude: ClaudeAgentConfig;
}
export interface HooksConfig {
  installed?: boolean;
}
export interface Overrides {
  fileSyncDebounceMs?: number;
  transcriptSyncDebounceMs?: number;
  fullRescanIntervalS?: number;
  uploadConcurrency?: number;
  configDeleteWaitMs?: number;
}
export interface LaptopConfig {
  version: 1;
  routerUrl: string;
  deploymentId: DeploymentId;
  deviceId: DeviceId;
  deviceName: DeviceName;
  spaces: LocalSpace[];
  agents: AgentsConfig;
  plan: Plan;
  logLevel?: LogLevel;
  hooks?: HooksConfig;
  overrides?: Overrides;
  /** False: this laptop installs no npm tool of the owner's other laptops (agents.md §5.1); default true. */
  npmTools?: boolean;
  /** False: this laptop installs neither Homebrew's tools nor projects' tools and packages (environment.md §11); default true. */
  getReady?: boolean;
  /** False: this computer takes no command from the owner's other computers (jobs.md §13); default true (config.md §1). */
  runJobs?: boolean;
  /**
   * Agent modes remotely started or switched sessions may use here (config.md §1); default DEFAULT_REMOTE_SESSION_MODES.
   * DEFAULT_SESSION_MODE is always taken, and a mode of NEVER_REMOTE_SESSION_MODES never (D-342), but for OWNER_YES_MODES
   * once the owner's yes stands: all of them when this field is absent, else the ones it names (D-374).
   */
  remoteSessionModes?: string[];
}
export type SyncState = "idle" | "syncing" | "paused" | "paused_root_missing" | "guard_pending" | "error";
export interface LocalGuard {
  spaceId: SpaceId;
  reason: "root_missing" | "batch_threshold" | GuardReason;
  deleteCount: Count;
  confirmationId: ConfirmationId | null;
  /** Of the hub's guard, with `mass_change` alone. */
  changeCount?: Count;
}
export interface DaemonRouterStatus {
  connected: boolean;
  lastConnectedAt: TimestampMs | null;
  lastError: ErrorBody | null;
  /** The connection ended for good; `lastError` says why (modes.md §5.5). */
  stopped?: true;
}
export type SyncPauseReason = "user" | "space_too_large";
/** An upload that the router refused: this version of the file is only on this device (config.md §3). */
export interface SyncProblem {
  path: string;
  code: ErrorCode;
  since: TimestampMs;
  /** When it is tried again by itself. */
  retryAt?: TimestampMs;
}
/** Why a folder is not level, beside its state (config.md §3, D-680); each field is absent when there is nothing to say. */
export interface SyncDetails {
  oldestPendingAt?: TimestampMs;
  pausedUntil?: TimestampMs;
  pausedReason?: SyncPauseReason;
  /** The oldest `syncProblemsMax`; `problemCount` counts all. */
  problems?: SyncProblem[];
  problemCount?: Count;
}
export interface DaemonSpaceStatus extends SyncDetails {
  spaceId: SpaceId;
  path: AbsPath;
  state: SyncState;
  pendingUploads: Count;
  pendingDownloads: Count;
  lastSyncAt: TimestampMs | null;
  /** `pendingDownloads` is only the least: the changes of others are not counted yet. */
  counting?: true;
  /** Absent when nothing waits. */
  waiting?: SyncWaiting;
  /** Absent when there is none. */
  lastError?: ErrorBody;
  /** The largest file of `dataMinBytes` or more that comes down now; absent with none. */
  coming?: { path: string; bytes: Count };
  /** Files that never leave this computer; without `ignored`, and without `elsewhere`, of which there is a warning. */
  stays?: HomeFiles[];
  /** Files of which two or more versions lie side by side (state.md §8); absent for none. */
  copies?: ConflictCopies;
  /** Environment files whose values the hub does not have yet (values.md §4.5); absent for none. */
  values?: Count;
}
export interface ConflictCopies {
  /** Of the files, not of the copies. */
  count: Count;
  /** Copies of the first three files by name, at most three of each, those of one file together. */
  files: FlushConflict[];
}
export interface DaemonLease {
  sessionId: SessionId;
  epoch: number;
  expiresAt: TimestampMs;
}
export interface DaemonStatus {
  version: Semver;
  deviceId: DeviceId;
  router: DaemonRouterStatus;
  mode: Mode | null;
  awake: boolean;
  spaces: DaemonSpaceStatus[];
  leases: DaemonLease[];
  guards: LocalGuard[];
  /** Those of `device.status`; absent from an older daemon, as `agentFiles` is. */
  warnings?: Warning[];
  /** The agents' own files, one entry for each agent namespace. */
  agentFiles?: NamespaceSyncStatus[];
  /** The agents of which sessions stay on this computer (agents.md §8.5). */
  staying?: DaemonStaying[];
  /** Sentences for `lunafold status`: what came that none of the owner's machines signed, and what is wrong with their list. */
  unsigned?: string[];
  /** What waits for the person at this computer, the oldest first (trust.md §12). Absent when nothing does. */
  yes?: WaitingYes[];
  /** How full the router is. `lunafold status` asks it, and leaves this out without an answer; the daemon does not know it. */
  hub?: { usedBytes: Bytes; limitBytes: Bytes };
}
/** `news` is no question: another computer changed the list, and nobody saw it here yet. `text` names no command that answers it. */
export interface WaitingYes {
  kind: "join" | "values" | "deletes" | "again" | "here" | "news";
  /** Of the request, the job, the space or the machine. */
  id?: string;
  since: TimestampMs;
  text: string;
}
/** `sessions` of them were edited or forked, or the agent's program here is `tooOld` for any. */
export interface DaemonStaying {
  agent: AgentKind;
  sessions?: number;
  tooOld?: true;
}
export interface HookReply {
  exitCode: 0 | 2;
  stdout: string | null;
  stderr: string | null;
}
export interface WrapperHello {
  pid: number;
  tty: string | null;
  cwd: AbsPath;
  argv: string[];
  sessionId: SessionId | null;
  /** Registered again (the daemon restarted) while a stop ended its claude: that stop's reason; no lease is asked. */
  stopped?: "kind_switch" | "lease_lost" | "stale" | "return" | "in_cloud";
}
export interface WrapperRegistered {
  wrapperId: WrapperId;
}
export interface WrapperStateReport {
  sessionId: SessionId | null;
  childPid: number;
  state: "started" | "exited";
  exitCode: number | null;
}
export type WrapperEventName = "session" | "lease_lost" | "restart" | "interrupt" | "banner" | "inject_prompt" | "stop";
/** End the TUI's child and keep the terminal; a later restart starts it again (with reason "return", one follows) (config.md §3, agents.md §4.4, §4.5). */
export interface WrapperStopEvent {
  sessionId: SessionId;
  /** `in_cloud`: the session stays on the cloud machine; the terminal asks whether to switch it to this laptop (modes.md §4.1). */
  reason: "kind_switch" | "lease_lost" | "stale" | "return" | "in_cloud";
  /** With `in_cloud`: the cloud machine is mid-reply. */
  busy?: boolean;
  /** The device that ran the session since this terminal had it; "" when none did (the text names no device). */
  holderName?: string;
}
export interface WrapperSessionEvent {
  sessionId: SessionId;
}
export interface WrapperLeaseLostEvent {
  sessionId: SessionId;
  /** Absent (holderName "") when no other device has the session: a reply was cut, and it goes on in this terminal (D-454). */
  holder?: DeviceKind;
  holderName: string;
  reason: string;
  /** The agent that goes on with the conversation (handoff.md §13). */
  agent?: AgentKind;
}
export interface WrapperRestartEvent {
  sessionId: SessionId;
  args: string[];
  prompt: string | null;
}
export interface WrapperInterruptEvent {
  sessionId: SessionId;
}
export interface WrapperBannerEvent {
  text: string;
  level: "info" | "warn";
}
export interface WrapperInjectPromptEvent {
  sessionId: SessionId;
  promptId: PromptId;
  text: string;
}
export interface WrapperEvents {
  session: WrapperSessionEvent;
  lease_lost: WrapperLeaseLostEvent;
  restart: WrapperRestartEvent;
  interrupt: WrapperInterruptEvent;
  banner: WrapperBannerEvent;
  inject_prompt: WrapperInjectPromptEvent;
  stop: WrapperStopEvent;
}
export interface FlushRequest {
  namespace: NamespaceId | null;
  /** A folder of the space of `namespace`: the answer names what of its project stays behind. */
  folder?: RelPathOrRoot;
  /** The big files of that project too. Only with `folder`. */
  data?: true;
  /** The device on which a command of that project starts next (state.md §8.3). Only with `folder`. */
  for?: DeviceId;
}
export interface FlushResponse {
  heads: SeqMap;
  /** For each space flushed, the later of this computer's last commit and what it has applied. */
  applied?: Record<SpaceId, Seq>;
  /** The files of the project that the router does not have as they are here. */
  pending?: FlushPending;
  /** SQLite databases that a program here has open, then the folders of database servers, which end in `/`: nothing waits for them. */
  databases?: FlushPending;
  /** Those of `databases` that are big files and of which the router has an older version, at most `pendingPathsMax`: a start names them. */
  bigDatabases?: RelPath[];
  /** Claude settings files of the project that hold a secret and so never leave this computer, at most `pendingPathsMax`: nothing waits for them. */
  secretSettings?: RelPath[];
  /** Files of the project that never leave this computer: nothing waits for them, and `pending` does not count them. */
  stays?: HomeFiles[];
  /** Only with `for`: environment files whose newest text the router did not take for that device, at most `flushPendingMax`. */
  values?: RelPath[];
  /** Only with `for`: environment files that that device got from here and that are gone here. They stay there, at most `flushPendingMax`. */
  valuesGone?: RelPath[];
  /** This computer has big files, and `pending` names those too. */
  data?: true;
  /** Files of the project that this computer and another device changed: at most `flushPendingMax`, each told once. */
  conflicts?: FlushConflict[];
  /** How many there are besides those of `conflicts`. They count as told too. */
  conflictsMore?: number;
}
/**
 * Why files never leave a computer: their names say that they can hold a key or a password; environment files whose values do not
 * travel either, such as one that git tracks (only in a flush with `for`, and in a start); a symlink that leads out of the linked
 * folder, or names its whole path; Windows keeps them at another place; git ignored them in a folder that another device renamed or
 * deleted; a database server keeps its files there (only in the status); an ignore file names them, or the owner keeps their folder.
 */
export type HomeWhy = "private" | "values" | "link" | "elsewhere" | "left" | "server" | "ignored";
/** At most one for each `why`, in that order. A folder ends in `/` and counts once. */
export interface HomeFiles {
  why: HomeWhy;
  count: number;
  /** The first of them, at most `flushPendingMax`. */
  files: RelPath[];
}
/** The own version of `path` stands in `copy` now. */
export interface FlushConflict {
  path: RelPath;
  copy: RelPath;
  /** The other way round: a database kept its name, and `copy` is what a command that was started here made of it there. */
  kept?: true;
  /** In ConflictCopies only: the ending of a file beside one of the two that belongs to it, the -wal of a database. */
  with?: "-wal";
  /** In ConflictCopies only: the name was too long for the mark, so `path` is not the whole name of the first version, which may be gone. */
  cut?: true;
  /** In ConflictCopies only: how many versions the file has when there are more than two. */
  versions?: number;
}
/** Control `GET /v1/sync/applied?namespace=&folder=` (config.md §3): what of the project of a folder has arrived here. */
export interface AppliedResponse {
  /** The last commit of which every file at, below and above the folder is here. No own commit that is newer counts. */
  seq: Seq;
  /** The first file that waits. */
  holds?: RelPath;
  /** The first file whose version of the router this computer could not write. */
  refused?: RefusedFile;
  /**
   * What the router has and this computer does not, although nothing of it is on its way: the first `flushPendingMax` of `count`. `rule` is
   * that of its warning, or `review`: it waits for the owner's yes here. Absent: a link (`link`) stands in its place or above it.
   */
  notHere?: { count: number; files: { path: RelPath; rule?: string; link?: RelPath }[] };
}
/** Control `POST /v1/sync/results` (config.md §3): `check` asks whether the paths can be results, else whether they are here. */
export interface SyncResultsRequest {
  namespace: SpaceId;
  /** Where the command runs. */
  folder: RelPath;
  /** 1 to `runResultsMax`. */
  paths: RelPath[];
  check?: true;
}
export type ResultRefusal = "outside" | "git" | "private" | "builtin" | "rule" | "protected" | "link" | "repository";
export interface SyncResultsResponse {
  /** Of a check: the first path that is no result. */
  refused?: { path: RelPath; why: ResultRefusal };
  /** What the hub has below the paths and this disk has not. `rule` is why the first one cannot land; absent: it is on its way. */
  missing?: { count: number; path: RelPath; size: number; rule?: string };
  /** How many of the files that the hub has below the paths are on this disk. Absent: it is a check. */
  here?: number;
}
/** `rule` is that of its warning, such as `no_permission`. */
export interface RefusedFile {
  path: RelPath;
  rule: string;
  /** A program here has this database open, and the newer one comes when it closes it. */
  database?: true;
}
export interface FlushPending {
  count: number;
  /** The first of them, at most `flushPendingMax`. */
  files: FlushFile[];
}
export interface FlushFile {
  path: RelPath;
  /** A big file that the router was not told yet. */
  data?: true;
  /** Of a big file; 0 when it does not go by itself. */
  changedAt?: TimestampMs;
  /** A start cannot do without it: it is in an input folder, or a big file by itself. */
  input?: true;
  /** Of an ordinary file that goes by itself, later: of `dataMinBytes` or more, or in a new folder that waits for a moment without a write. */
  size?: Bytes;
  /** Of an ordinary file that waits for the router, or that is over the limit; `bytes` is its size then, and it has no `size`. */
  why?: "no_room" | "day" | "too_large";
  bytes?: Bytes;
  /** With `why`: the router has an older version of it, and with that so do the other devices. */
  older?: true;
  /** Of one of `databases`: the version that the others have, from before what changed here or another device's. Absent: none. */
  router?: "older" | "other";
  /** Of one of `databases`: no program has it open, but one was killed in the middle of a change to it. */
  unfinished?: true;
}
export interface SpaceScopeRequest {
  spaceId: SpaceId | null;
}
/** Control `POST /v1/sync/pause`; without `forMs` it lasts `syncPauseMs` (config.md §3). */
export interface SyncPauseRequest {
  spaceId: SpaceId | null;
  forMs?: number;
}
/** Control `POST /v1/sync/reject` (config.md §3); answered with GuardRejectResponse. */
export interface GuardRejectRequest {
  confirmationId: ConfirmationId;
}
/** Control `POST /v1/ports/open` (answered with Forward) and `POST /v1/ports/close` (config.md §3). */
export interface PortRequest {
  port: Port;
}
/** A project on this computer, or one that another computer keeps (keep-here.md §8). */
export interface LocalProject {
  spaceId: SpaceId;
  path: RelPath;
  name: string;
  place: "all" | "coming" | "here" | "elsewhere";
  lastActivityAt: TimestampMs | null;
  /** The servers that have it, with place `all`. */
  servers?: string[];
  /** The computer that keeps it, with place `elsewhere`. */
  deviceName?: string;
  /** The click is not at its end; `reason` and `reasonDevice` say why, when the router said no. */
  stopping?: true;
  reason?: KeepReason;
  reasonDevice?: string;
  /** The router has something of it. */
  hubCopy?: true;
  /** Another computer syncs a project of this path. */
  sameName?: true;
  /** Its folder is not on this disk: another computer keeps it, or it is a former name of a kept folder that the router has a project at. */
  missing?: true;
}
export interface LocalProjects {
  projects: LocalProject[];
}
export interface LocalProjectRequest {
  spaceId: SpaceId;
  path: RelPath;
  /** Of sync-again: the yes, purpose `here` (trust.md §5.1). */
  yes?: Signed;
}
export interface DoctorCheck {
  id: string;
  ok: boolean;
  severity: "info" | "warn" | "error";
  message: string;
  fix: string | null;
}
export interface DoctorResponse {
  checks: DoctorCheck[];
}
export interface LocalSessionsResponse {
  sessions: SessionSummary[];
}
/** An agent on this computer, as `lunafold first-look` answers (architecture.md §4.2). Names come from its profile. */
export interface LookAgent {
  kind: AgentKind;
  /** "Claude Code" */
  name: string;
  /** What the person types: "claude". */
  command: string;
  version: string | null;
  /** `unknown`: it does not say, or it did not answer in time. */
  state: "signed_in" | "signed_out" | "too_old" | "unknown";
  /** `too_old`: the oldest version that Lunafold works with. */
  minVersion?: string;
  /** `signed_out`: its own sign-in on this computer. */
  signIn?: { program: AbsPath; args: string[] };
}
/** Why a folder is offered (config.md §7, "The linked folder"). */
export type FolderWhy =
  /** The person named it. */
  | "named"
  /** The folder the person is in. */
  | "here"
  /** The folder that holds the repository you are in, and at least one more project where you used an agent. */
  | "around"
  /** The repository you are in. */
  | "repository"
  /** It holds the most projects where you used an agent. */
  | "most_used"
  /** ~/dev, ~/code and the like: the one with the most repositories. */
  | "usual_name"
  /** ~/my-workspace, which setup makes. */
  | "new";
/** Why a folder is never linked (config.md §7, "The linked folder"). */
export type FolderRefusal =
  /** The home folder, or one above it. */
  | "home"
  /** It is, holds or lies in an agent's settings folder. */
  | "agent_settings"
  /** A hidden folder of the home folder, ~/.lunafold too. */
  | "hidden"
  /** ~/Library */
  | "library"
  /** ~/Documents, ~/Desktop or ~/Downloads itself. */
  | "whole"
  | "temporary"
  /** A disk that a workspace cannot be on (D-190). */
  | "disk"
  | "not_yours"
  | "not_a_folder"
  | "missing";
export interface LookFolder {
  /** As it was named or found; whether it may be linked is asked of the place it leads to. */
  path: AbsPath;
  why: FolderWhy;
  /** What syncs as one in it (`FolderProjects`), and the folder itself when it is a repository. */
  projects: number;
  /** The project in it where an agent worked last. */
  lastProject: AbsPath | null;
}
export interface RefusedFolder {
  path: AbsPath;
  why: FolderRefusal;
}
/** `lunafold first-look`: what this computer knows before a hub is there. */
export interface FirstLook {
  /** false: the time was over. What was not seen by then is not in the answer. */
  complete: boolean;
  /** Every agent that is here, in the order of the profiles. */
  agents: LookAgent[];
  /** Best first, each once. Empty only when the folder that was named may not be linked. */
  folders: LookFolder[];
  /** The folder that was named, or else the one the person is in, when it may not be linked. */
  refused?: RefusedFolder;
}
/** `lunafold first-look --size`: what of a folder would sync. With `over` it is what was counted until then. */
export interface FolderSize {
  files: number;
  /** Linux watches each of them. */
  folders: number;
  bytes: number;
  /** More than the limit would sync: the count stopped there. */
  over: boolean;
}
/**
 * `lunafold first-look --room`: what of the linked folder goes up for the first time, and whether the router has room for it
 * (state.md §2.6). Bytes are counted with `blobOverheadBytes` for each chunk.
 */
export interface RoomCheck {
  files: Count;
  bytes: Bytes;
  /** What first copies can still take. Absent: the router did not say. */
  roomBytes?: Bytes;
  storage?: StorageKind;
  /** All of it goes. False also when nobody knows. */
  fits: boolean;
  /** A repository is in the folder, so files can lie in it that git ignores and nobody counted. */
  git?: true;
  /** A free day of the router is too short for it. */
  days?: true;
  /** The largest first, at most `setupKeepListMax`; `more` counts the others. */
  projects: RoomProject[];
  more: Count;
  /**
   * What has no room when all goes up in the order of the sync: a project, a file that goes alone, or the `.git` of a project.
   * The largest first, at most `syncProblemsMax`, as in the next two lists; `waitingMore` counts the others.
   */
  waiting: RoomFile[];
  waitingMore: Count;
  /** Files over `maxFileBytes`, the largest first: they stay on this computer. */
  tooLarge: RoomFile[];
  tooLargeMore: Count;
  /** Files and folders that stay on this computer for another reason. */
  left: { path: string; why: RoomWhy }[];
  leftMore: Count;
}
/** A project with all of its files. */
export interface RoomProject {
  /** `""`: the linked folder itself. */
  path: RelPathOrRoot;
  files: Count;
  bytes: Bytes;
  /** The projects below a plain folder: they stay on this computer with it. */
  inside?: Count;
}
export interface RoomFile {
  path: RelPathOrRoot;
  bytes: Bytes;
}
/**
 * `name`: no name for every system. `unreadable`: this user may not read it. `database`: the folder of a database server.
 * `elsewhere`: on Windows, it leads to another place, or its contents are in a cloud.
 */
export type RoomWhy = "name" | "unreadable" | "database" | "elsewhere";
/**
 * `lunafold first-look --projects`: what syncs as one in a folder that setup may link, the last used first: repositories
 * (worktrees with theirs), and folders directly below it with a file or a session outside of one.
 */
export interface FolderProjects {
  projects: { path: RelPath; name: string; lastUsedAt: TimestampMs | null }[];
  /** Projects that are not in the list. */
  more: number;
  /** Absent: the time was over before the whole folder was seen, so there can be more. */
  complete?: true;
}

// ---------------------------------------------------------------------------------------------
// jobs.json
// ---------------------------------------------------------------------------------------------

import type { JobElsewhere, JobFrom, JobId, JobRef, JobView } from "./jobs.ts";
import type { KeyOrder, KeyOrderResult, MachinePower, NoPlan, OffOrder, OffState, PowerAdopted, PowerOrder, PowerOrderResult, PowerReport, PowerServer } from "./power.ts";
export * from "./jobs.ts";
import type { SleepingFeature } from "./launch.ts";
export * from "./launch.ts";
import type { JobStartRequest } from "./job-start.ts";
export * from "./job-start.ts";
import type { Ask16 } from "./job-signed.ts";
import type { Signed } from "./signed.ts";
export * from "./job-signed.ts";

// ---------------------------------------------------------------------------------------------
// stream.json: shared shapes
// ---------------------------------------------------------------------------------------------

export type MsgId = string;
export type SessionState = "idle" | "running" | "awaiting_permission" | "handoff" | "paused" | "error";
export type HolderState = "idle" | "running" | "awaiting_permission";
/** What waits in a terminal and can be answered only there (push.md §4); read an unknown value as `permission`. */
export type TerminalAsk = "permission" | "question" | "plan";
/** What the holder did with the cut reply it was granted: there is nothing (more) to go on with (handoff.md §11 rule 5). */
export type CutReply = "done";
export type PausedReason =
  | "laptop_away"
  | "machine_not_configured"
  | "machine_start_failed"
  | "machine_offline"
  | "agent_auth_missing"
  | "state_unavailable"
  | "open_in_stale_terminal"
  | "space_too_large"
  | "agent_auth_failed"
  | "input_timeout"
  | "budget_exceeded"
  | "trust_needed"
  | "agent_not_available";
export type ErrorReason =
  | "resume_failed"
  | "session_not_found"
  | "sync_timeout"
  | "agent_start_failed"
  | "agent_crashed"
  | "install_failed"
  | "create_failed"
  | "internal";
export type Where = "laptop" | "cloud" | "none";
export type RunnerKind = "tui" | "acp";
export type StateSync = "metadata" | "partial" | "full";
export type LeaseStatus = "granted" | "active" | "revoking";
/** `mode_change` and `return_to_laptop`, here and below, come only from a router older than D-450. */
export type GrantReason = "prompt" | "new_session" | "handoff" | "return_to_laptop" | "bring_back" | "mode_change" | "tui_request" | "retry";
export type RevokeReason = "mode_change" | "bring_back" | "return_to_laptop" | "resize" | "stop" | "owner";
export type TurnState = "idle" | "mid_turn" | "awaiting_permission" | "unknown";
export type ContinuationReason =
  | "sleep"
  | "lease_expired"
  | "mode_change"
  | "bring_back"
  | "return_to_laptop"
  | "self_fence"
  | "resize"
  | "shutdown"
  | "owner"
  | "agent_restarted"
  | "input_timeout"
  | "none";
export type TurnEndReason =
  | "end_turn"
  | "max_tokens"
  | "max_turn_requests"
  | "refusal"
  | "cancelled"
  | "error"
  | "interrupted"
  | "handoff"
  | "lease_lost"
  | "unknown";
/**
 * `agent_mode`: the device applies `session.set_mode` (D-143); the router asks no other device. `owner_yes`: it checks the
 * owner's yes itself (auth.md §4.5); the router gives a mode of OWNER_YES_MODES to no other device (D-379). `power`: it
 * knows the messages of a stop and a start (power.md §10); the router sends them to no other device. `setup_sync`: a
 * computer merges the setup of the others, and any device reads the lists of each computer (state.md §13.7, D-875).
 * `ports`: a machine reports its listening ports and answers forwarded connections; `forwards`: a laptop opens them
 * (stream.md §12). `data`: it has big files (data-moves.md §2); the router tells no other device of them. `values`: a
 * computer that seals environment files for the owner's other computers (values.md §10).
 */
export type Capability =
  | "acp"
  | "tui_hooks"
  | "wrapper"
  | "prompt_injection"
  | "sleep_events"
  | "agent_mode"
  | "owner_yes"
  | "power"
  | "agents"
  | "setup_sync"
  | "ports"
  | "forwards"
  | "data"
  | "values"
  | "jobs"
  | "job_start"
  | "data_relay"
  | "keep_here";
/** `hello.setup` of a machine: `running` until the runner's start-up set-up has ended (machine.md §1.5, D-133). */
export type SetupState = "running" | "done";
/** `sessions`, `status` or `files:<namespace>`. */
export type Topic = "sessions" | "status" | `files:${NamespaceId}`;
/** namespace → seq */
export type SeqMap = { [namespace: string]: Seq };

export interface Lease {
  sessionId: SessionId;
  holderDeviceId: DeviceId;
  epoch: number;
  kind: RunnerKind;
  status: LeaseStatus;
  grantedAt: TimestampMs;
  expiresAt: TimestampMs;
}
export interface HeldLease {
  sessionId: SessionId;
  epoch: number;
}
export interface LeaseRenewal {
  sessionId: SessionId;
  epoch: number;
  ok: boolean;
  expiresAt: TimestampMs | null;
}
export interface TranscriptRef {
  version: number;
  size: Bytes;
  contentId: Sha256;
  /** Who wrote this version; only in the answer to `lease.request`. */
  deviceId?: DeviceId;
}
export interface ResumeFrom {
  agentSeq: Seq;
  spaceSeqs: SeqMap;
  transcript: TranscriptRef | null;
}
export interface Continuation {
  needed: boolean;
  reason: ContinuationReason;
  turnState: TurnState;
  turnId: TurnId | null;
  cutAt: TimestampMs | null;
  fromDeviceId: DeviceId | null;
  /** False: the releasing holder ran out of budget before its space changes were committed (handoff.md §2.1 R4). */
  spaceComplete?: boolean;
  /** First 100 of: the cut turn's touched space paths when the release flush did not finish, plus the flush's conflict-copy, lock-blocked and never sent paths (handoff.md §2.1 R4). */
  pendingPaths?: RelPath[];
  /** Only with `needed: true`: the message the agent was writing when its reply was cut and keeps in no file (handoff.md §11 rule 12). */
  cutText?: string;
  /** The message whose reply was cut (D-604): the router fills it in, and `turnId` is then the reply that first began with it (handoff.md §11 rule 2). */
  prompt?: QueuedPrompt;
  /** Only with `needed: true`: the system of `fromDeviceId` (D-865), which the router fills in (handoff.md §11 rule 13). */
  fromOs?: Os;
}
export interface PromptSource {
  kind: "web_session" | "device" | "admin";
  id: string;
}
/** ACP text block, or an image block whose bytes were offloaded: `data: ""`, `uri: "lunafold-blob:<sha256>"`. */
export type PromptContentBlock = AcpTextContent | (AcpImageContent & { data: ""; uri: string });
export interface QueuedPrompt {
  promptId: PromptId;
  content: PromptContentBlock[];
  from: PromptSource;
  queuedAt: TimestampMs;
  state: "queued" | "delivering";
  /** Epoch whose holder acked the delivery, with `deliveredAt` (modes.md §7). */
  deliveredEpoch?: number;
  deliveredAt?: TimestampMs;
}
export interface SessionUsage {
  used: number;
  size: number;
  costUsd: number | null;
}
export interface SessionAttached {
  deviceId: DeviceId;
  kind: "tui";
  wrapped: boolean;
  since: TimestampMs;
}
export interface SessionSummary {
  sessionId: SessionId;
  agent: AgentKind;
  spaceId: SpaceId;
  cwd: RelPathOrRoot;
  title: string | null;
  state: SessionState;
  /** Non-null when state is `paused`. */
  pausedReason: PausedReason | null;
  /** Non-null when state is `error`. */
  errorReason: ErrorReason | null;
  errorMessage?: string | null;
  where: Where;
  kind: RunnerKind | null;
  runnerDeviceId: DeviceId | null;
  lease: Lease | null;
  epoch: Epoch;
  lastHolderDeviceId: DeviceId | null;
  attached: SessionAttached | null;
  queueLength: Count;
  pendingInputs: Count;
  lastSeq: Seq;
  stateSync: StateSync;
  stateBytes: Bytes | null;
  pinned: boolean;
  archived: boolean;
  createdAt: TimestampMs | null;
  updatedAt: TimestampMs;
  lastActivityAt: TimestampMs;
  createdFrom: SessionRequestId | null;
  usage: SessionUsage | null;
  agentModeId: string | null;
  /** Device whose `session.register` created the session; absent for `session.create` sessions (modes.md §5.3 rule c). */
  registeredByDeviceId?: DeviceId;
  /** True when the session's place is the cloud machine and "Switch to laptop" would move it to its present home laptop now (modes.md §4.1); absent means false. */
  canSwitchToLaptop?: boolean;
  /** While `paused`: the other device that would take the session now, for `run-on` ("Continue on <name>", modes.md §4.1); absent when none would. */
  continueOn?: DeviceId;
  /** True while a move to the laptop waits for the running reply to end (a pending `turn_end` revoke, reason `bring_back`); absent means false. */
  switchAtTurnEnd?: boolean;
  /** The device the owner picked, while that move waits for the running reply to end (a pending `turn_end` revoke, modes.md §4.1); absent when none does. */
  moveAtTurnEnd?: DeviceId;
  /** True when `POST /v1/sessions/{id}/agent-mode` would be taken now (files-api.md §10.9, D-143); absent means false. */
  canSetAgentMode?: boolean;
  /** The mode the owner picked that no agent runs in yet: it goes to the session's next runner before the prompt (D-143); in `lease.granted` also when `agentModeId` names it (stream.md §7.1); absent means none. */
  wantedAgentModeId?: string;
  /** Only with `awaiting_permission`: the answer can be given only in the session's terminal (push.md §4). */
  terminalAsk?: TerminalAsk;
  /** The project of the folder the session was started in (state.md §17.4); absent from a router older than projects. */
  projectId?: ProjectId;
  /** The first session of the conversation, once its agent was changed (handoff.md §13); absent: a conversation of its own. */
  conversationId?: SessionId;
  /** The session before this one in the conversation. */
  continues?: SessionId;
  /** The session after this one: this one is not the current one, gets no lease and stands in no list. */
  continuedBy?: SessionId;
  /** A change of the agent that waits or runs, or the last one that failed (handoff.md §13). */
  agentChange?: AgentChange;
}
export interface AgentChange {
  agent: AgentKind;
  /**
   * `waiting`: for the running reply to end, or for the owner to trust the folder. `starting`: the new agent has not
   * answered yet. `failed`: this session goes on as before.
   */
  state: "waiting" | "starting" | "failed";
  at: TimestampMs;
  /** Only with `starting`: the new agent gets the message once the project is ready there (environment.md §10.1). */
  project?: true;
  /** Only with `failed`. */
  error?: ErrorBody;
}
export interface PendingPermission {
  requestId: PermissionRequestId;
  toolCall: AcpToolCallUpdate;
  options: AcpPermissionOption[];
  requestedAt: TimestampMs;
  seq: number;
}
export interface PendingElicitation {
  requestId: ElicitationRequestId;
  message: string;
  requestedSchema: AcpElicitationSchema;
  toolCallId: string | null;
  requestedAt: TimestampMs;
  seq: number;
}
export interface CurrentTurn {
  turnId: TurnId;
  startedAt: TimestampMs;
  promptId: PromptId | null;
}
export interface SessionDetail extends SessionSummary {
  queue: QueuedPrompt[];
  permissions: PendingPermission[];
  elicitations: PendingElicitation[];
  currentTurn: CurrentTurn | null;
  agentModes: AcpSessionModeState | null;
  availableCommands: AcpAvailableCommand[] | null;
  configOptions: AcpSessionConfigOption[] | null;
  /** Set while the session waits for the owner to trust its folder (`pausedReason: trust_needed`, agents.md §3.9, D-348). */
  trust?: TrustCard;
}
/** Field omitted = unchanged; null = cleared. */
export interface SessionSnapshot {
  usage?: SessionUsage | null;
  agentModes?: AcpSessionModeState | null;
  availableCommands?: AcpAvailableCommand[] | null;
  configOptions?: AcpSessionConfigOption[] | null;
  title?: string | null;
}
export interface RegistrationAttached {
  kind: "tui";
  wrapped: boolean;
  pid: number | null;
}
export interface SessionRegistration {
  sessionId: SessionId;
  agent: AgentKind;
  spaceId: SpaceId;
  cwd: RelPathOrRoot;
  title: string | null;
  createdAt: TimestampMs | null;
  updatedAt: TimestampMs;
  kind: RunnerKind;
  attached: RegistrationAttached | null;
  stateSync: StateSync;
  stateBytes: Bytes | null;
  /** This device has a part of the session that the router lacks (state.md §2.5, modes.md §4). */
  behind?: true;
  /** Only beside `behind`: that part is files of the project alone, and the router has the whole conversation. */
  filesOnly?: true;
  requestId?: SessionRequestId | null;
  /** The folder the session was started in, when `cwd` is in a folder below it (state.md §17.4). */
  startCwd?: RelPathOrRoot;
  /**
   * What the folder's own files can run (agents.md §3.9): the list a session.create started with, an empty one too, and
   * on a laptop the list of a folder the agent itself trusts there (D-345).
   */
  trust?: FolderTrust;
}
/** Folder trust (agents.md §3.9, D-344): the kinds of thing a session folder's own files can make the agent run. */
export const TRUST_GROUPS = ["hooks", "mcp", "helpers", "env", "skills", "agents", "plugins", "approvals", "instructions", "setup", "values", "more"] as const;
export type TrustGroup = (typeof TRUST_GROUPS)[number];
/** One thing in a session folder's files that can run a command or reach a server; the name is a key or an event, never a value. */
export interface TrustItem {
  group: TrustGroup;
  /** At most `trustNameMaxChars` characters. */
  name: string;
  /** SHA-256 of [group, folder, name, value] as JSON with sorted keys; the folder that holds the file, in the space. */
  digest: Sha256;
  /** Only on an item of group `values`: the project's folder in the space (values.md §5.6). */
  root?: RelPathOrRoot;
}
/** What a device lists for a session folder: `session.create_failed {trust_required}` details, `session.trust_needed`, a registration. */
export interface FolderTrust {
  /** At most `trustItemsMax`. */
  items: TrustItem[];
  /** The agent itself trusts the folder on that device. */
  agentTrusted: boolean;
}
/** What the router's records hold for a device: `session.create` and `lease.granted` trust. */
export interface TrustGrant {
  /** The digests trusted anywhere in the space, at most `trustGrantItemsMax`; for a laptop only those from lists of laptops. */
  items: Sha256[];
  /** The router holds a record of the session's folder or a parent. */
  known: boolean;
}
/** Title of the canonical notice a holder sends when a reply it continues runs commands of its folder that nobody trusted there. */
export const TRUST_NOTICE_TITLE = "New in this folder";
export interface NamespaceSyncStatus extends SyncDetails {
  namespace: NamespaceId;
  appliedSeq: Seq;
  pendingUploads: Count;
  pendingDownloads: Count;
  lastError: ErrorBody | null;
  /** Absent when nothing waits. */
  waiting?: SyncWaiting;
  /** By the rule of config.md §3 (D-680); absent from a device of before it, whose "idle" proves nothing. */
  state?: SyncState;
  /** The last moment it was connected and level. */
  lastSyncAt?: TimestampMs;
  /** The projects that a server has (server-projects.md §1), sorted. Absent: it has everything. Empty: it has none. */
  projects?: RelPathOrRoot[];
}
/** The first copies that wait on a device, for the router's room or its free day (stream.md §7.6). */
export interface SyncWaiting {
  bytes: Bytes;
  files: Count;
  for: "room" | "day";
  /** When the used-up day ends; only with `day`. */
  until?: TimestampMs;
  /** The projects that wait, and files that wait alone (`""`: the linked folder itself), the largest first, at most `syncProblemsMax`. */
  names?: RelPathOrRoot[];
  /** Those that are not in `names`. */
  more?: Count;
}
export interface DeviceSyncStatus {
  state: SyncState;
  namespaces: NamespaceSyncStatus[];
  guards: LocalGuard[];
}
/** A graphics card from NVIDIA, AMD or Intel, by its maker's own name ("NVIDIA GeForce RTX 4090"; stream.md §7.6, D-1165). */
export interface HardwareGpu {
  model: string;
  vramBytes?: Bytes;
}
/** What a device is made of (stream.md §7.6, D-610): a field that is absent is not known, or there is none. Text from outside. */
export interface Hardware {
  cpus?: number;
  cpuModel?: string;
  memoryBytes?: Bytes;
  /** The size of the disk that holds the linked folder. */
  diskBytes?: Bytes;
  gpus?: HardwareGpu[];
  xcode?: true;
}
export type GpuState = "setting_up" | "restarting" | "ready" | "restart" | "unavailable" | "off";
/** How far the setup of a server's graphics card is (stream.md §7.6, machine.md §7.11). Text from outside. */
export interface GpuReport {
  state: GpuState;
  /** machine.md §7.2 and §7.11; readers accept unknown ones. */
  reason?: string;
  maker: "nvidia" | "amd";
  card: string;
  count: number;
  /** Of the first card, in MiB. */
  memoryMb?: number;
  driver?: string;
  /** The newest major version of CUDA that the driver runs. */
  cuda?: number;
  /** For the owner. */
  line: string;
  /** Only with the state `restart`: who may restart the server. */
  restart?: "now" | "owner";
  /** Since when it is so. */
  at: TimestampMs;
}
export interface DeviceRuntimeStatus {
  sync: DeviceSyncStatus;
  agents: AgentAuthStatus[];
  diskFreeBytes: Bytes | null;
  uptimeS: number;
  /** The jobs of this device (jobs.md §10): empty with none, absent until it read them once. */
  jobs?: JobRef[];
  /** A signed ReportText, in the place of `jobs` (jobs.md §15.6). */
  report?: Signed;
  warnings: Warning[];
  hardware?: Hardware;
  /** Of a server with a GPU; absent while nobody knows. */
  gpu?: GpuReport;
  /** Of a server (power.md §10.1). */
  power?: PowerReport;
  /** Of a laptop: the servers that it has adopted, all of them. */
  powers?: PowerAdopted[];
  /** Of a computer that joined, until everything was back once (state.md §13.8). */
  restore?: RestoreReport;
  /** From a machine with capability `ports`; absent while the runner has not read them yet (machine.md §1.9). */
  ports?: ListeningPort[];
  /** From a computer with capability `keep_here`: how many folders it keeps that the router has no row of (keep-here.md §5). */
  keptHere?: number;
}
/** How many are here, of how many, and the bytes still to come. */
export interface RestoreCount {
  here: number;
  all: number;
  bytes: Bytes;
}
export type RestoreState = "coming" | "go_on" | "work_here" | "everything";
/** What is back on a computer that joined (stream.md §7.6); without counts until the router's lists were read. */
export interface RestoreReport {
  state: RestoreState;
  projects?: RestoreCount;
  /** Without those that run on another machine. */
  sessions?: RestoreCount;
  setup?: RestoreCount;
  tools?: RestoreCount;
  /** The projects in use whose tools and packages are here (environment.md §11.6). */
  ready?: RestoreCount;
  /** Subagent files still to come. */
  restBytes?: Bytes;
  /** Until everything is back; absent without a steady speed. */
  leftMs?: number;
  /** The session to go on with: the newest one that can come. `here`: what it needs to go on is here. */
  last?: { sessionId: SessionId; here?: true };
  /** Something stays away: `lunafold back` names it on that computer. */
  cannot?: true;
}
/** A port that a program of the agents' user listens on (stream.md §7.8). All but `port` are labels. */
export interface ListeningPort {
  port: Port;
  /** Name of the program's file: `node`. */
  program: string | null;
  /** The space and the folder in it that the program runs in; both null outside every space. */
  spaceId: SpaceId | null;
  cwd: RelPathOrRoot | null;
}
export interface PathProfile {
  home: AbsPath;
  /** spaceId → absolute root on this device. */
  spaces: { [spaceId: string]: AbsPath };
  tmpRoot: AbsPath;
  claudeConfigDir: AbsPath;
  uid: number;
}

// ---------------------------------------------------------------------------------------------
// stream.json: messages
// ---------------------------------------------------------------------------------------------

export interface Envelope<T extends string> {
  v: typeof PROTOCOL_VERSION;
  type: T;
  id?: MsgId;
  ts: TimestampMs;
}
/** A message that expects an `ack` carries `id`. */
type Acked<T extends string> = Envelope<T> & { id: MsgId };
/** A message that is never acked must not carry `id`. */
type Unacked<T extends string> = Envelope<T> & { id?: never };

export interface PingMsg {
  v: typeof PROTOCOL_VERSION;
  type: "ping";
}
export interface PongMsg {
  v: typeof PROTOCOL_VERSION;
  type: "pong";
}
export type AckMsg = Unacked<"ack"> & { replyTo: MsgId; result?: JsonObject };
export type ErrorMsg = Unacked<"error"> & {
  replyTo?: MsgId;
  code: ErrorCode;
  message: string;
  retryable: boolean;
  retryAfterMs?: number;
  details?: JsonObject;
};
export type DeviceHelloMsg = Acked<"hello"> & {
  /** New ULID per daemon/runner process start (stream.md §5.1). */
  instanceId: Ulid;
  /** The same for every process of one running system; absent when the device cannot tell (stream.md §4.1, D-403). */
  bootId?: string;
  role: DeviceKind;
  appVersion: Semver;
  os: Os;
  arch: Arch;
  agents: AgentAuthStatus[];
  paths: PathProfile;
  /** Null from laptops; the machine's effective path mode otherwise. */
  pathMode: PathMode | null;
  capabilities: Capability[];
  /** The leases this process holds; a grant named here counts as acked (modes.md §5.4, D-404). */
  held: HeldLease[];
  heads: SeqMap;
  /** From machines; absent means `done`. */
  setup?: SetupState;
  /** The public half of this device's seal key (values.md §3.1, §10.1); absent when it has none. */
  sealKey?: string;
  /** From laptops: why this one takes no values by itself (values.md §10.4); absent when it does. */
  valuesApart?: ValuesApart;
};
/**
 * In place of `welcome`, then close 4403: another computer is connected with this identity and keeps it (D-403). A
 * machine exchanges the code with `POST /v1/enroll` for its own identity; a laptop gets none and stops.
 */
export type DeviceCopiedMsg = Unacked<"device.copied"> & {
  replyTo: MsgId;
  /** The name of the device whose identity this is. */
  deviceName: DeviceName;
  enrollmentCode: EnrollmentCode | null;
  /** Null when `enrollmentCode` is. */
  expiresAt: TimestampMs | null;
};
export type DeviceWelcomeMsg = Unacked<"welcome"> & {
  replyTo: MsgId;
  deviceId: DeviceId;
  deviceName: DeviceName;
  kind: DeviceKind;
  deploymentId: DeploymentId;
  serverTime: TimestampMs;
  protocol: typeof PROTOCOL_VERSION;
  routerVersion: Semver;
  settings: Settings;
  caps: Caps;
  spaces: Space[];
  leases: Lease[];
  heads: SeqMap;
  laptopPaths: PathProfile | null;
  /** This router keeps the records of big files (data-moves.md §2). Absent: every file is an ordinary one. */
  data?: true;
  /** Absent from an older router: the device keeps what it holds (auth.md §4.5). */
  owner?: OwnerProof;
  /** Only for a device with capability `keep_here`; handled before it sends anything (keep-here.md §6). */
  kept?: KeptList;
  /** Only for a server: the person said yes to the whole folder there. Without it a server does nothing (whole-folder.md §1). */
  wholeFolder?: true;
};
export type PresenceSleepingMsg = Acked<"presence.sleeping"> & {
  reason: "system_sleep" | "shutdown" | "user";
  flushBudgetMs: number;
};
export type PresenceAwakeMsg = Acked<"presence.awake">;
/** From laptops: whether somebody used this computer within `notifyTouchedMs` (push.md §4). */
export type PresenceOwnerMsg = Acked<"presence.owner"> & { active: boolean };
export type DeviceStatusMsg = Unacked<"device.status"> & { status: DeviceRuntimeStatus };
/** `owner` as in DeviceWelcomeMsg. */
export type SettingsChangedMsg = Unacked<"settings.changed"> & { settings: Settings; caps: Caps; owner?: OwnerProof };
export type SyncHeadMsg = Unacked<"sync.head"> & { namespace: NamespaceId; seq: Seq };
export type LeaseRequestMsg = Acked<"lease.request"> & {
  sessionId: SessionId;
  kind: RunnerKind;
  reason: "tui_prompt" | "tui_started" | "local_new" | "local_resume";
  /** With `tui_prompt`: the person sent the message again after a refusal with `why: behind` (modes.md §6). */
  anyway?: true;
};
export type LeaseGrantedMsg = Acked<"lease.granted"> & {
  lease: Lease;
  reason: GrantReason;
  resumeFrom: ResumeFrom | null;
  continuation: Continuation | null;
  /** Jobs of the session on other devices, from their last lists (jobs.md §10). No router sends it yet. */
  jobs?: JobElsewhere[];
  session: SessionSummary;
  /**
   * What the router's records hold for this device; absent with none. A grant that continues a cut reply never waits for
   * trust; any other starts a new agent, and the holder may answer `session.trust_needed` (agents.md §3.9, D-345, D-348).
   */
  trust?: TrustGrant;
  /** The owner's pick for this session among OWNER_YES_MODES; absent for every other mode (modes.md §6.1, D-374). */
  pickedModeId?: string;
};
export type LeaseRenewMsg = Acked<"lease.renew"> & { leases: HeldLease[] };
export type LeaseRevokeMsg = Acked<"lease.revoke"> & {
  sessionId: SessionId;
  epoch: number;
  reason: RevokeReason;
  when: "now" | "turn_end";
  /** Null when `when` is `turn_end`. */
  deadlineMs: number | null;
  /** The agent that goes on with the conversation (handoff.md §13). */
  agent?: AgentKind;
};
export type LeaseReleaseMsg = Acked<"lease.release"> & {
  sessionId: SessionId;
  epoch: number;
  continuation: Continuation;
  resumeFrom: ResumeFrom;
};
export type LeaseLostMsg = Unacked<"lease.lost"> & {
  sessionId: SessionId;
  epoch: number;
  reason: "expired" | "superseded" | "device_revoked";
};
/** A pending `lease.revoke {when: turn_end}` is withdrawn; the holder keeps the lease (stream.md §7.2). */
export type LeaseRevokeCancelMsg = Acked<"lease.revoke_cancel"> & { sessionId: SessionId; epoch: number };
export type SessionRegisterMsg = Acked<"session.register"> & { session: SessionRegistration };
export type SessionStateMsg = Acked<"session.state"> & {
  sessionId: SessionId;
  epoch: number;
  state: HolderState;
  turnId: TurnId | null;
  snapshot: SessionSnapshot | null;
  /** Only with `awaiting_permission`, and only when the router has no request for it (push.md §4). */
  terminalAsk?: TerminalAsk;
  /** Only with `idle` (handoff.md §2.2 A6). */
  cutReply?: CutReply;
};
export type SessionEventsMsg = Acked<"session.events"> & {
  sessionId: SessionId;
  epoch: number;
  events: CanonicalEventInput[];
};
export type SessionEphemeralMsg = Unacked<"session.ephemeral"> & {
  sessionId: SessionId;
  epoch: number;
  events: EphemeralEvent[];
};
export type SessionCreateMsg = Acked<"session.create"> & {
  requestId: SessionRequestId;
  agent: AgentKind;
  spaceId: SpaceId;
  cwd: RelPathOrRoot;
  /** The router always names one; null, from an older router, means DEFAULT_SESSION_MODE (stream.md §5, D-341). */
  agentModeId: string | null;
  lease: Lease;
  prompt: QueuedPrompt | null;
  /** What the router's records hold for this device; absent with none. The device starts only when it covers its list (D-344). */
  trust?: TrustGrant;
  /** The session goes on with the conversation of another one (handoff.md §13); absent for a new conversation. */
  handoverFrom?: HandoverFrom;
};
/** Start this command once its folder is ready (jobs.md §13). The answer is a JobStartResult. */
export type JobStartMsg = Acked<"job.start"> &
  Omit<JobStartRequest, "agent"> & {
    jobId: JobId;
    /** Made by the router from the caller's token. */
    from: JobFrom;
    /** Only to a server; absent when the router holds no record for it. */
    trust?: TrustGrant;
  };
/** Begins every handover (agent-profiles.md §7): what starts with it in a transcript is not the owner's. */
export const HANDOVER_START = "Lunafold, the program that runs you here, hands you ";
/** One session of a conversation, for the agent that goes on with it. */
export interface HandoverStint {
  agent: AgentKind;
  sessionId: SessionId;
  /** As in ResumeFrom; null when nothing was said. */
  transcript: TranscriptRef | null;
}
export interface HandoverFrom extends HandoverStint {
  /** As in ResumeFrom: the files that the last agent left. The device waits for them before the new one starts. */
  spaceSeqs?: SeqMap;
  /** Its last reply was cut; absent means false. */
  cut?: boolean;
  /** Files of the cut reply whose latest changes the new agent's device may not have (at most `pendingPathsMax`); absent: none. */
  pendingPaths?: RelPath[];
  /** The sessions of the same conversation before it, the first one first; absent: none. */
  earlier?: HandoverStint[];
}
export type SessionCreateFailedMsg = Acked<"session.create_failed"> & { requestId: SessionRequestId; error: ErrorBody };
/**
 * Holder → router: the agent of a granted session was not started, since its folder lists commands that the grant's
 * trust does not cover. The session waits as `paused(trust_needed)`, and the holder releases the lease (D-348).
 */
export type SessionTrustNeededMsg = Acked<"session.trust_needed"> & { sessionId: SessionId; epoch: number; trust: FolderTrust };
export type SessionPromptMsg = Acked<"session.prompt"> & { sessionId: SessionId; epoch: number; prompt: QueuedPrompt };
export type SessionCancelMsg = Acked<"session.cancel"> & {
  sessionId: SessionId;
  epoch: number;
  reason: "owner" | "bring_back" | "mode_change";
  /** Only this reply is meant: a holder that runs another one by then acks and does nothing (D-684). */
  turnId?: TurnId;
};
/** Router → holder: put the session's agent into `agentModeId`; acked once the agent's own `session/set_mode` returned (D-143). */
export type SessionSetModeMsg = Acked<"session.set_mode"> & { sessionId: SessionId; epoch: number; agentModeId: string };
export type SessionPermissionResponseMsg = Acked<"session.permission_response"> & {
  sessionId: SessionId;
  epoch: number;
  requestId: PermissionRequestId;
  outcome: AcpRequestPermissionOutcome;
};
export type SessionElicitationResponseMsg = Acked<"session.elicitation_response"> & {
  sessionId: SessionId;
  epoch: number;
  requestId: ElicitationRequestId;
  response: AcpCreateElicitationResponse;
};
export type SessionUploadRequestMsg = Acked<"session.upload_request"> & { sessionId: SessionId; scope: "resume" | "full" };
export type DeviceDrainMsg = Acked<"device.drain"> & { reason: "resize" | "stop" | "update"; deadlineMs: number };
export type GuardResolvedMsg = Acked<"guard.resolved"> & {
  confirmationId: ConfirmationId;
  namespace: NamespaceId;
  decision: "confirmed" | "rejected" | "expired" | "failed";
  /** The commit seq when confirmed, else null. */
  seq: number | null;
};
export type LockChangedMsg = Unacked<"lock.changed"> & { namespace: NamespaceId; path: RelPathOrRoot; lock: Lock | null };
/** Something about environment values changed for this device: ask again (values.md §4.3). */
export type ValuesChangedMsg = Unacked<"values.changed">;
/** There is a newer list of machines, with the number `n` (trust.md §11.1). A hint: ask for it. */
export type TrustChangedMsg = Unacked<"trust.changed"> & { n: number };
/** A computer asks to join, or a step of a join is there (trust.md §15.2). It goes to every computer and page. */
export type JoinsChangedMsg = Unacked<"joins.changed">;
/** The server a sign-in is for; absent: the computer that gets the message (agents.md §3.12). */
export interface AgentSignInFor {
  deviceId: DeviceId;
  name: string;
}
/** Router → computer: open the agent's own sign-in there, on the owner's tap. */
export type AgentSignInMsg = Acked<"agent.sign_in"> & { agent: AgentKind; methodId: string; forDevice?: AgentSignInFor };
/** Router → computer: end the sign-in that runs there for this agent; nothing happens when none does. */
export type AgentSignInCancelMsg = Acked<"agent.sign_in_cancel"> & { agent: AgentKind; forDevice?: AgentSignInFor };
/** `removed`: machines in this laptop's `powers` that the owner removed (power.md §13). */
export type MachinePlansMsg = Unacked<"machine.plans"> & { servers: PowerServer[]; removed?: DeviceId[] };
export type MachinePowerMsg = Acked<"machine.power"> & { order: PowerOrder };
export type MachinePowerResultMsg = Acked<"machine.power_result"> & { result: PowerOrderResult };
export type MachineKeyMsg = Acked<"machine.key"> & { order: KeyOrder };
export type MachineKeyResultMsg = Acked<"machine.key_result"> & { result: KeyOrderResult };
export type DevicePoweroffMsg = Acked<"device.poweroff"> & { order: OffOrder };
export type DevicePoweroffStateMsg = Acked<"device.poweroff_state"> & { state: OffState };
/** Every forward that names this device; it replaces the device's list (stream.md §12.1). */
export type ForwardsChangedMsg = Unacked<"forwards.changed"> & { forwards: Forward[]; pausedUntil: TimestampMs | null };
/** All closed folders for this device (keep-here.md §6). `rev` only grows. */
export interface KeptList {
  rev: number;
  folders: KeptFolder[];
}
export type FolderKeptMsg = Unacked<"folder.kept"> & KeptList;
/** A page asks this computer to keep a project; the ack's result is a KeepAnswer (files-api.md §6.2). */
export type FolderKeepMsg = Acked<"folder.keep"> & { spaceId: SpaceId; path: RelPath };
/** The forward's laptop listens on `localPort` for it (stream.md §12.4). */
export type ForwardListeningMsg = Acked<"forward.listening"> & { forwardId: ForwardId; localPort: Port };
// Big files (data-moves.md §3): the fields of each are in data-moves.ts. The answers are DataSaid, DataHoldResult and DataTransferResult.
export type DataSayMsg = Acked<"data.say"> & DataSay;
export type DataHoldMsg = Acked<"data.hold"> & DataHold;
export type DataReportMsg = Acked<"data.report"> & DataReport;
export type DataMovedMsg = Acked<"data.moved"> & DataMoved;
export type DataChangedMsg = Acked<"data.changed"> & DataChanged;
/** Another machine asks which stamps this device knows (state.md §18.10). The answer is `{answer: Signed}`. */
export type StateCompareMsg = Acked<"state.compare"> & CompareRequest;
export type DataTransferMsg = Acked<"data.transfer"> & DataTransferOrder;
export type DataCancelMsg = Acked<"data.cancel"> & DataCancel;
export type DataOnlyMsg = Acked<"data.only">;
/** A part of a job's output (jobs.md §12): one of `tail`, `from` and `find`. `for`: "owner", or the session of a machine's question. The answer is a JobReadResult. */
export type JobReadMsg = Acked<"job.read"> & { jobId: JobId; for: string; tail?: Bytes; from?: Bytes; find?: string; waitMs?: number; ask?: Ask16 };
/** End this job. The answer is a JobStopResult. */
export type JobStopMsg = Acked<"job.stop"> & { jobId: JobId; for: string };
/** The masked end of a job's output, for the time when its device cannot be asked. */
export type JobEndedMsg = Acked<"job.ended"> & { jobId: JobId; sessionId?: SessionId; from: Bytes; size: Bytes; text: string };
/** Where the big files of a space are has changed: the page asks for the view again. */
export type DataViewChangedMsg = Unacked<"data.view_changed"> & DataViewChanged;

export type ViewerHelloMsg = Acked<"hello"> & { appVersion: Semver; topics?: Topic[] };
export type ViewerWelcomeMsg = Unacked<"welcome"> & {
  replyTo: MsgId;
  serverTime: TimestampMs;
  protocol: typeof PROTOCOL_VERSION;
  routerVersion: Semver;
  deploymentId: DeploymentId;
  webSessionId: WebSessionId;
  caps: Caps;
};
export type SubscribeMsg = Acked<"subscribe"> & { topics: Topic[] };
export type UnsubscribeMsg = Acked<"unsubscribe"> & { topics: Topic[] };
export type SessionSubscribeMsg = Acked<"session.subscribe"> & { sessionId: SessionId; sinceSeq: Seq };
export type SessionUnsubscribeMsg = Acked<"session.unsubscribe"> & { sessionId: SessionId };
/** What the page shows and when it was touched, so that no push goes out for what the owner looks at (push.md §2, §4). */
export type ViewerScreenMsg = Unacked<"viewer.screen"> & {
  /** The session on the screen; null when the page shows none. */
  sessionId: SessionId | null;
  visible: boolean;
  /** Ms from the last touch of this page to this message. */
  touchedAgoMs: number;
};
export type SessionsChangedMsg = Unacked<"sessions.changed"> & {
  sessions: SessionSummary[];
  removed: SessionId[];
  /** Only on the snapshot pages after subscribe; done on the last page; absent on live changes. */
  snapshot?: ReplayInfo;
  /**
   * Every session request that waits for its owner (its folder's trust, D-344, or a pause that rings, push.md §1), or
   * that failed and was not closed by its owner yet: on the last snapshot page, and whenever that list changed. Absent,
   * it did not.
   */
  requests?: SessionRequest[];
};
/** All projects of one space, after a subscribe to `sessions` and after every change: it replaces what the page holds. `kept`: its closed folders (keep-here.md §5). */
export type ProjectsChangedMsg = Unacked<"projects.changed"> & { spaceId: SpaceId; projects: Project[]; kept?: KeptFolder[] };
export type StatusChangedMsg = Unacked<"status.changed"> & { status: DeploymentStatus };
export type FilesChangedMsg = Unacked<"files.changed"> & { namespace: NamespaceId; seq: Seq };
export type FilesConflictMsg = Unacked<"files.conflict"> & {
  namespace: NamespaceId;
  path: RelPath;
  originalPath: RelPath;
  deviceName: string;
  at: TimestampMs;
};
export type SessionChangedMsg = Unacked<"session.changed"> & { session: SessionDetail };
export interface ReplayInfo {
  done: boolean;
}
export type SessionEventsViewerMsg = Unacked<"session.events"> & {
  sessionId: SessionId;
  events: CanonicalEvent[];
  replay: ReplayInfo | null;
};
export type SessionEphemeralViewerMsg = Unacked<"session.ephemeral"> & {
  sessionId: SessionId;
  afterSeq: Seq;
  events: EphemeralEvent[];
};

/** Ack `result` bodies. */
export interface LeaseRequestResult {
  lease: Lease;
  /** The stored conversation, for a terminal on a computer (modes.md §6); absent when none is stored. */
  transcript?: TranscriptRef;
}
export interface LeaseRenewResult {
  leases: LeaseRenewal[];
}
/** `{}` for a release of the current epoch; a missing result means the same. */
export interface LeaseReleaseResult {
  stale?: true;
}
export interface SessionRegisterResult {
  sessionId: SessionId;
  created: boolean;
}
/** A router older than `session.trust_needed` acks it with no result; the holder then sends `session.error`. */
export interface SessionTrustNeededResult {
  paused: boolean;
}
export interface SessionEventsResult {
  seqs: number[];
  lastSeq: Seq;
}
export interface SessionSubscribeResult {
  lastSeq: Seq;
  /** `sinceSeq` was ahead of `lastSeq` or below retention: drop the local copy and page from the start. */
  reset?: true;
}

/** Schema def name → `type` of every message in stream.json. */
export const MESSAGE_TYPES = {
  PingMsg: "ping",
  PongMsg: "pong",
  AckMsg: "ack",
  ErrorMsg: "error",
  DeviceHelloMsg: "hello",
  DeviceCopiedMsg: "device.copied",
  DeviceWelcomeMsg: "welcome",
  PresenceSleepingMsg: "presence.sleeping",
  PresenceAwakeMsg: "presence.awake",
  PresenceOwnerMsg: "presence.owner",
  DeviceStatusMsg: "device.status",
  SettingsChangedMsg: "settings.changed",
  SyncHeadMsg: "sync.head",
  LeaseRequestMsg: "lease.request",
  LeaseGrantedMsg: "lease.granted",
  LeaseRenewMsg: "lease.renew",
  LeaseRevokeMsg: "lease.revoke",
  LeaseReleaseMsg: "lease.release",
  LeaseLostMsg: "lease.lost",
  LeaseRevokeCancelMsg: "lease.revoke_cancel",
  SessionRegisterMsg: "session.register",
  SessionStateMsg: "session.state",
  SessionEventsMsg: "session.events",
  SessionEphemeralMsg: "session.ephemeral",
  SessionCreateMsg: "session.create",
  JobStartMsg: "job.start",
  SessionCreateFailedMsg: "session.create_failed",
  SessionTrustNeededMsg: "session.trust_needed",
  SessionPromptMsg: "session.prompt",
  SessionCancelMsg: "session.cancel",
  SessionSetModeMsg: "session.set_mode",
  SessionPermissionResponseMsg: "session.permission_response",
  SessionElicitationResponseMsg: "session.elicitation_response",
  SessionUploadRequestMsg: "session.upload_request",
  DeviceDrainMsg: "device.drain",
  GuardResolvedMsg: "guard.resolved",
  LockChangedMsg: "lock.changed",
  ValuesChangedMsg: "values.changed",
  TrustChangedMsg: "trust.changed",
  JoinsChangedMsg: "joins.changed",
  AgentSignInMsg: "agent.sign_in",
  AgentSignInCancelMsg: "agent.sign_in_cancel",
  MachinePlansMsg: "machine.plans",
  MachinePowerMsg: "machine.power",
  MachinePowerResultMsg: "machine.power_result",
  MachineKeyMsg: "machine.key",
  MachineKeyResultMsg: "machine.key_result",
  DevicePoweroffMsg: "device.poweroff",
  DevicePoweroffStateMsg: "device.poweroff_state",
  ForwardsChangedMsg: "forwards.changed",
  FolderKeptMsg: "folder.kept",
  FolderKeepMsg: "folder.keep",
  ForwardListeningMsg: "forward.listening",
  DataSayMsg: "data.say",
  DataHoldMsg: "data.hold",
  DataReportMsg: "data.report",
  DataMovedMsg: "data.moved",
  DataChangedMsg: "data.changed",
  DataTransferMsg: "data.transfer",
  DataCancelMsg: "data.cancel",
  DataOnlyMsg: "data.only",
  JobReadMsg: "job.read",
  StateCompareMsg: "state.compare",
  JobStopMsg: "job.stop",
  JobEndedMsg: "job.ended",
  ViewerHelloMsg: "hello",
  ViewerWelcomeMsg: "welcome",
  SubscribeMsg: "subscribe",
  UnsubscribeMsg: "unsubscribe",
  SessionSubscribeMsg: "session.subscribe",
  SessionUnsubscribeMsg: "session.unsubscribe",
  ViewerScreenMsg: "viewer.screen",
  SessionsChangedMsg: "sessions.changed",
  ProjectsChangedMsg: "projects.changed",
  StatusChangedMsg: "status.changed",
  FilesChangedMsg: "files.changed",
  FilesConflictMsg: "files.conflict",
  DataViewChangedMsg: "data.view_changed",
  SessionChangedMsg: "session.changed",
  SessionEventsViewerMsg: "session.events",
  SessionEphemeralViewerMsg: "session.ephemeral",
} as const;
export type MessageDefName = keyof typeof MESSAGE_TYPES;
export type MessageType = (typeof MESSAGE_TYPES)[MessageDefName];

/** Device → router frames on `/v1/ws/device`. */
export type DeviceToRouterMsg =
  | PingMsg
  | AckMsg
  | ErrorMsg
  | DeviceHelloMsg
  | PresenceSleepingMsg
  | PresenceAwakeMsg
  | PresenceOwnerMsg
  | DeviceStatusMsg
  | LeaseRequestMsg
  | LeaseRenewMsg
  | LeaseReleaseMsg
  | SessionRegisterMsg
  | SessionStateMsg
  | SessionEventsMsg
  | SessionEphemeralMsg
  | SessionCreateFailedMsg
  | SessionTrustNeededMsg
  | MachinePowerResultMsg
  | MachineKeyResultMsg
  | DevicePoweroffStateMsg
  | ForwardListeningMsg
  | DataSayMsg
  | DataHoldMsg
  | DataReportMsg
  | DataOnlyMsg
  | DataMovedMsg
  | JobEndedMsg;
/** Router → device frames on `/v1/ws/device`. */
export type RouterToDeviceMsg =
  | PongMsg
  | AckMsg
  | ErrorMsg
  | DeviceCopiedMsg
  | DeviceWelcomeMsg
  | SettingsChangedMsg
  | SyncHeadMsg
  | LeaseGrantedMsg
  | LeaseRevokeMsg
  | LeaseLostMsg
  | LeaseRevokeCancelMsg
  | SessionCreateMsg
  | JobStartMsg
  | SessionPromptMsg
  | SessionCancelMsg
  | SessionSetModeMsg
  | SessionPermissionResponseMsg
  | SessionElicitationResponseMsg
  | SessionUploadRequestMsg
  | DeviceDrainMsg
  | GuardResolvedMsg
  | LockChangedMsg
  | ValuesChangedMsg
  | TrustChangedMsg
  | JoinsChangedMsg
  | AgentSignInMsg
  | AgentSignInCancelMsg
  | MachinePlansMsg
  | MachinePowerMsg
  | MachineKeyMsg
  | DevicePoweroffMsg
  | ForwardsChangedMsg
  | FolderKeptMsg
  | FolderKeepMsg
  | DataChangedMsg
  | DataTransferMsg
  | DataCancelMsg
  | JobReadMsg
  | StateCompareMsg
  | JobStopMsg;
/** Viewer → router frames on `/v1/ws/view`. */
export type ViewerToRouterMsg = PingMsg | ViewerHelloMsg | SubscribeMsg | UnsubscribeMsg | SessionSubscribeMsg | SessionUnsubscribeMsg | ViewerScreenMsg;
/** Router → viewer frames on `/v1/ws/view`. */
export type RouterToViewerMsg =
  | PongMsg
  | AckMsg
  | ErrorMsg
  | ViewerWelcomeMsg
  | SessionsChangedMsg
  | ProjectsChangedMsg
  | StatusChangedMsg
  | TrustChangedMsg
  | JoinsChangedMsg
  | FilesChangedMsg
  | FilesConflictMsg
  | SessionChangedMsg
  | SessionEventsViewerMsg
  | SessionEphemeralViewerMsg;

// ---------------------------------------------------------------------------------------------
// stream.json: session events
// ---------------------------------------------------------------------------------------------

export const EVENT_TYPES = [
  "acp.update",
  "turn.started",
  "turn.ended",
  "permission.requested",
  "permission.resolved",
  "elicitation.requested",
  "elicitation.resolved",
  "handoff",
  "session.error",
  "retract",
] as const;
export type EventType = (typeof EVENT_TYPES)[number];
export type EventKey = string;
export interface BlobRef {
  sha256: Sha256;
  size: Bytes;
  contentType: "application/json";
}
export interface Truncation {
  originalBytes: Bytes;
  ref: BlobRef;
}
/** ACP update variants stored as canonical `acp.update` events. */
export const CANONICAL_SESSION_UPDATES = [
  "user_message_chunk",
  "agent_message_chunk",
  "agent_thought_chunk",
  "tool_call",
  "tool_call_update",
  "plan",
  "current_mode_update",
  "session_info_update",
  "usage_update",
  "compaction_update",
  "compaction_summary_chunk",
  "notice",
] as const satisfies readonly AcpSessionUpdateKind[];
/** ACP update variants relayed as ephemeral events. */
export const EPHEMERAL_SESSION_UPDATES = [
  "agent_message_chunk",
  "agent_thought_chunk",
  "tool_call",
  "tool_call_update",
  "plan",
  "usage_update",
  "current_mode_update",
  "session_info_update",
  "notice",
  "compaction_update",
  "compaction_summary_chunk",
] as const satisfies readonly AcpSessionUpdateKind[];
export type CanonicalSessionUpdate = AcpSessionUpdate & { sessionUpdate: (typeof CANONICAL_SESSION_UPDATES)[number] };
export type EphemeralSessionUpdate = AcpSessionUpdate & { sessionUpdate: (typeof EPHEMERAL_SESSION_UPDATES)[number] };
export type ResolvedBy = "viewer" | "terminal" | "runner" | "router";
export interface AcpUpdateData {
  update: CanonicalSessionUpdate;
  source: "transcript" | "runner";
  promptId: PromptId | null;
  recordUuid: string | null;
  truncated: Truncation | null;
}
export interface TurnStartedData {
  turnId: TurnId;
  promptId: PromptId | null;
  source: "viewer" | "terminal" | "continuation";
  /** Null for `terminal` turns, and for a message that is sent again: `promptId` names it (stream.md §8.3). */
  prompt: PromptContentBlock[] | null;
  /** A schedule or a loop of the agent started the reply, not the owner (push.md §1). */
  scheduled?: true;
  /**
   * The prompt that waits until its project is ready, `promptId` being null: it stays in the queue until this event comes
   * again with it as `promptId` (environment.md §10.1).
   */
  waits?: PromptId;
  truncated?: Truncation;
}
export interface TurnEndedData {
  turnId: TurnId;
  stopReason: TurnEndReason;
  error: ErrorBody | null;
}
export interface PermissionRequestedData {
  requestId: PermissionRequestId;
  toolCall: AcpToolCallUpdate;
  options: AcpPermissionOption[];
  source: "acp" | "tui_hook";
  truncated?: Truncation;
}
export interface PermissionResolvedData {
  requestId: PermissionRequestId;
  outcome: AcpRequestPermissionOutcome;
  by: ResolvedBy;
  principal: PrincipalRef | null;
}
export interface ElicitationRequestedData {
  requestId: ElicitationRequestId;
  message: string;
  requestedSchema: AcpElicitationSchema;
  toolCallId: string | null;
  truncated?: Truncation;
}
export interface ElicitationResolvedData {
  requestId: ElicitationRequestId;
  response: AcpCreateElicitationResponse;
  by: ResolvedBy;
  principal: PrincipalRef | null;
}
export interface HandoffEndpoint {
  deviceId: DeviceId;
  where: "laptop" | "cloud";
}
export interface HandoffData {
  from: HandoffEndpoint | null;
  to: HandoffEndpoint;
  epoch: number;
  reason: GrantReason;
  continued: boolean;
}
export interface SessionErrorData {
  error: ErrorBody;
}
export interface RetractData {
  eventKeys: EventKey[];
  reason: "transcript_rewritten" | "transcript_truncated" | "superseded";
}
export interface EventDataByType {
  "acp.update": AcpUpdateData;
  "turn.started": TurnStartedData;
  "turn.ended": TurnEndedData;
  "permission.requested": PermissionRequestedData;
  "permission.resolved": PermissionResolvedData;
  "elicitation.requested": ElicitationRequestedData;
  "elicitation.resolved": ElicitationResolvedData;
  handoff: HandoffData;
  "session.error": SessionErrorData;
  retract: RetractData;
}
export type EventCore = {
  [T in EventType]: {
    eventKey: EventKey;
    type: T;
    ts: TimestampMs;
    /** SHA-256 of the UTF-8 bytes of `data` as the emitter serialized it. */
    contentHash: Sha256;
    data: EventDataByType[T];
  };
}[EventType];
/** What a holder sends in `session.events`; the router stamps seq, deviceId and epoch. */
export type CanonicalEventInput = EventCore;
export type CanonicalEvent = EventCore & { seq: number; deviceId: DeviceOrRouterId; epoch: Epoch };
/**
 * Live text of a message that a terminal's Claude shows, from its MessageDisplay hook (stream.md §8.6, D-145). These
 * kinds are Lunafold's, not ACP's: a viewer that does not know them ignores them.
 */
export const TERMINAL_LIVE_UPDATES = ["terminal_message_chunk", "terminal_message_end"] as const;
export type TerminalLiveUpdate =
  /** Appends `content.text` to the live message `messageId` (the hook's id, not the transcript's). */
  | { sessionUpdate: "terminal_message_chunk"; messageId: string; content: { type: "text"; text: string } }
  /** The canonical `agent_message_chunk` whose `messageId` is `canonicalMessageId` carries the live message. */
  | { sessionUpdate: "terminal_message_end"; messageId: string; canonicalMessageId: string };
export interface EphemeralEvent {
  n: number;
  ts: TimestampMs;
  update: EphemeralSessionUpdate | TerminalLiveUpdate;
}

// ---------------------------------------------------------------------------------------------
// files-api.json
// ---------------------------------------------------------------------------------------------

export type Cursor = string | null;
export type DavName = string;
export interface Space {
  spaceId: SpaceId;
  name: DisplayName;
  davName: DavName;
  caseInsensitive: boolean;
  createdAt: TimestampMs;
  headSeq: Seq;
  trackedFiles: Count;
  totalBytes: Bytes;
}
export interface SpacesResponse {
  spaces: Space[];
}
export interface CreateSpaceRequest {
  name: DisplayName;
  davName?: DavName;
  caseInsensitive?: boolean;
}
export interface UpdateSpaceRequest {
  name?: DisplayName;
  davName?: DavName;
}
export type ProjectKind = "workspace" | "repository" | "worktree" | "folder";
/** A project of a space (state.md §17): found by the router, never set up. */
export interface Project {
  projectId: ProjectId;
  spaceId: SpaceId;
  /** Its folder, relative to the space; "" is the linked folder itself. */
  root: RelPathOrRoot;
  kind: ProjectKind;
  /** The owner's name for it, else the last segment of `root` (the space's name for ""). */
  name: string;
  /** A worktree's repository; null for every other kind, and while that repository is not in the list. */
  mainProjectId: ProjectId | null;
  /** The innermost project around it other than the linked folder's own. */
  parentProjectId: ProjectId | null;
  /** `missing`: its folder is gone, and a session that is not archived belongs to it. */
  state: "present" | "missing";
  /** The newest `lastActivityAt` of its sessions when the list was made; null with none. */
  lastActivityAt: TimestampMs | null;
  /** The servers that have this project or a part of it (server-projects.md §6). Absent: nobody says, as in the answer to a server. */
  servers?: DeviceId[];
}
export interface ProjectsResponse {
  projects: Project[];
  /** The closed folders (keep-here.md §5); nothing at or below one is in `projects`. */
  kept?: KeptFolder[];
}
/** A folder that the router has closed since one computer keeps it (keep-here.md §5). */
export interface KeptFolder {
  id: KeptId;
  spaceId: SpaceId;
  path: RelPath;
  /** The last part of `path`. */
  name: string;
  deviceId: DeviceId;
  /** Of the computer that keeps it, also after it was removed. */
  deviceName: string;
  /** When it was closed. */
  since: TimestampMs;
}
/** `PUT /v1/ns/{ns}/keep/{id}`. */
export interface KeepRequest {
  path: RelPath;
  /** The position of the namespace that this computer has seen. */
  seenSeq: Seq;
}
export interface KeepResponse {
  rev: number;
}
/** `POST /v1/projects/{projectId}/keep`, from a page. */
export interface KeepProjectRequest {
  deviceId: DeviceId;
}
export type KeepReason = "session" | "command" | "results" | "review";
/** The computer's own word on the click (keep-here.md §4). */
export interface KeepAnswer {
  state: "kept" | "stopping" | "refused";
  /** With `refused`; with `stopping` when that is why it is not at its end. */
  reason?: KeepReason;
  /** The device of the reason. */
  deviceName?: string;
  /** The router has something of the folder. */
  hubCopy?: true;
  /** Another device of the owner has the space. */
  others?: true;
}
export interface UpdateProjectRequest {
  /** null: the folder's name again. */
  name?: DisplayName | null;
}
export interface BlobsMissingRequest {
  sha256s: Sha256[];
}
/** `POST /v1/blobs/batch-get`; the response uses the blob-batch framing. */
export interface BlobBatchGetRequest {
  sha256s: Sha256[];
}
export interface PurgeRequest {
  paths: RelPath[];
  idempotencyKey: IdempotencyKey;
}
export interface PurgeResponse {
  purgedVersions: Count;
  seq: number | null;
}
export interface BlobsMissingResponse {
  missing: Sha256[];
  /** What uploads that can wait may still store; absent from an older router. */
  room?: Bytes;
  /** The same for uploads that cannot wait. */
  roomNow?: Bytes;
  /** What the contents of big files may still take: `bigFilesPercent` of the budget, less all that is stored. */
  roomBig?: Bytes;
}
export interface BlobPutResponse {
  sha256: Sha256;
  size: number;
  existed: boolean;
}
export interface BlobBatchItem {
  sha256: Sha256;
  size: number;
}
export interface BlobBatchManifest {
  items: BlobBatchItem[];
}
export interface BlobBatchResult {
  sha256: Sha256;
  status: "stored" | "existed" | "digest_mismatch";
}
export interface BlobBatchResponse {
  results: BlobBatchResult[];
}
export interface IndexPage {
  asOfSeq: Seq;
  entries: EntryWithChunks[];
  nextCursor: Cursor;
  /** The signed deletes of the paths that the page covers and that have no entry, in the order of the paths (state.md §18.6). */
  gone?: SignedGone[];
  /** Only for a server: the folders of this space that are kept on one computer. Nothing at or below them is in the answer (keep-here.md §5). */
  kept?: RelPath[];
}
/** All that is left of a deleted path. An item of `details.conflicts` of a 409 has one as `gone`. */
export interface SignedGone {
  path: RelPath;
  signed: ChangeSigned;
}
export interface EntriesPage {
  dir: Entry;
  entries: Entry[];
  locks: Lock[];
  nextCursor: Cursor;
  /** The namespace head the page was read at: the `seenSeq` of a folder delete made from it (files-api.md §7.2). */
  asOfSeq?: Seq;
}
export interface LocksResponse {
  locks: Lock[];
}
export interface CreateLockRequest {
  path: RelPathOrRoot;
  depth?: LockDepth;
  scope?: LockScope;
  reason: Exclude<LockReason, "webdav">;
  informational?: boolean;
  timeoutS?: number;
}
export interface RefreshLockRequest {
  timeoutS?: number;
}
export interface ConflictsPage {
  items: Entry[];
  nextCursor: Cursor;
}
export interface GuardsResponse {
  guards: GuardConfirmation[];
}
export interface GuardConfirmResponse {
  guard: GuardConfirmation;
  result: CommitResult;
}
export interface GuardRejectResponse {
  guard: GuardConfirmation;
}
export interface SessionsPage {
  sessions: SessionSummary[];
  nextCursor: Cursor;
}
export interface UpdateSessionRequest {
  title?: string | null;
  archived?: boolean;
  pinned?: boolean;
}
export interface CreateSessionRequest {
  idempotencyKey: IdempotencyKey;
  agent: AgentKind;
  spaceId: SpaceId;
  cwd: RelPathOrRoot;
  prompt: PromptContentBlock[] | null;
  /** Absent: DEFAULT_SESSION_MODE. A mode of NEVER_REMOTE_SESSION_MODES is refused (files-api.md §10.3, D-342). */
  agentModeId?: string;
  /** Where the session starts, and runs until the owner picks another device (D-452). Absent: what the stored mode says. */
  deviceId?: DeviceId;
}
export interface SessionRequest {
  requestId: SessionRequestId;
  state: "pending" | "starting" | "created" | "failed" | "cancelled";
  pausedReason: PausedReason | null;
  /** Set when `created`. */
  sessionId: SessionId | null;
  /** Set when `failed`. */
  error: ErrorBody | null;
  createdAt: TimestampMs;
  updatedAt: TimestampMs;
  /** Where the session starts, for the list of what waits (D-453); absent from an older router. */
  spaceId?: SpaceId;
  cwd?: RelPathOrRoot;
  /** Which agent it starts; absent from an older router. */
  agent?: AgentKind;
  /** Set while the request waits for the owner to trust its folder (`pausedReason: trust_needed`, files-api.md §10.3). */
  trust?: TrustCard;
}
/**
 * What a folder that waits for trust can run and nobody trusted yet, and what of it is new since the folder was trusted:
 * names and counts, never digests (files-api.md §10.3).
 */
export interface TrustCard {
  spaceId: SpaceId;
  cwd: RelPathOrRoot;
  /** When the router got the list; the tap names it, so it never trusts a list that was not shown. */
  listedAt: TimestampMs;
  groups: TrustCardGroup[];
  /** Against the record of the folder or a parent; empty with none. */
  changes: TrustCardChange[];
  /** What a yes to the project's values is about, while the list has an item of group `values` (values.md §5.6). */
  values?: TrustCardValues;
}
/** The project and the machine of a yes to values, and what the card says about it. */
export interface TrustCardValues {
  deviceId: DeviceId;
  root: RelPathOrRoot;
  files: number;
  names: number;
  /** False: the values come once the computer that has them is awake. */
  ready: boolean;
  /** Names in the files that the session's agent itself signs in with (`auth.secretEnv` of its profile): it could use such a key. */
  signIns: string[];
}
/** `POST /v1/session-requests/{requestId}/trust` and `POST /v1/sessions/{id}/trust`. */
export interface TrustFolderRequest {
  /** `TrustCard.listedAt` of the card the owner read; the router answers 409 `invalid_state` when it holds another. */
  listedAt: TimestampMs;
}
export interface TrustCardGroup {
  group: TrustGroup;
  count: number;
  names: string[];
}
export interface TrustCardChange {
  group: TrustGroup;
  name: string;
  change: "added" | "changed";
}
export interface EventsPage {
  events: CanonicalEvent[];
  /** 0 when `events` is empty. */
  firstSeq: Seq;
  /** 0 when `events` is empty. */
  lastSeq: Seq;
  hasMoreBefore: boolean;
  hasMoreAfter: boolean;
}
export interface EventKeyInfo {
  eventKey: EventKey;
  seq: number;
  contentHash: Sha256;
  retracted: boolean;
}
export interface EventKeysPage {
  keys: EventKeyInfo[];
  nextCursor: Cursor;
}
export interface ResumeSessionResponse {
  session: SessionSummary;
  uploadRequested: boolean;
}
export interface PromptRequest {
  idempotencyKey: IdempotencyKey;
  content: PromptContentBlock[];
}
export interface PromptResponse {
  prompt: QueuedPrompt;
  position: number;
}
/** `POST /v1/sessions/{id}/cancel`: with `turnId` only that reply is meant (files-api.md §10.7). */
export interface CancelRequest {
  turnId?: TurnId;
}
export interface CancelResponse {
  sent: boolean;
}
export interface SessionActionResponse {
  session: SessionSummary;
  /** `retry` only: the session never got its first message, and this request starts another one with it (files-api.md §10.7). */
  request?: SessionRequest;
}
/** `POST /v1/sessions/{id}/bring-back` body (handoff.md §6); no body or no `when` means `now`. */
export interface BringBackRequest {
  /** `now` stops a running reply on the cloud machine and continues it on the laptop; `turn_end` lets it end there first (an idle session moves at once). */
  when?: "now" | "turn_end";
}
/** `POST /v1/sessions/{id}/run-on` body: the owner picks the device the session runs on (modes.md §4.1, D-452). */
export interface RunOnRequest {
  /** The machine or a laptop. */
  deviceId: DeviceId;
  /** As for BringBackRequest, but absent means `turn_end`. */
  when?: "now" | "turn_end";
}
export interface BringBackUnchangedResponse {
  changed: false;
}
/** `POST /v1/sessions/{id}/agent-mode` body (files-api.md §10.9, D-143); the answer is a SessionActionResponse. */
export interface SetAgentModeRequest {
  agentModeId: string;
}
/** `POST /v1/sessions/{id}/agent` body: the conversation goes on with another agent (files-api.md §10.10). */
export interface ChangeAgentRequest {
  idempotencyKey: IdempotencyKey;
  agent: AgentKind;
  /** `turn_end`: a running reply ends first. `now`: it is cut, as the owner's Stop does. */
  when: "turn_end" | "now";
  /** The owner's first message to the new agent; absent: it is told to go on. */
  prompt?: PromptContentBlock[];
}
/** `POST /v1/agents` body (files-api.md §12.1). */
export interface AddAgentRequest {
  kind: AgentKind;
}
/** The added agents, as in `Settings.agents`. */
export interface AgentsResponse {
  agents: AgentKind[];
}
/** `POST /v1/devices/{id}/agents/{kind}/sign-in` body: one way of the device's `AgentAuthStatus.signIn`. */
export interface AgentSignInRequest {
  methodId: string;
}
export interface AgentSignInResponse {
  /** The computer on which the sign-in opens. */
  opensOn: DeviceId;
}
/**
 * Agent modes in which the agent asks before every change. Any other mode for a session a laptop runs needs a web step-up
 * within `stepUpApproveMaxAgeMs`, like an `allow_*` answer there, unless the owner's yes stands (auth.md §4.4, D-143, D-378).
 */
export const ASK_FIRST_AGENT_MODES = ["default", "plan"] as const;
/** Title of the canonical notice a holder sends when it refuses a `session.set_mode` (stream.md §5). */
export const MODE_NOT_CHANGED_TITLE = "Mode not changed";
export interface SelectedOutcome {
  outcome: "selected";
  optionId: string;
}
export interface PermissionAnswerRequest {
  outcome: SelectedOutcome;
}
export type ElicitationAnswer = { action: "accept"; content: JsonObject } | { action: "decline" } | { action: "cancel" };
export interface ElicitationAnswerRequest {
  response: ElicitationAnswer;
}
export interface AnswerResponse {
  resolved: true;
}
export type Presence = "online" | "sleeping" | "offline";
/** A reader takes one that it does not know as `unknown`. */
export type DeviceSyncState = "in_sync" | "moving" | "waiting" | "paused" | "error" | "folder_missing" | "behind" | "unknown";
export interface DeviceSyncProblem extends SyncProblem {
  spaceId: SpaceId;
}
/** An agent's own files on a device that are not level. */
export interface DeviceAgentFiles {
  agent: AgentKind;
  state: DeviceSyncState;
  up: Count;
  down: Count;
  errorCode?: ErrorCode;
}
/** How far a device is behind and why, worked out by the router (files-api.md §12, D-682). */
export interface DeviceSync {
  reportedAt: TimestampMs;
  state: DeviceSyncState;
  /** Changes there that the router lacks, those of `agentFiles` too. */
  up: Count;
  /** Changes that the device lacks, those of `agentFiles` too. */
  down: Count;
  /** The folder that `state` is about; absent when it is not about one. */
  spaceId?: SpaceId;
  oldestUpAt?: TimestampMs;
  /** Of the first change that it lacks; absent when nobody knows. */
  behindSince?: TimestampMs;
  lastSyncAt?: TimestampMs;
  pausedUntil?: TimestampMs;
  pausedReason?: SyncPauseReason;
  /** Only with the state `error`. */
  errorCode?: ErrorCode;
  waiting?: SyncWaiting;
  /** Only for a web session or an admin token; everybody gets `problemCount`. */
  problems?: DeviceSyncProblem[];
  problemCount?: Count;
  /** Only the agents whose own files are not level. */
  agentFiles?: DeviceAgentFiles[];
  /** The server took nothing of the folder: it does not fit (whole-folder.md §3). */
  noRoom?: NoRoom;
}
/** A folder that is larger than `machineSpaceMaxPercent` of the free room of a server's disk. */
export interface NoRoom {
  spaceBytes: Bytes;
  freeBytes: Bytes;
}
export interface Device {
  deviceId: DeviceId;
  kind: DeviceKind;
  name: DeviceName;
  primary: boolean;
  createdAt: TimestampMs;
  lastSeenAt: TimestampMs | null;
  presence: Presence;
  appVersion: Semver | null;
  os: Os | null;
  arch: Arch | null;
  agents: AgentAuthStatus[];
  claudeCodeVersion: Semver | null;
  revokedAt: TimestampMs | null;
  /** The public half of the device's seal key; absent for a device that has none (values.md §3). */
  sealKey?: string;
  /** What the device said of itself in its last device.status (files-api.md §12, D-611). */
  hardware?: Hardware;
  diskFreeBytes?: Bytes;
  gpu?: GpuReport;
  /** The computer that let this server in, also after that computer was removed (auth.md §3.1); absent for any other device. */
  addedBy?: DeviceId;
  /** How this server came in; absent for any other device. */
  addedVia?: AddVia;
  /** Of its last hello, also one that the router does not know; absent from a router that does not tell (D-875). */
  capabilities?: string[];
  /** Of its last device.status (stream.md §7.6). */
  restore?: RestoreReport;
  /** A computer whose last word was that it sleeps, also when its connection has ended since; absent after a shutdown. */
  asleep?: true;
  /** Absent for a device that never reported, for a removed one and from an older router. */
  fileSync?: DeviceSync;
  /** Folders that this computer keeps and the router never had; absent for none (keep-here.md §5). */
  keptHere?: number;
  /** A server without the person's yes to the whole folder: it gets nothing (whole-folder.md §1). Absent for any other device. */
  waitsForYes?: WaitsForYes;
}
export interface WaitsForYes {
  /** For `npx lunafold add`; absent where no computer added it over SSH, and for a server's token. */
  address?: string;
}
export interface DevicesResponse {
  devices: Device[];
}
export interface CreateDeviceRequest {
  kind: DeviceKind;
  name: DeviceName;
}
export interface DeviceTokenResponse {
  device: Device;
  token: DeviceToken;
}
export interface UpdateDeviceRequest {
  name?: DeviceName;
}
export interface TokenResponse {
  token: DeviceToken;
}
export interface AdminTokenResponse {
  token: AdminToken;
}
/** How a new server is added: by a computer over SSH, or by a line pasted on the server (machine.md §6.6, §6.7). */
export type AddVia = "ssh" | "line";
/**
 * Without `for`: an admin's code, for the server `deviceId`, which is needed when the router has several, or for a new one
 * while there is none (auth.md §3). With it: for a new server only (§3.1).
 */
export type CreateEnrollmentCodeRequest =
  | { kind: "machine"; name: DeviceName; deviceId?: DeviceId }
  /** `wholeFolder`: the person said yes to the whole folder on that server (whole-folder.md §1). */
  | { kind: "machine"; for: "new"; via: "ssh"; name: DeviceName; address: string; wholeFolder?: true }
  | { kind: "machine"; for: "new"; via: "line"; name?: DeviceName };
/** The form of `ServerAddress` (schema files-api.json): `[user@]host`, or a name of the owner's ssh configuration. */
export const SERVER_ADDRESS = /^[A-Za-z0-9._@:%[\]][A-Za-z0-9._@:%[\]-]{0,254}$/;
export interface EnrollmentCodeResponse {
  code: EnrollmentCode;
  expiresAt: TimestampMs;
  /** The server that an admin's code is for; absent for a code that makes a new one. */
  deviceId?: DeviceId;
  /** There for a new server. */
  addId?: AddId;
  /** There for `via: "line"`: the line to paste, with the code in it (machine.md §6.6). */
  command?: string;
}
export interface EnrollRequest {
  code: EnrollmentCode;
  appVersion: Semver;
  /** A machine is never a Windows PC (D-420). */
  os: Exclude<Os, "windows">;
  arch: Arch;
  /** 32 random bytes of the server's own, base64url (auth.md §3.1). */
  claim?: EnrollClaim;
  /** The server's own name, cut to a device name. */
  hostname?: DeviceName;
}
export interface EnrollResponse {
  deploymentId: DeploymentId;
  device: Device;
  token: DeviceToken;
}
/** `202` of `POST /v1/enroll`: the owner has not answered yet; the same code and claim ask again (auth.md §3.1). */
export interface EnrollWaitingResponse {
  waiting: true;
  /** What the server shows on its console, the same at every request of this claim. */
  word: string;
  retryAfterMs: number;
  /** When the code ends. */
  expiresAt: TimestampMs;
}
/** `POST /v1/enroll/check`: whether this code would let a server in now; asking changes nothing (auth.md §3.1). */
export interface EnrollCheckRequest {
  code: EnrollmentCode;
}
/** The owner's answer to the question that names the word (auth.md §3.1). */
export interface AnswerAddRequest {
  yes: boolean;
}
export type ServerAddState = "waiting" | "asks" | "stopped";
/** A new server that is not there yet (auth.md §3.1); it never holds a code or a claim. */
export interface ServerAdd {
  addId: AddId;
  via: AddVia;
  state: ServerAddState;
  /** Null: a line that no server has used. */
  name: DeviceName | null;
  /** As the owner typed it for ssh; there for `via: "ssh"`. */
  address?: string;
  /** The computer that adds it; absent for a line of the web app. */
  by?: DeviceId;
  /** The server among the devices, from when it was let in until its first `hello`. */
  deviceId?: DeviceId;
  /** There while the state is `asks`. */
  word?: string;
  createdAt: TimestampMs;
  /** When its code ends. */
  expiresAt: TimestampMs;
}
/** The one JSON object of `lunafold add --hub` (machine.md §6.7). */
export interface AddHubAnswer {
  /** The hub's address, an origin. */
  hub: string;
  /** `DeploymentStatus.connects` as it came. */
  connects: string[];
  /** The server that `DeploymentStatus.machine` is; absent when the hub has none. */
  server?: AddHubServer;
  /** Every server that the hub has, in the order of `DeploymentStatus.machines`; absent when it has none. */
  servers?: AddHubServer[];
  /** `DeploymentStatus.folder`: what a server gets. */
  folder?: ServerGets;
}
/** A server of the hub in an `AddHubAnswer`. */
export interface AddHubServer {
  deviceId: DeviceId;
  name: DeviceName;
  state: MachineState;
  /** The agents of which the hub knows that they are signed in there. */
  signedIn?: AgentKind[];
  /** Why it has no Stop (power.md §4); absent for one that has, and before its first report. */
  noPlan?: NoPlan;
  /** Of a server with a GPU. */
  gpu?: GpuReport;
  /** It has not the person's yes to the whole folder yet (`Device.waitsForYes`). */
  waitsForYes?: true;
}
/** What `lunafold add --hub` and `--code` answer when they cannot (machine.md §6.7); it never crosses the network. */
export interface AddFailure {
  error: {
    /** `not_set_up`, `hub_too_old`, `no_hub`, or the hub's own code (`ErrorCode`). No program says `server_there` any more (D-616). */
    code: string;
    message: string;
    /** With `server_there`, which no program says any more: the server that the hub has. */
    server?: DeviceName;
  };
}
export type MachineState = "not_configured" | "stopped" | "starting" | "ready" | "draining" | "stopping" | "failed" | "offline";
export interface MachineRetry {
  attempt: number;
  nextAt: TimestampMs;
}
export interface MachineStatus {
  provider: ProviderKind | "none";
  state: MachineState;
  size: SizeOption | null;
  region: string | null;
  deviceId: DeviceId | null;
  image: string | null;
  claudeCodeVersion: Semver | null;
  startedAt: TimestampMs | null;
  lastError: ErrorBody | null;
  retry: MachineRetry | null;
  alwaysOn: boolean;
  usageToday?: MachineUsage;
  /** There only while the state is `starting` because the connected runner is still setting up (modes.md §8). */
  settingUp?: true;
  /** An own machine's Stop and Start (power.md §14); absent before its first report. */
  power?: MachinePower;
}
/** UTC-day usage counted against `machineDailyRunMaxS` and `apiSpendDailyMaxUsd` (modes.md §11). */
export interface MachineUsage {
  day: string;
  runS: number;
  apiCostUsd: number;
}
export interface MachineSizesResponse {
  sizes: SizeOption[];
  current: SizeId;
}
export interface MachineStopRequest {
  force?: boolean;
}
export interface MachineResizeRequest {
  size: SizeId;
  force?: boolean;
}
/** stream.md §12.1; a reader treats an unknown value as `waiting`. */
export type ForwardState = "waiting" | "opening" | "open";
/** A port of a machine that the owner opened on a laptop (stream.md §7.8). */
export interface Forward {
  forwardId: ForwardId;
  machineId: DeviceId;
  port: Port;
  /** The laptop that listens. */
  deviceId: DeviceId;
  /** The port on that laptop, `http://localhost:<localPort>`; null until it listened once. */
  localPort: Port | null;
  state: ForwardState;
  createdAt: TimestampMs;
}
export interface MachinePorts {
  deviceId: DeviceId;
  name: DeviceName;
  online: boolean;
  /** Null while the machine is not online or does not say. */
  ports: ListeningPort[] | null;
}
export interface PortsStatus {
  machines: MachinePorts[];
  forwards: Forward[];
  /** Free plan: forwarding stops until then (stream.md §12.5). */
  pausedUntil: TimestampMs | null;
}
export interface CreateForwardRequest {
  port: Port;
  /** Absent: the deployment's machine. */
  machineId?: DeviceId;
  /** The laptop that listens; a laptop names itself or none (files-api.md §13.1). */
  deviceId?: DeviceId;
}
export interface ModeResponse {
  mode: Mode;
  changedAt: TimestampMs;
}
export interface SetModeRequest {
  mode: Mode;
}
export interface NamespaceHead {
  namespace: NamespaceId;
  headSeq: Seq;
  trackedFiles: Count;
  totalBytes: Bytes;
}
export interface SyncOverview {
  namespaces: NamespaceHead[];
}
export interface SessionCounts {
  total: Count;
  running: Count;
  awaitingPermission: Count;
  paused: Count;
  error: Count;
}
export interface DeploymentStatus {
  deploymentId: DeploymentId;
  routerVersion: Semver;
  protocol: typeof PROTOCOL_VERSION;
  serverTime: TimestampMs;
  mode: Mode;
  settings: Settings;
  caps: Caps;
  devices: Device[];
  /** Of several own servers the oldest that has said `hello`, or the oldest of all. */
  machine: MachineStatus;
  /** Every own server, each with its `deviceId`; absent while there is none and for a provider's machine (files-api.md §14.1). */
  machines?: MachineStatus[];
  spaces: Space[];
  sync: SyncOverview;
  guards: GuardConfirmation[];
  sessions: SessionCounts;
  warnings: Warning[];
  /** Absent when none stands. */
  ownerYes?: OwnerYesStatus;
  /** Absent from a router older than D-505: its files are in a bucket. */
  storage?: StorageStatus;
  /** Whether somebody can sign in with a passkey; absent from a router older than D-643. */
  passkeys?: PasskeysStatus;
  /** What can be connected now: `computer`, `server`, `line`; a reader skips a word it does not know (files-api.md §14.1). */
  connects?: string[];
  /** New servers that are not there yet, the newest first; absent when there is none. */
  adds?: ServerAdd[];
  /** Computers that ask to join, the newest first; absent when there is none (auth.md §4.7). */
  joins?: JoinRequest[];
  /** Absent from an older router (files-api.md §13.1). */
  ports?: PortsStatus;
  /** The router runs sessions of our own (`LUNAFOLD_SESSIONS=on`, config.md §3). Absent: off, also from an older router. */
  agentSessions?: true;
  /** What a test woke beside sessions (launch.md §2); absent in this version. */
  awake?: SleepingFeature[];
  /** The number of the newest signed list of machines (trust.md §3); absent while the hub has none. With it auth.md §13 counts. */
  list?: number;
  /** What waits or runs on the devices, or ended lately; absent when there is none (jobs.md §10). */
  jobs?: JobView[];
  /** What a server gets with the person's yes (whole-folder.md §1). Absent from an older router, which asks for none. */
  folder?: ServerGets;
}
/** All folders together, as the router has them: without private projects, which it never gets. */
export interface ServerGets {
  /** Projects that are there, without worktrees and without the linked folder itself. */
  projects: Count;
  bytes: Bytes;
}
/** The newest passkey, or null while there is none (auth.md §3). */
export interface PasskeysStatus {
  newest: PasskeyNote | null;
}
/** The name comes from the page that made the passkey: text from outside. */
export interface PasskeyNote {
  name: DisplayName;
  createdAt: TimestampMs;
}
/** The owner's yes that stands: when he gave it and the modes it covers (auth.md §4.5). */
export interface OwnerYesStatus {
  at: TimestampMs;
  modes: AgentModes;
  /** Devices that refused one of the modes since then and took none after; absent when none did. */
  refusedBy?: DeviceId[];
}
/** Where the contents of files are (files-api.md §14.1). `do`: the router's own storage (state.md §2.4). */
export type StorageKind = "do" | "r2" | "s3";
export interface StorageStatus {
  kind: StorageKind;
  usedBytes: Bytes;
  /** Beside its bucket the deployment has a storage of its own. */
  own?: true;
  /** The deploy that runs does not name the storage that has the files: contents answer 503 until setup deploys again. */
  wrongDeploy?: true;
  move?: StorageMove;
  /** Absent when nothing waits. */
  waiting?: StorageWaiting;
  /** The router refuses every upload of a device for its room, also one that cannot wait. */
  full?: true;
  /** Earlier versions that were replaced before this time gave way (state.md §7.2). */
  historyFrom?: TimestampMs;
}
/** `SyncWaiting` of the device on which most of it waits. */
export interface StorageWaiting extends SyncWaiting {
  deviceId: DeviceId;
}
/** The router's own storage is copied to the deployment's bucket. */
export interface StorageMove {
  copiedBytes: Bytes;
  totalBytes: Bytes;
}
/** `version` and `durableObject` only for authenticated callers. */
export interface HealthResponse {
  ok: true;
  version?: Semver;
  durableObject?: "ok";
}
export interface BootstrapLaptop {
  name: DeviceName;
  appVersion: Semver;
  os: Os;
  arch: Arch;
}
export interface BootstrapSpace {
  name: DisplayName;
  caseInsensitive: boolean;
}
export interface BootstrapMachine {
  provider: "fly" | "own" | "none";
  name: DeviceName;
}
/** `space` and `machine` are required unless `recover` is true. */
export interface BootstrapRequest {
  laptop: BootstrapLaptop;
  space?: BootstrapSpace;
  machine?: BootstrapMachine;
  recover?: boolean;
  /**
   * With `recover`, what it does with the passkeys that exist (auth.md §6): `none`: it goes through only while there is
   * none; `delete`: they go with it, and so does all that waits to run. Absent: they stay.
   */
  passkeys?: "none" | "delete";
}
export interface MachineEnrollment {
  enrollmentCode: EnrollmentCode;
  expiresAt: TimestampMs;
}
export interface BootstrapResponse {
  deploymentId: DeploymentId;
  laptop: DeviceTokenResponse;
  admin: AdminTokenResponse;
  machine: DeviceTokenResponse | MachineEnrollment | null;
  space: Space;
}
export interface SetupCodeResponse {
  code: SetupCode;
  url: string;
  expiresAt: TimestampMs;
}
export interface RegisterOptionsRequest {
  setupCode?: SetupCode;
}
export interface RegisterOptionsResponse {
  ceremonyId: CeremonyId;
  optionsJSON: PublicKeyCredentialCreationOptionsJSON;
}
export interface RegisterVerifyRequest {
  ceremonyId: CeremonyId;
  response: RegistrationResponseJSON;
  name?: DisplayName;
}
export interface RegisterVerifyResponse {
  passkey: Passkey;
  webSession: WebSession;
}
export interface LoginOptionsResponse {
  ceremonyId: CeremonyId;
  optionsJSON: PublicKeyCredentialRequestOptionsJSON;
  /**
   * With `ownerYes`, or when `ownerKey` was taken: the text whose SHA-256 is the challenge (auth.md §4.6). Absent, the
   * assertion is no yes.
   */
  statement?: string;
  /** At a step-up and a yes (values.md §11.2); absent while owner's keys are switched off, and from an older router. */
  ownerKey?: OwnerKeyAsk;
}
/**
 * `stepUp`: re-verify within the current web session (auth.md §4.4). `ownerYes`, only with it: the assertion is the owner's
 * yes to OWNER_YES_MODES too (auth.md §4.5). `ownerKey`, only with it: the public half of a key that the page has just
 * made. `openOwnerKey`, only with it and alone: ask a passkey that has a key, to open it (values.md §11).
 */
export interface LoginOptionsRequest {
  stepUp?: true;
  ownerYes?: true;
  ownerKey?: SealKey;
  openOwnerKey?: true;
}
export interface AdminTokenRequestCreateRequest {
  purpose: string;
}
export interface AdminTokenRequestApproveRequest {
  userCode: string;
}
export type AdminTokenRequestState = "pending" | "approved" | "delivered" | "denied" | "expired";
/** auth.md §5: `token` and `tokenExpiresAt` only in the one read that moves the request to `delivered`. */
export interface AdminTokenRequest {
  requestId: string;
  deviceId: DeviceId;
  purpose: string;
  /** Only for the requesting laptop; a web read never carries it (the owner types it). */
  userCode?: string;
  verifyUrl: string;
  state: AdminTokenRequestState;
  createdAt: TimestampMs;
  expiresAt: TimestampMs;
  token?: AdminToken;
  tokenExpiresAt?: TimestampMs;
}
export interface LoginVerifyRequest {
  ceremonyId: CeremonyId;
  /** Never with what an extension answered: `prf` opens the owner's key (values.md §11.2). */
  response: AuthenticationResponseJSON;
  /** After `keep`: the private half, wrapped. Without it the router keeps no owner's key. */
  ownerKey?: { wrapped: WrappedKey };
}
export interface WebSessionResponse {
  webSession: WebSession;
}
export interface MeResponse {
  webSession: WebSession;
  passkeyId: PasskeyId;
}
export interface PasskeysResponse {
  passkeys: Passkey[];
}
export interface UpdatePasskeyRequest {
  name: DisplayName;
}
export interface WebSessionsResponse {
  webSessions: WebSession[];
}
export interface AppPasswordsResponse {
  appPasswords: AppPassword[];
}
export interface CreateAppPasswordRequest {
  name: DisplayName;
  spaces: SpaceId[] | null;
  readOnly?: boolean;
}
export interface CreateAppPasswordResponse {
  appPassword: AppPassword;
  password: AppPasswordSecret;
}

// ---------------------------------------------------------------------------------------------
// push.json: push notifications (push.md)
// ---------------------------------------------------------------------------------------------

export type PushAddressId = string;
/**
 * The hosts a push may go to and nothing else (push.md §6): the services of Google and Mozilla by name, and any name under
 * those of Apple and Microsoft.
 */
export const PUSH_HOSTS = {
  exact: ["fcm.googleapis.com", "updates.push.services.mozilla.com"],
  under: ["push.apple.com", "notify.windows.com"],
} as const;
/** A browser that gets pushes; its endpoint and keys never leave the router. */
export interface PushAddress {
  pushId: PushAddressId;
  userAgent: string;
  /** When that browser last opened Lunafold; written at most once per `pushSeenIntervalMs`. */
  seenAt: TimestampMs;
  /** The push service refused the last push: nothing goes there until the browser sends its address again. */
  refused?: true;
}
export interface PushLast {
  /** When the newest ring went out, also when no browser had an address. */
  at: TimestampMs;
  /** What to show for it: a path of this origin; null once what it told is over, or was seen. */
  path: string | null;
}
export interface PushStatus {
  /** The browser's `applicationServerKey`. */
  publicKey: string;
  waits: boolean;
  finished: boolean;
  addresses: PushAddress[];
  /** Browsers that the owner turned off from another one: each turns itself off at its next opening (push.md §6). */
  removed: PushAddressId[];
  last: PushLast | null;
  /** The pages of all rings that are neither over nor seen. */
  open: string[];
}
export interface UpdatePushRequest {
  waits?: boolean;
  finished?: boolean;
}
export interface PushKeys {
  p256dh: string;
  auth: string;
}
/** What `PushSubscription.toJSON()` gives, without `expirationTime`. */
export interface AddPushAddressRequest {
  endpoint: string;
  keys: PushKeys;
}
export interface PushTestRequest {
  pushId: PushAddressId;
}
export type PushTestResult = "sent" | "gone" | "refused" | "unreachable";
export interface PushTestResponse {
  result: PushTestResult;
}
export interface PushNotification {
  title: string;
  /** One of the sentences of push.md §5. */
  body: string;
  navigate: string;
  tag: string;
  renotify: true;
}
/** The text the router encrypts for a browser: a declarative push message, whose names are the W3C's. */
export interface PushMessage {
  web_push: 8030;
  notification: PushNotification;
}
