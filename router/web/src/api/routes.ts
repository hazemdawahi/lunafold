import type {
  AddPushAddressRequest,
  AdminTokenRequest,
  AnswerAddRequest,
  AnswerResponse,
  AppPasswordsResponse,
  BlobPutResponse,
  BlobsMissingResponse,
  BringBackUnchangedResponse,
  CancelRequest,
  CancelResponse,
  ChangeAgentRequest,
  CommitRequest,
  CommitResult,
  ConflictsPage,
  CreateAppPasswordRequest,
  CreateAppPasswordResponse,
  CreateEnrollmentCodeRequest,
  CreateLockRequest,
  CreateSessionRequest,
  DeletedPage,
  DeploymentStatus,
  Device,
  DevicesResponse,
  ElicitationAnswer,
  EnrollmentCodeResponse,
  EntriesPage,
  Entry,
  EventsPage,
  GuardConfirmResponse,
  GuardRejectResponse,
  GuardsResponse,
  HistoryPage,
  JobOutputResponse,
  JobStopResponse,
  KeepAnswer,
  KeepProjectRequest,
  Lock,
  LocksResponse,
  LoginOptionsRequest,
  LoginVerifyRequest,
  LoginOptionsResponse,
  MachineStatus,
  MeResponse,
  Mode,
  ModeResponse,
  Passkey,
  PasskeysResponse,
  Project,
  PromptContentBlock,
  PromptResponse,
  PurgeResponse,
  PushAddress,
  PushStatus,
  PushTestRequest,
  PushTestResponse,
  RegisterOptionsResponse,
  RegisterVerifyRequest,
  RegisterVerifyResponse,
  RestoreRequest,
  ResumeSessionResponse,
  RunOnRequest,
  SessionActionResponse,
  SessionDetail,
  SessionRequest,
  SessionsPage,
  SessionSummary,
  SetAgentModeRequest,
  Settings,
  SettingsPatch,
  SetupCodeResponse,
  SpacesResponse,
  TrustFolderRequest,
  UpdateProjectRequest,
  UpdatePushRequest,
  UpdateSessionRequest,
  WebSessionResponse,
  WebSessionsResponse,
  AuthenticationResponseJSON,
} from "../contract.ts";
import { D } from "../contract.ts";
import { http, send, seg, url, type Query } from "./http.ts";

const ns = (n: string) => `/v1/ns/${seg(n)}`;
const sess = (id: string) => `/v1/sessions/${seg(id)}`;

// Auth (files-api.md §15, auth.md §2–§5)
export const authApi = {
  me: () => http.get<MeResponse>("/v1/auth/me", undefined, { retries: 1 }),
  registerOptions: (setupCode?: string) =>
    http.post<RegisterOptionsResponse>("/v1/auth/register/options", setupCode ? { setupCode } : {}),
  registerVerify: (req: RegisterVerifyRequest) => http.post<RegisterVerifyResponse>("/v1/auth/register/verify", req),
  loginOptions: (req: LoginOptionsRequest) => http.post<LoginOptionsResponse>("/v1/auth/login/options", req),
  loginVerify: (ceremonyId: string, response: AuthenticationResponseJSON, ownerKey?: LoginVerifyRequest["ownerKey"]) =>
    http.post<WebSessionResponse>("/v1/auth/login/verify", { ceremonyId, response, ownerKey }, { passkey: true }),
  /** Takes the owner's yes back on every device; no step-up, since it grants nothing (auth.md §4.5). */
  endOwnerYes: () => http.del<void>("/v1/owner-yes"),
  /** Goes through when the page is closed right after it too. */
  logout: () => http.post<void>("/v1/auth/logout", {}, { keepalive: true }),
  passkeys: () => http.get<PasskeysResponse>("/v1/passkeys"),
  renamePasskey: (id: string, name: string) => http.patch<Passkey>(`/v1/passkeys/${seg(id)}`, { name }),
  deletePasskey: (id: string, force: boolean) => http.del<void>(`/v1/passkeys/${seg(id)}`, { force }),
  createSetupCode: () => http.post<SetupCodeResponse>("/v1/setup-codes", {}),
  webSessions: () => http.get<WebSessionsResponse>("/v1/web-sessions"),
  deleteWebSession: (id: string) => http.del<void>(`/v1/web-sessions/${seg(id)}`),
  appPasswords: () => http.get<AppPasswordsResponse>("/v1/app-passwords"),
  createAppPassword: (req: CreateAppPasswordRequest) => http.post<CreateAppPasswordResponse>("/v1/app-passwords", req),
  deleteAppPassword: (id: string) => http.del<void>(`/v1/app-passwords/${seg(id)}`),
  /** Web read (files-api.md §15): purpose, device and expiry; never the user code or the token. */
  adminTokenRequest: (id: string) => http.get<AdminTokenRequest>(`/v1/admin-token-requests/${seg(id)}`),
  approveAdminToken: (id: string, userCode: string) =>
    http.post<AdminTokenRequest>(`/v1/admin-token-requests/${seg(id)}/approve`, { userCode }),
  denyAdminToken: (id: string) => http.post<AdminTokenRequest>(`/v1/admin-token-requests/${seg(id)}/deny`, {}),
};

