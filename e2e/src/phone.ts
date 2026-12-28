// The owner's phone: the HTTP routes the web page uses (files-api.md), with a web session cookie obtained through
// the real flows (auth.md §2–§7): bootstrap, setup code, passkey registration, sign-in, step-up, app passwords.
import { createHash, randomBytes } from "node:crypto";
import type { DeviceSync } from "../../contracts/ts/src/index.ts";
import type { JoinDoorResponse, JoinRequest } from "../../contracts/ts/src/join.ts";
import type { MachinePower, PowerStopRequest } from "../../contracts/ts/src/power.ts";
import type { ValuesProject, ValuesView, ValuesYes } from "../../contracts/ts/src/values.ts";
import { ANSWER_MS, HttpError, idempotencyKey, requestJson, type JsonResponse } from "./http.ts";
import { SoftAuthenticator, type CreationOptionsJSON, type RequestOptionsJSON } from "./webauthn.ts";

export const SESSION_COOKIE = "__Host-lf_session";

export interface BootstrapRequest {
  laptop: { name: string; appVersion: string; os: "darwin" | "linux" | "windows"; arch: "arm64" | "amd64" };
  space: { name: string; caseInsensitive: boolean };
  machine: { provider: "fly" | "own" | "none"; name: string };
}

export interface Space {
  spaceId: string;
  name: string;
  davName: string;
  caseInsensitive: boolean;
  headSeq: number;
}

export interface Device {
  deviceId: string;
  kind: "laptop" | "machine";
  name: string;
  primary: boolean;
  presence: "online" | "sleeping" | "offline";
  claudeCodeVersion: string | null;
  sealKey?: string;
  /** How far it is behind, by the hub's word (files-api.md §12, D-682). */
  fileSync?: DeviceSync;
}

export interface BootstrapResult {
  deploymentId: string;
  laptop: { device: Device; token: string };
  admin: { token: string };
  machine: { device: Device; token: string } | { enrollmentCode: string; expiresAt: number } | null;
  space: Space;
}

export interface WebSession {
  webSessionId: string;
  passkeyId: string;
  stepUpAt?: number;
}

export interface SessionSummary {
  sessionId: string;
  spaceId: string;
  state: string;
  pausedReason: string | null;
  errorReason: string | null;
  where: "laptop" | "cloud" | "none";
  runnerDeviceId: string | null;
  lastHolderDeviceId: string | null;
  /** Who has the session now, null when nobody has. */
  lease?: unknown;
  epoch: number;
  lastSeq: number;
  queueLength: number;
  /** stream.md §7.1: the session's place is the cloud machine and "Switch to laptop" would move it now. */
  canSwitchToLaptop?: boolean;
  /** stream.md §7.1 (D-452): while paused, the other device that would take the session now ("Continue on <its name>"). */
  continueOn?: string;
  /** stream.md §7.1 (D-129): a move to the laptop waits for the running reply to end. */
  switchAtTurnEnd?: boolean;
  /** The agent's permission mode (ACP currentModeId), null when not known. */
  agentModeId?: string | null;
  /** stream.md §7.1 (D-143): POST /v1/sessions/{id}/agent-mode would be taken now. */
  canSetAgentMode?: boolean;
  /** stream.md §7.1 (D-143): the picked mode no agent runs in yet. */
  wantedAgentModeId?: string;
  agent: string;
  /** stream.md §7.1 (D-739): the sessions of the agents before and after this one in the same conversation. */
  continues?: string;
  continuedBy?: string;
  /** Another agent is asked to go on (handoff.md §13). */
  agentChange?: { agent: string; state: "waiting" | "starting" | "failed"; error?: { code: string; message: string } };
}

/** What a device says about one of its agents (agents.md §3.12). */
export interface AgentStatus {
  agent: string;
  ok: boolean;
  state?: "installing" | "ready" | "sign_in" | "failed" | "unsupported";
  problem?: string;
  phoneModes?: string[];
  signIn?: { id: string; name: string; where: "here" | "terminal" }[];
}