// Status, mode, settings, machine, devices (files-api.md §12–§14)
export const statusApi = {
  status: () => http.get<DeploymentStatus>("/v1/status"),
  setMode: (mode: Mode) => http.put<ModeResponse>("/v1/mode", { mode }),
  settings: () => http.get<Settings>("/v1/settings"),
  patchSettings: (patch: SettingsPatch, confirmHistoryRetentionDays?: number) => http.patch<Settings>("/v1/settings", patch, { query: { confirmHistoryRetentionDays } }),
  machine: () => http.get<MachineStatus>("/v1/machine"),
  startMachine: () => http.post<MachineStatus>("/v1/machine/start", {}),
  stopMachine: (force: boolean) => http.post<MachineStatus>("/v1/machine/stop", force ? { force: true } : {}),
  devices: () => http.get<DevicesResponse>("/v1/devices"),
  renameDevice: (id: string, name: string) => http.patch<Device>(`/v1/devices/${seg(id)}`, { name }),
  deleteDevice: (id: string) => http.del<void>(`/v1/devices/${seg(id)}`),
  guards: (state: "pending" | "all" = "pending") => http.get<GuardsResponse>("/v1/guards", { state }),
  confirmGuard: (id: string) => http.post<GuardConfirmResponse>(`/v1/guards/${seg(id)}/confirm`, {}),
  rejectGuard: (id: string) => http.post<GuardRejectResponse>(`/v1/guards/${seg(id)}/reject`, {}),
  spaces: () => http.get<SpacesResponse>("/v1/spaces"),
};

// New servers (files-api.md §12, auth.md §3.1); state/adds.ts is the one place that calls this.
export const addsApi = {
  /** The line to paste on a server without SSH: its answer has it this once, and nothing keeps it. Needs a step-up. */
  line: () => http.post<EnrollmentCodeResponse>("/v1/enrollment-codes", { kind: "machine", for: "new", via: "line" } satisfies CreateEnrollmentCodeRequest),
  /** A yes needs a step-up; a no grants nothing. */
  answer: (id: string, yes: boolean) => http.post<void>(`/v1/adds/${seg(id)}/answer`, { yes } satisfies AnswerAddRequest),
  remove: (id: string) => http.del<void>(`/v1/adds/${seg(id)}`),
};

// Jobs (files-api.md §13.2). Their list comes with the status. Nothing is asked twice by itself: the answer of a machine
// that is away is one too, and a Stop never arrives late (jobs.md §12).
const job = (deviceId: string, jobId: string) => `/v1/devices/${seg(deviceId)}/jobs/${seg(jobId)}`;
export const jobsApi = {
  /** The last `tail` bytes of what it printed, or the end that the hub kept of them. */
  output: (deviceId: string, jobId: string, tail: number) => http.get<JobOutputResponse>(`${job(deviceId, jobId)}/output`, { tail }, { retries: 0 }),
  /** Answers when the job has ended, or when its time to end is over. */
  stop: (deviceId: string, jobId: string) => http.post<JobStopResponse>(`${job(deviceId, jobId)}/stop`),
};

// Push notifications (push.md §7)
export const pushApi = {
  status: () => http.get<PushStatus>("/v1/push"),
  update: (req: UpdatePushRequest) => http.patch<PushStatus>("/v1/push", req),
  /** The endpoint is the key: the same address sent again is the same `PushAddress`. */
  add: (req: AddPushAddressRequest) => http.post<PushAddress>("/v1/push/addresses", req, { retries: 2 }),
  /** `off` for another browser: it turns itself off at its next opening, and does not come back (push.md §6). */
  remove: (id: string, off = false) => http.del<void>(`/v1/push/addresses/${seg(id)}`, off ? { off } : undefined),
  test: (pushId: string) => http.post<PushTestResponse>("/v1/push/test", { pushId } satisfies PushTestRequest),
};