export interface SessionRequest {
  requestId: string;
  state: "pending" | "starting" | "created" | "failed" | "cancelled";
  pausedReason: string | null;
  sessionId: string | null;
  error: { code: string; message: string } | null;
  /** While the request waits for the owner to trust its folder. */
  trust?: TrustCard;
}

/** files-api.md §10.3 (D-344, D-348): what a folder that waits for trust can run, by name. */
export interface TrustCard {
  spaceId: string;
  cwd: string;
  listedAt: number;
  groups: { group: string; count: number; names: string[] }[];
  changes: { group: string; name: string; change: string }[];
  /** While a machine asks for the project's values (values.md §5.6). */
  values?: { deviceId: string; root: string; files: number; names: number; ready: boolean; signIns: string[] };
}

export interface CanonicalEvent {
  seq: number;
  type: string;
  eventKey: string;
  deviceId?: string | null;
  data: Record<string, unknown>;
  [k: string]: unknown;
}

export interface EventsPage {
  events: CanonicalEvent[];
  firstSeq: number;
  lastSeq: number;
  hasMoreBefore: boolean;
  hasMoreAfter: boolean;
}

export interface Entry {
  path: string;
  kind: string;
  size?: number;
  contentId?: string | null;
  version?: number;
  deleted?: boolean;
  [k: string]: unknown;
}

export interface MachineStatus {
  provider: string;
  state: string;
  deviceId: string | null;
  lastError: { code: string; message: string } | null;
  alwaysOn?: boolean;
  /** Stop and Start of a server of the owner's own (power.md §14). */
  power?: MachinePower;
}

/** A bootstrap token (auth.md §1: `lfb_` + 43 base64url characters) and the SHA-256 the Worker secret holds. */
export function newBootstrapToken(): { token: string; sha256: string } {
  const token = `lfb_${randomBytes(32).toString("base64url")}`;
  return { token, sha256: createHash("sha256").update(token).digest("hex") };
}

export class Phone {
  readonly url: string;
  readonly origin: string;
  readonly userAgent: string;
  readonly authenticator = new SoftAuthenticator();
  private cookie: string | null = null;
  webSession: WebSession | null = null;

  constructor(url: string, origin: string, userAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) Lunafold-E2E") {
    this.url = url;
    this.origin = origin;
    this.userAgent = userAgent;
  }

  get sessionCookie(): string | null {
    return this.cookie;
  }

  // ---- Credentials other than the web session (setup's side of the flows) ----

  async bootstrap(token: string, body: BootstrapRequest): Promise<BootstrapResult> {
    const res = await requestJson<BootstrapResult>(`${this.url}/v1/bootstrap`, {
      body,
      headers: { authorization: `Bearer ${token}`, "user-agent": this.userAgent },
    });
    return res.body;
  }

  async mintSetupCode(adminToken: string): Promise<{ code: string; url: string; expiresAt: number }> {
    return (await this.bearer<{ code: string; url: string; expiresAt: number }>(adminToken, "POST", "/v1/setup-codes", {})).body;
  }

  async createEnrollmentCode(adminToken: string, name: string): Promise<{ code: string; expiresAt: number }> {
    return (await this.bearer<{ code: string; expiresAt: number }>(adminToken, "POST", "/v1/enrollment-codes", { kind: "machine", name })).body;
  }

  bearer<T>(token: string, method: string, path: string, body?: unknown, accept?: number[]): Promise<JsonResponse<T>> {
    return requestJson<T>(`${this.url}${path}`, {
      method,
      body,
      accept,
      headers: { authorization: `Bearer ${token}`, "user-agent": this.userAgent },
    });
  }

  // ---- Passkeys and the web session ----

  /** The page at /setup#code=…: registers this phone's passkey with the setup code and keeps the web session. */
  async registerPasskey(setupCode: string, name = "E2E phone"): Promise<{ passkeyId: string }> {
    const opts = await this.web<{ ceremonyId: string; optionsJSON: CreationOptionsJSON }>("POST", "/v1/auth/register/options", { setupCode });
    const response = this.authenticator.create(opts.body.optionsJSON, this.origin);
    const res = await this.web<{ passkey: { passkeyId: string }; webSession: WebSession }>("POST", "/v1/auth/register/verify", {
      ceremonyId: opts.body.ceremonyId,
      response,
      name,
    });
    if (this.cookie === null) throw new Error("passkey registration set no session cookie");
    this.webSession = res.body.webSession;
    return res.body.passkey;
  }

  /** Passkey sign-in (discoverable credential): a new web session. */
  async signIn(): Promise<WebSession> {
    this.cookie = null;
    const opts = await this.web<{ ceremonyId: string; optionsJSON: RequestOptionsJSON }>("POST", "/v1/auth/login/options", {});
    const response = this.authenticator.get(opts.body.optionsJSON, this.origin);
    const res = await this.web<{ webSession: WebSession }>("POST", "/v1/auth/login/verify", { ceremonyId: opts.body.ceremonyId, response });
    if (this.cookie === null) throw new Error("sign-in set no session cookie");
    this.webSession = res.body.webSession;
    return res.body.webSession;
  }

  /** Step-up (auth.md §4.4): a passkey assertion on the current web session. */
  async stepUp(): Promise<void> {
    const opts = await this.web<{ ceremonyId: string; optionsJSON: RequestOptionsJSON }>("POST", "/v1/auth/login/options", { stepUp: true });
    const response = this.authenticator.get(opts.body.optionsJSON, this.origin);
    await this.web("POST", "/v1/auth/login/verify", { ceremonyId: opts.body.ceremonyId, response });
  }

  /**
   * The owner's yes to Auto mode and Bypass permissions (auth.md §4.5): one passkey assertion over the hash of what it
   * allows, which the router asks for by name. Returns the statement that was signed.
   */
  async giveYes(): Promise<string> {
    const { ceremonyId, optionsJSON, statement } = (await this.web<{ ceremonyId: string; optionsJSON: RequestOptionsJSON; statement?: string }>("POST", "/v1/auth/login/options", { stepUp: true, ownerYes: true })).body;
    if (statement === undefined) throw new Error("the router asked for a step-up, not for the owner's yes");
    if (createHash("sha256").update(statement).digest("base64url") !== optionsJSON.challenge) throw new Error("the challenge is not the hash of the statement");
    await this.web("POST", "/v1/auth/login/verify", { ceremonyId, response: this.authenticator.get(optionsJSON, this.origin) });
    return statement;
  }

  /** "Turn off" in the settings (DELETE /v1/owner-yes): no passkey, since it only takes away. */
  async endYes(): Promise<void> {
    await this.web("DELETE", "/v1/owner-yes");
  }

  async me(): Promise<{ webSession: WebSession; passkeyId: string }> {
    return (await this.web<{ webSession: WebSession; passkeyId: string }>("GET", "/v1/auth/me")).body;
  }

  /** App password for WebDAV (auth.md §7): needs a fresh step-up. */
  async createAppPassword(name: string, spaces: string[] | null = null, readOnly = false): Promise<{ appPasswordId: string; password: string }> {
    await this.stepUp();
    const res = await this.web<{ appPassword: { appPasswordId: string }; password: string }>("POST", "/v1/app-passwords", { name, spaces, readOnly });
    return { appPasswordId: res.body.appPassword.appPasswordId, password: res.body.password };
  }

  /** A cookie-authenticated request as the web page sends it (auth.md §8). */
  async web<T>(method: string, path: string, body?: unknown, accept?: number[]): Promise<JsonResponse<T>> {
    const headers: Record<string, string> = { origin: this.origin, "user-agent": this.userAgent };
    if (this.cookie !== null) headers.cookie = `${SESSION_COOKIE}=${this.cookie}`;
    if (method !== "GET" && method !== "HEAD") headers["lunafold-request"] = "1";
    const res = await requestJson<T>(`${this.url}${path}`, { method, body, headers, accept });
    this.takeCookie(res.headers);
    return res;
  }

  private takeCookie(headers: Headers): void {
    for (const c of headers.getSetCookie()) {
      const [pair, ...attrs] = c.split(";");
      const eq = pair?.indexOf("=") ?? -1;
      if (pair === undefined || eq < 0 || pair.slice(0, eq).trim() !== SESSION_COOKIE) continue;
      const cleared = attrs.some((a) => /^\s*max-age=0\s*$/i.test(a));
      this.cookie = cleared ? null : pair.slice(eq + 1).trim();
    }
  }

  // ---- What the web page shows and does ----

  async status(): Promise<Record<string, unknown>> {
    return (await this.web<Record<string, unknown>>("GET", "/v1/status")).body;
  }

  async devices(): Promise<Device[]> {
    return (await this.web<{ devices: Device[] }>("GET", "/v1/devices")).body.devices;
  }

  async spaces(): Promise<Space[]> {
    return (await this.web<{ spaces: Space[] }>("GET", "/v1/spaces")).body.spaces;
  }

  // ---- A new computer (auth.md §4.7) ----

  /** "Add a computer": the line for the new computer, after a step-up. */
  async addComputer(): Promise<JoinDoorResponse> {
    await this.stepUp();
    return (await this.web<JoinDoorResponse>("POST", "/v1/join-doors", {})).body;
  }

  /** The cards of the computers that ask to join, as every signed-in page shows them. */
  async joins(): Promise<JoinRequest[]> {
    return ((await this.status()).joins as JoinRequest[] | undefined) ?? [];
  }

  /** The number typed on a card, then "Let it in": the passkey signs the statement that has the number. */
  async letIn(requestId: string, number: string): Promise<JoinRequest> {
    const path = `/v1/join-requests/${requestId}/yes`;
    const { ceremonyId, optionsJSON, statement } = (await this.web<{ ceremonyId: string; optionsJSON: RequestOptionsJSON; statement?: string }>("POST", `${path}/options`, { number })).body;
    if (createHash("sha256").update(statement ?? "").digest("base64url") !== optionsJSON.challenge) throw new Error("the challenge is not the hash of the statement");
    return (await this.web<JoinRequest>("POST", path, { ceremonyId, response: this.authenticator.get(optionsJSON, this.origin) })).body;
  }

  /** "Remove" at a device (DELETE /v1/devices/{id}). */
  async removeDevice(deviceId: string): Promise<void> {
    await this.stepUp();
    await this.web("DELETE", `/v1/devices/${deviceId}`);
  }

  /** Where a new session starts that names no device (PUT /v1/mode, D-451). It moves none. */
  async setMode(mode: "auto" | "laptop" | "cloud"): Promise<void> {
    await this.web("PUT", "/v1/mode", { mode });
  }

  async machine(): Promise<MachineStatus> {
    return (await this.web<MachineStatus>("GET", "/v1/machine")).body;
  }

  async machineAction(action: "start" | "stop", body: Record<string, unknown> = {}, accept?: number[]): Promise<JsonResponse<MachineStatus>> {
    return this.web<MachineStatus>("POST", `/v1/machine/${action}`, body, accept);
  }

  /** Stop on a server's card (power.md §14): the replies end first, everything is saved, then it goes off. */
  async stopServer(deviceId: string, body: PowerStopRequest = {}, accept?: number[]): Promise<JsonResponse<MachineStatus>> {
    return this.web<MachineStatus>("POST", `/v1/machines/${deviceId}/stop`, body, accept);
  }

  /** Start on the card. It costs money, so it needs an unlock (`stepUp`) unless it only takes a stop back. */
  async startServer(deviceId: string, accept?: number[]): Promise<JsonResponse<MachineStatus>> {
    return this.web<MachineStatus>("POST", `/v1/machines/${deviceId}/start`, {}, accept);
  }

  /** The one tap for a start key (power.md §8.6): a computer that is on makes it. */
  async offerKey(deviceId: string): Promise<void> {
    await this.stepUp();
    await this.web("POST", `/v1/machines/${deviceId}/start-key`, {}, [202]);
  }

  /** POST and DELETE /v1/agents (files-api.md §12.1), with the passkey: the agents that the owner added, after it. */
  async addAgent(kind: string): Promise<string[]> {
    await this.stepUp();
    return (await this.web<{ agents: string[] }>("POST", "/v1/agents", { kind })).body.agents;
  }

  async removeAgent(kind: string): Promise<string[]> {
    await this.stepUp();
    return (await this.web<{ agents: string[] }>("DELETE", `/v1/agents/${kind}`)).body.agents;
  }

  /** What a device says about an agent, as the hub shows it; undefined while it says nothing. */
  async agentOn(deviceId: string, kind: string): Promise<AgentStatus | undefined> {
    const device = (await this.devices()).find((d) => d.deviceId === deviceId) as (Device & { agents: AgentStatus[] }) | undefined;
    return device?.agents.find((a) => a.agent === kind);
  }

  /** Another agent goes on with the conversation (POST /v1/sessions/{id}/agent, files-api.md §10.10). */
  async changeAgent(sessionId: string, agent: string, o: { when?: "turn_end" | "now"; prompt?: string; key?: string } = {}, accept?: number[]): Promise<JsonResponse<{ session?: SessionSummary; changed?: boolean; error?: { code: string; details?: Record<string, unknown> } }>> {
    const prompt = o.prompt === undefined ? undefined : [{ type: "text", text: o.prompt }];
    return this.web("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/agent`, { idempotencyKey: o.key ?? idempotencyKey(), agent, when: o.when ?? "turn_end", prompt }, accept);
  }

  /** The owner takes the change back before the new agent has answered: the session is as before. */
  async cancelAgentChange(sessionId: string): Promise<SessionSummary> {
    return (await this.web<{ session: SessionSummary }>("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/agent/cancel`, {}, [202])).body.session;
  }

  /**
   * POST /v1/sessions (files-api.md §10.3) with a text prompt, in the mode that asks when none is named; `deviceId` picks
   * the device it starts on (D-452).
   */
  async createSession(spaceId: string, prompt: string | null, cwd = "", agentModeId?: string, deviceId?: string, agent = "claude"): Promise<SessionRequest> {
    const res = await this.web<SessionRequest>("POST", "/v1/sessions", {
      idempotencyKey: idempotencyKey(),
      agent,
      spaceId,
      cwd,
      prompt: prompt === null ? null : [{ type: "text", text: prompt }],
      agentModeId,
      deviceId,
    });
    return res.body;
  }

  /** An answer to a permission question (files-api.md §10.8). */
  async answerPermission(sessionId: string, requestId: string, optionId: string): Promise<void> {
    await this.web("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/permissions/${requestId}`, { outcome: { outcome: "selected", optionId } });
  }

  async sessionRequest(requestId: string): Promise<SessionRequest> {
    return (await this.web<SessionRequest>("GET", `/v1/session-requests/${requestId}`)).body;
  }

  /** Trust on a folder's card (files-api.md §10.3, D-344): a passkey step-up, then the tap on the list that was shown. */
  async trustRequest(requestId: string, card: TrustCard): Promise<SessionRequest> {
    await this.stepUp();
    return this.tapTrust(requestId, card);
  }

  /** The tap alone, which a passkey prompt just before it lets through. */
  private async tapTrust(requestId: string, card: TrustCard): Promise<SessionRequest> {
    return (await this.web<SessionRequest>("POST", `/v1/session-requests/${requestId}/trust`, { listedAt: card.listedAt })).body;
  }

  /** The tap on a card that asks for the project's values too: one passkey prompt gives the yes and trusts the folder (values.md §5.6). */
  async trustWithValues(requestId: string, card: TrustCard): Promise<{ request: SessionRequest; yes: ValuesYes }> {
    if (card.values === undefined) throw new Error("the card asks for no values");
    const yes = await this.allowValues({ spaceId: card.spaceId, root: card.values.root }, card.values.deviceId);
    return { request: await this.tapTrust(requestId, card), yes };
  }

  /** The same for a session whose prompt waits (D-348). */
  async trustSession(sessionId: string, card: TrustCard): Promise<void> {
    await this.stepUp();
    await this.web("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/trust`, { listedAt: card.listedAt }, [202]);
  }

  /** GET /v1/values (values.md §4.3): the names of environment values, who has a copy of them, and the yeses. */
  async values(): Promise<ValuesView> {
    return (await this.web<ValuesView>("GET", "/v1/values")).body;
  }

  /** The owner's yes to a project's values on a machine (values.md §5.2), signed by the passkey; null: every one of them. */
  async allowValues(project: ValuesProject | null, deviceId: string | null): Promise<ValuesYes> {
    const opts = await this.web<{ ceremonyId: string; optionsJSON: RequestOptionsJSON }>("POST", "/v1/values/yes/options", { project, deviceId });
    const response = this.authenticator.get(opts.body.optionsJSON, this.origin);
    return (await this.web<ValuesYes>("POST", "/v1/values/yes", { ceremonyId: opts.body.ceremonyId, response })).body;
  }

  /** DELETE /v1/values/yes/{id} (values.md §5.4). */
  async takeValuesBack(yesId: string): Promise<void> {
    await this.web("DELETE", `/v1/values/yes/${yesId}`);
  }

  async session(sessionId: string): Promise<SessionSummary & Record<string, unknown>> {
    return (await this.web<SessionSummary & Record<string, unknown>>("GET", `/v1/sessions/${encodeURIComponent(sessionId)}`)).body;
  }

  async prompt(sessionId: string, text: string): Promise<{ prompt: { promptId: string }; position: number }> {
    const res = await this.web<{ prompt: { promptId: string }; position: number }>("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/prompt`, {
      idempotencyKey: idempotencyKey(),
      content: [{ type: "text", text }],
    });
    return res.body;
  }

  /**
   * The owner picks the device the session runs on (POST /v1/sessions/{id}/run-on, files-api.md §10.7): `turn_end` (also
   * with no `when`) lets a running reply end where it runs, `now` stops it there. 202 `{session}`, or 200 `{changed:
   * false}` when the session is there already; statuses in `accept` come back instead of being thrown.
   */
  async runOn(sessionId: string, deviceId: string, when?: "now" | "turn_end", accept?: number[]): Promise<JsonResponse<{ session?: SessionSummary & Record<string, unknown>; changed?: boolean; error?: { code: string } }>> {
    return this.web("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/run-on`, { deviceId, when }, accept);
  }

  /**
   * "Switch to laptop" (POST /v1/sessions/{id}/bring-back, files-api.md §10.7): `turn_end` lets a running reply end on
   * the cloud machine first, `now` stops it there; no `when` sends no body field (now). 202 `{session}`, or 200
   * `{changed: false}` when the session is not on the cloud machine.
   */
  async switchToLaptop(sessionId: string, when?: "now" | "turn_end"): Promise<JsonResponse<{ session?: SessionSummary & Record<string, unknown>; changed?: boolean }>> {
    return this.web("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/bring-back`, when === undefined ? {} : { when }, [200, 202]);
  }

  /**
   * The mode picker (POST /v1/sessions/{id}/agent-mode, files-api.md §10.9): 202 `{session}`; statuses in `accept`
   * come back instead of being thrown.
   */
  async setAgentMode(sessionId: string, agentModeId: string, accept?: number[]): Promise<JsonResponse<{ session?: SessionSummary & Record<string, unknown>; error?: { code: string; details?: Record<string, unknown> } }>> {
    return this.web("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/agent-mode`, { agentModeId }, accept);
  }

  /** Every canonical event of a session, oldest first (pages of files-api.md §10.4). */
  async allEvents(sessionId: string): Promise<CanonicalEvent[]> {
    const out: CanonicalEvent[] = [];
    let after = 0;
    for (;;) {
      const page = (await this.web<EventsPage>("GET", `/v1/sessions/${encodeURIComponent(sessionId)}/events?afterSeq=${after}`)).body;
      out.push(...page.events);
      if (!page.hasMoreAfter || page.events.length === 0) return out;
      after = page.lastSeq;
    }
  }

  /**
   * Every live file of a space namespace, recursively (files-api.md §7.2), path → entry. The walk lists one folder at
   * a time, so it is no snapshot: a folder deleted after its parent was listed answers `404 not_found` (§7.2). Such a
   * folder is skipped, with whatever the walk took from its earlier pages, once its entry (§7.3) shows it is no longer
   * a live folder; a 404 for a folder that is still live is the router's error and is thrown.
   */
  async tree(ns: string): Promise<Map<string, Entry>> {
    const files = new Map<string, Entry>();
    const walk = async (dir: string): Promise<void> => {
      let cursor: string | null = null;
      do {
        const q: string = `path=${encodeURIComponent(dir)}${cursor === null ? "" : `&cursor=${encodeURIComponent(cursor)}`}`;
        let page: { entries: Entry[]; nextCursor: string | null };
        try {
          page = (await this.web<{ entries: Entry[]; nextCursor: string | null }>("GET", `/v1/ns/${ns}/entries?${q}`)).body;
        } catch (err) {
          if (dir === "" || !(err instanceof HttpError) || err.status !== 404 || (await this.liveDir(ns, dir))) throw err;
          for (const p of [...files.keys()]) if (p.startsWith(`${dir}/`)) files.delete(p);
          return;
        }
        for (const e of page.entries) {
          if (e.deleted === true) continue;
          if (e.kind === "dir") await walk(e.path);
          else files.set(e.path, e);
        }
        cursor = page.nextCursor;
      } while (cursor !== null);
    };
    await walk("");
    return files;
  }

  /** Whether `path` is a live folder now (GET /v1/ns/{ns}/entry, files-api.md §7.3). */
  private async liveDir(ns: string, path: string): Promise<boolean> {
    const res = await this.web<Entry & { entry?: Entry }>("GET", `/v1/ns/${ns}/entry?path=${encodeURIComponent(path)}`, undefined, [404]);
    if (res.status === 404) return false;
    const e = res.body.entry ?? res.body;
    return e.kind === "dir" && e.deleted !== true;
  }

  /** GET /v1/ns/{ns}/file (files-api.md §9.1), the whole file within `timeoutMs`. */
  async download(ns: string, path: string, timeoutMs = ANSWER_MS): Promise<Buffer> {
    const headers: Record<string, string> = { origin: this.origin, "user-agent": this.userAgent };
    if (this.cookie !== null) headers.cookie = `${SESSION_COOKIE}=${this.cookie}`;
    const res = await fetch(`${this.url}/v1/ns/${ns}/file?path=${encodeURIComponent(path)}`, { headers, signal: AbortSignal.timeout(timeoutMs) });
    if (res.status !== 200) throw new Error(`download ${path}: ${res.status} ${await res.text()}`);
    return Buffer.from(await res.arrayBuffer());
  }
}