// Sessions (files-api.md §10)
export const sessionsApi = {
  list: (q: { spaceId?: string; archived?: boolean; cursor?: string | null; limit?: number } = {}) =>
    http.get<SessionsPage>("/v1/sessions", q as Query),
  get: (id: string) => http.get<SessionDetail>(sess(id)),
  patch: (id: string, req: UpdateSessionRequest) => http.patch<SessionSummary>(sess(id), req),
  create: (req: CreateSessionRequest) => http.post<SessionRequest>("/v1/sessions", req, { retries: 3 }),
  request: (requestId: string) => http.get<SessionRequest>(`/v1/session-requests/${seg(requestId)}`),
  cancelRequest: (requestId: string) => http.del<SessionRequest>(`/v1/session-requests/${seg(requestId)}`),
  /** Trust the folder that a request, or a session, waits for (files-api.md §10.3, D-344); needs a fresh passkey step-up. */
  trustRequest: (requestId: string, listedAt: number) =>
    http.post<SessionRequest>(`/v1/session-requests/${seg(requestId)}/trust`, { listedAt } satisfies TrustFolderRequest),
  trustSession: (id: string, listedAt: number) => http.post<SessionActionResponse>(`${sess(id)}/trust`, { listedAt } satisfies TrustFolderRequest),
  events: (id: string, q: { afterSeq?: number; beforeSeq?: number; limit?: number }) => http.get<EventsPage>(`${sess(id)}/events`, q),
  resume: (id: string) => http.post<ResumeSessionResponse>(`${sess(id)}/resume`, {}),
  /** One try each, for the three taps that state/sending.ts sends again: `keepalive` gets one out of a page that closes. */
  prompt: (id: string, idempotencyKey: string, content: PromptContentBlock[], keepalive = false) =>
    http.post<PromptResponse>(`${sess(id)}/prompt`, { idempotencyKey, content }, { keepalive, has: "prompt" }),
  deleteQueued: (id: string, promptId: string) => http.del<void>(`${sess(id)}/queue/${seg(promptId)}`),
  /** `turnId`: only that reply is stopped, whatever runs by the time the hub hears of it (files-api.md §10.7). */
  cancel: (id: string, turnId?: string) => http.post<CancelResponse>(`${sess(id)}/cancel`, (turnId ? { turnId } : {}) satisfies CancelRequest, { keepalive: true, has: "sent" }),
  /** Moves a session to the machine the owner picks (files-api.md §10.7): `turn_end` lets a running reply finish first. */
  runOn: (id: string, deviceId: string, when: NonNullable<RunOnRequest["when"]>) =>
    http.post<SessionActionResponse | BringBackUnchangedResponse>(`${sess(id)}/run-on`, { deviceId, when } satisfies RunOnRequest),
  /** Another agent goes on with the conversation (files-api.md §10.10): `turn_end` lets a running reply finish first. */
  changeAgent: (id: string, req: ChangeAgentRequest) => http.post<SessionActionResponse | BringBackUnchangedResponse>(`${sess(id)}/agent`, req, { retries: 3 }),
  cancelAgent: (id: string) => http.post<SessionActionResponse>(`${sess(id)}/agent/cancel`, {}),
  retry: (id: string) => http.post<SessionActionResponse>(`${sess(id)}/retry`, {}),
  /**
   * Changes the agent's permission mode of an open session (files-api.md §10.9, D-143): offered while the session's
   * `canSetAgentMode` is true. A mode that approves by itself needs the approve step-up for a session a laptop runs.
   */
  setAgentMode: (id: string, agentModeId: string) =>
    http.post<SessionActionResponse>(`${sess(id)}/agent-mode`, { agentModeId } satisfies SetAgentModeRequest),
  answerPermission: (id: string, requestId: string, optionId: string, keepalive = false) =>
    http.post<AnswerResponse>(`${sess(id)}/permissions/${seg(requestId)}`, { outcome: { outcome: "selected", optionId } }, { keepalive, has: "resolved" }),
  answerElicitation: (id: string, requestId: string, response: ElicitationAnswer, keepalive = false) =>
    http.post<AnswerResponse>(`${sess(id)}/elicitations/${seg(requestId)}`, { response }, { keepalive, has: "resolved" }),
  purge: (id: string) => http.del<void>(sess(id), { purge: true }),
};

// Projects (files-api.md §6.1). Their list comes with `projects.changed`; state/projects.ts is the one place that calls this.
export const projectsApi = {
  /** null gives the project its folder's name again. */
  rename: (id: string, name: string | null) => http.patch<Project>(`/v1/projects/${seg(id)}`, { name } satisfies UpdateProjectRequest),
  /** Asks a computer to keep a project for itself. The hub waits for its word so long. */
  keep: (id: string, deviceId: string) => http.post<KeepAnswer>(`/v1/projects/${seg(id)}/keep`, { deviceId } satisfies KeepProjectRequest, { limitMs: D.keepHereAskMs + D.webRequestTimeoutMs, has: "state" }),
};

// Files (files-api.md §5, §7–§9)
export const filesApi = {
  entries: (n: string, path: string, cursor?: string | null, limit?: number) =>
    http.get<EntriesPage>(`${ns(n)}/entries`, { path, cursor: cursor ?? undefined, limit }),
  entry: (n: string, path: string, atSeq?: number) => http.get<Entry>(`${ns(n)}/entry`, { path, atSeq }),
  commit: (n: string, req: CommitRequest) => http.post<CommitResult>(`${ns(n)}/commit`, req, { retries: 3 }),
  history: (n: string, path: string, beforeSeq?: number | null) =>
    http.get<HistoryPage>(`${ns(n)}/history`, { path, beforeSeq: beforeSeq ?? undefined }),
  restore: (n: string, req: RestoreRequest) => http.post<CommitResult>(`${ns(n)}/restore`, req, { retries: 3 }),
  deleted: (n: string, prefix: string, cursor?: string | null) =>
    http.get<DeletedPage>(`${ns(n)}/deleted`, { prefix, cursor: cursor ?? undefined }),
  purge: (n: string, paths: string[], idempotencyKey: string) =>
    http.post<PurgeResponse>(`${ns(n)}/purge`, { paths, idempotencyKey }, { retries: 2 }),
  conflicts: (n: string, cursor?: string | null) => http.get<ConflictsPage>(`${ns(n)}/conflicts`, { cursor: cursor ?? undefined }),
  locks: (n: string, prefix = "") => http.get<LocksResponse>(`${ns(n)}/locks`, { prefix }),
  createLock: (n: string, req: CreateLockRequest) => http.post<Lock>(`${ns(n)}/locks`, req),
  refreshLock: (n: string, lockId: string, timeoutS?: number) =>
    http.post<Lock>(`${ns(n)}/locks/${seg(lockId)}/refresh`, timeoutS ? { timeoutS } : {}),
  releaseLock: (n: string, lockId: string, force = false, keepalive = false) =>
    http.del<void>(`${ns(n)}/locks/${seg(lockId)}`, { force }, { keepalive }),
  blobsMissing: (sha256s: string[]) => http.post<BlobsMissingResponse>("/v1/blobs/missing", { sha256s }, { retries: 3 }),
  putBlob: async (sha256: string, bytes: Blob | Uint8Array, signal?: AbortSignal): Promise<BlobPutResponse> => {
    const res = await send("PUT", `/v1/blobs/${seg(sha256)}`, { rawBody: bytes, contentType: "application/octet-stream", signal, retries: 3 });
    return (await res.json()) as BlobPutResponse;
  },
  /** URL of a file's bytes (`attachment` unless an inline type is asked for, files-api.md §9.1). */
  fileUrl: (n: string, path: string, opts: { inline?: boolean; atSeq?: number } = {}) =>
    url(`${ns(n)}/file`, { path, atSeq: opts.atSeq, disposition: opts.inline ? "inline" : "attachment" }),
  zipUrl: (n: string, path: string, name: string) => url(`${ns(n)}/zip`, { path, name }),
  /** Reads a file; returns the bytes and the ETag (the editor's base, files-api.md §11.2). */
  readFile: async (n: string, path: string, signal?: AbortSignal): Promise<{ bytes: Uint8Array; etag: string | null; contentType: string }> => {
    const res = await send("GET", `${ns(n)}/file`, { query: { path, disposition: "attachment" }, signal, retries: 2 });
    const bytes = new Uint8Array(await res.arrayBuffer());
    return { bytes, etag: res.headers.get("ETag"), contentType: res.headers.get("Content-Type") ?? "application/octet-stream" };
  },
  blobUrl: (sha256: string, sessionId: string) => url(`/v1/blobs/${seg(sha256)}`, { sessionId }),
};
