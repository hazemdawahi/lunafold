import agentMessage from "../../../../contracts/examples/stream/CanonicalEvent.agent-message.json" with { type: "json" };
import elicRequested from "../../../../contracts/examples/stream/CanonicalEvent.elicitation-requested.json" with { type: "json" };
import handoffEvent from "../../../../contracts/examples/stream/CanonicalEvent.handoff.json" with { type: "json" };
import permRequested from "../../../../contracts/examples/stream/CanonicalEvent.permission-requested.json" with { type: "json" };
import toolCall from "../../../../contracts/examples/stream/CanonicalEvent.tool-call.json" with { type: "json" };
import turnStarted from "../../../../contracts/examples/stream/CanonicalEvent.turn-started.json" with { type: "json" };
import detailExample from "../../../../contracts/examples/stream/SessionDetail.json" with { type: "json" };
import errorSummary from "../../../../contracts/examples/stream/SessionSummary.error.json" with { type: "json" };
import pausedSummary from "../../../../contracts/examples/stream/SessionSummary.paused.json" with { type: "json" };
import statusExample from "../../../../contracts/examples/files-api/DeploymentStatus.json" with { type: "json" };
import devicesExample from "../../../../contracts/examples/files-api/DevicesResponse.json" with { type: "json" };
import machineExample from "../../../../contracts/examples/files-api/MachineStatus.json" with { type: "json" };
import projectsExample from "../../../../contracts/examples/files-api/ProjectsResponse.json" with { type: "json" };
import guardExample from "../../../../contracts/examples/state/GuardConfirmation.json" with { type: "json" };
import spacesExample from "../../../../contracts/examples/files-api/SpacesResponse.json" with { type: "json" };
import appPasswordsExample from "../../../../contracts/examples/files-api/AppPasswordsResponse.json" with { type: "json" };
import adminRequestExample from "../../../../contracts/examples/files-api/AdminTokenRequest.json" with { type: "json" };
import deletedExample from "../../../../contracts/examples/state/DeletedPage.json" with { type: "json" };
import lockExample from "../../../../contracts/examples/state/Lock.listed-for-others.json" with { type: "json" };
import type { OwnerKey } from "../../../../contracts/ts/src/values.ts";
import {
  D,
  SLEEPING,
  type AppPassword,
  type CanonicalEvent,
  type DeploymentStatus,
  type Device,
  type Entry,
  type GuardConfirmation,
  type KeepAnswer,
  type KeptFolder,
  type Lock,
  type MachineStatus,
  type Project,
  type SessionDetail,
  type SessionRequest,
  type Space,
} from "../../src/contract.ts";
import { makePdf, makePng, makeXlsx } from "./content.ts";
import { CAN_KEEP } from "./keep.ts";
import { createPush, type PushState } from "./push.ts";
import { MOCK_T0, S_ELICIT, S_ERROR, S_LAPTOP, S_LONG, S_MAIN, S_PAUSED, SETUP_CODE, TEST_CREDENTIAL_ID } from "./ids.ts";
import { clone, hashContent, NS, NS2 } from "./util.ts";

// The mock router's state, seeded from contracts/examples.

export { SETUP_CODE, TEST_CREDENTIAL_ID, TEST_USER_HANDLE } from "./ids.ts";

export interface PasskeyRec {
  passkeyId: string;
  credentialId: string;
  name: string;
  createdAt: number;
  lastUsedAt: number | null;
  /** The owner's key that this passkey opens (values.md §11), and what it signed for it. */
  ownerKey?: Omit<OwnerKey, "passkeyId"> & { wrapped: string };
}

export interface WebSessionRec {
  webSessionId: string;
  secret: string;
  createdAt: number;
  lastUsedAt: number;
  expiresAt: number;
  passkeyId: string;
  userAgent: string;
  stepUpAt: number | null;
}

export interface Ceremony {
  kind: "register" | "login" | "join" | "values";
  challenge: string;
  stepUp: boolean;
  /** The text the passkey signs for the owner's yes: to the two modes (auth.md §4.5) or to a project's values (values.md §5.2). */
  statement?: string;
  /** The owner's key that the statement names: kept when the answer brings its private half, wrapped. */
  keep?: { passkeyId: string; sealKey: string; mix: string };
  setup: boolean;
  webSessionId: string | null;
  expiresAt: number;
}

export interface FileRec {
  entry: Entry;
  bytes: Buffer | null;
}

export interface Namespace {
  id: string;
  seq: number;
  files: Map<string, FileRec>;
  history: Map<string, FileRec[]>;
  deleted: Map<string, { deletedSeq: number; deletedAt: number; deviceName: string; lastEntry: Entry }>;
  locks: Lock[];
  /** Folders whose zip the mock refuses (zipMaxEntries). */
  hugeDirs: Set<string>;
}

export interface Failure {
  method: string;
  path: string;
  status: number;
  code: string;
  details: Record<string, unknown>;
  times: number;
  retryAfterMs: number | undefined;
}

export interface State {
  setupCode: string;
  passkeys: PasskeyRec[];
  /** Owner's keys are switched on (`ownerKeysMax` above 0); absent as a hub is today. */
  ownerKeys?: boolean;
  webSessions: Map<string, WebSessionRec>;
  ceremonies: Map<string, Ceremony>;
  status: DeploymentStatus;
  /** The owner's servers beside `status.machine` (mock/adds.ts). */
  moreServers?: MachineStatus[];
  modeChangedAt: number;
  devices: Device[];
  guards: GuardConfirmation[];
  spaces: Space[];
  projects: Project[];
  /** The folders that the hub has closed, and what the next computers that a page asks answer (keep.ts). */
  kept: KeptFolder[];
  keepSays?: KeepAnswer | "silent";
  sessions: Map<string, SessionDetail>;
  events: Map<string, CanonicalEvent[]>;
  /** Oldest seq still retained per session (older pages answer events_purged). */
  retainedFrom: Map<string, number>;
  requests: Map<string, SessionRequest>;
  prompts: Map<string, { body: string; response: unknown }>;
  commits: Map<string, { body: string; response: unknown }>;
  ns: Map<string, Namespace>;
  blobs: Map<string, Buffer>;
  appPasswords: AppPassword[];
  adminRequests: Map<string, { userCode: string; state: string; record: Record<string, unknown> }>;
  log: Array<{ method: string; path: string; query: string; csrf: string | null; body: unknown }>;
  failures: Failure[];
  viewerFrames: Array<Record<string, unknown>>;
  push: PushState;
}

export { S_ELICIT, S_ERROR, S_LAPTOP, S_LONG, S_MAIN, S_PAUSED } from "./ids.ts";
if (detailExample.sessionId !== S_MAIN || pausedSummary.sessionId !== S_PAUSED) throw new Error("ids.ts no longer matches contracts/examples");

const T0 = MOCK_T0;

function ev(sessionId: string, seq: number, eventKey: string, type: string, data: Record<string, unknown>, ts = T0 + seq * 1000): CanonicalEvent {
  return { seq, eventKey, type, ts, contentHash: `${sessionId.slice(0, 8)}-${seq}`, data, deviceId: "dev_01m3f0e8y8fyaaajtar921sh8d", epoch: 4 } as unknown as CanonicalEvent;
}

function agentText(sessionId: string, seq: number, messageId: string, text: string): CanonicalEvent {
  return ev(sessionId, seq, `msg:${messageId}:0`, "acp.update", {
    update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text }, messageId },
    source: "transcript",
    promptId: null,
    recordUuid: null,
    truncated: null,
  });
}

function mainEvents(): CanonicalEvent[] {
  const id = S_MAIN;
  const prompt = (seq: number, turn: string, text: string) =>
    ev(id, seq, `turn:${turn}:start`, "turn.started", { turnId: turn, promptId: `prm_${turn.slice(4)}`, source: "viewer", prompt: [{ type: "text", text }] });
  const end = (seq: number, turn: string) => ev(id, seq, `turn:${turn}:end`, "turn.ended", { turnId: turn, stopReason: "end_turn", error: null });
  return [
    prompt(101, "trn_01m9zm40000000000000000001", "Why do sync bursts never flush?"),
    agentText(
      id,
      102,
      "msg_early1",
      "The debounce in `app/internal/sync/debounce.go` restarts its timer on **every** event:\n\n```go\ntimer.Reset(wait)\n```\n\n| Burst | Flushes |\n|---|---|\n| 10 events/s | never |\n| 1 event/5 s | every time |\n\nSee [the design note](https://example.com/design#debounce). <script>alert(1)</script>",
    ),
    ev(id, 103, "tool:toolu_early1", "acp.update", {
      update: { sessionUpdate: "tool_call", toolCallId: "toolu_early1", title: "Read debounce.go", kind: "read", status: "pending", rawInput: { file_path: "@@LF_SPACE:spc_01m4ct3ve8hmpcbsmmqz5y9jyz@@/lunafold/app/internal/sync/debounce.go" } },
      source: "transcript",
      promptId: null,
      recordUuid: null,
      truncated: null,
    }),
    ev(id, 104, "tool:toolu_early1:result", "acp.update", {
      update: { sessionUpdate: "tool_call_update", toolCallId: "toolu_early1", status: "completed", content: [{ type: "content", content: { type: "text", text: "package sync\n\nfunc (d *Debouncer) Add() { d.timer.Reset(d.wait) }" } }] },
      source: "transcript",
      promptId: null,
      recordUuid: null,
      truncated: null,
    }),
    end(105, "trn_01m9zm40000000000000000001"),
    ev(id, 106, "plan:1", "acp.update", {
      update: { sessionUpdate: "plan", entries: [{ content: "Cap the wait at 2 s", status: "completed", priority: "high" }, { content: "Add a burst test", status: "in_progress", priority: "medium" }] },
      source: "transcript",
      promptId: null,
      recordUuid: null,
      truncated: null,
    }),
    agentText(id, 107, "msg_early2", "I will cap the total wait so a steady burst still flushes."),
    end(108, "trn_01m9zm40000000000000000002"),
    handoffEvent as unknown as CanonicalEvent,
    turnStarted as unknown as CanonicalEvent,
    agentMessage as unknown as CanonicalEvent,
    toolCall as unknown as CanonicalEvent,
    permRequested as unknown as CanonicalEvent,
  ];
}

function longEvents(): CanonicalEvent[] {
  const out: CanonicalEvent[] = [];
  for (let seq = 1; seq <= 450; seq++) out.push(agentText(S_LONG, seq, `msg_long${seq}`, `Step ${seq} of the long refactor.`));
  return out;
}

const ELICIT_REQ = {
  requestId: elicRequested.data.requestId,
  message: "Which branch should I push to? The release notes are at https://docs.example.com@phish.example/notes",
  requestedSchema: {
    type: "object",
    properties: {
      branch: { type: "string", title: "Branch", enum: ["main", "release/0.1"], enumNames: ["main", "release/0.1"] },
      tag: { type: "string", title: "Tag", minLength: 2 },
      notify: { type: "boolean", title: "Notify the team", default: true },
    },
    required: ["branch"],
  },
  toolCallId: null,
};

function sessions(): Map<string, SessionDetail> {
  const main = clone(detailExample) as unknown as SessionDetail;
  const base = clone(errorSummary) as unknown as SessionDetail;
  const elicit = {
    ...base,
    sessionId: S_ELICIT,
    title: "Push the release branch",
    cwd: "lunafold",
    state: "awaiting_permission",
    errorReason: null,
    errorMessage: undefined,
    where: "laptop",
    kind: "acp",
    runnerDeviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d",
    pendingInputs: 1,
    lastSeq: 2,
    lastActivityAt: T0 + 400_000,
    updatedAt: T0 + 400_000,
    queue: [],
    permissions: [],
    elicitations: [{ ...clone(ELICIT_REQ), requestedAt: T0 + 400_000, seq: 2 }],
    currentTurn: { turnId: "trn_01m9zm4e40jfg3debmm1py2yrz", startedAt: T0 + 390_000, promptId: "prm_01m9zm4d4rancj3y4msgagehn9" },
    agentModes: null,
    availableCommands: null,
    configOptions: null,
  } as unknown as SessionDetail;
  const laptop = {
    ...clone(main),
    sessionId: S_LAPTOP,
    title: "Run the migration on the laptop",
    where: "laptop",
    runnerDeviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d",
    lastSeq: 2,
    queue: [],
    queueLength: 0,
    lastActivityAt: T0 + 300_000,
    permissions: [
      {
        requestId: "per_01m9zm4j1023cc1e44xz2renc9",
        toolCall: { toolCallId: "toolu_laptop1", title: "Run make migrate", kind: "execute", status: "pending", rawInput: { command: "make migrate" } },
        options: permRequested.data.options,
        requestedAt: T0 + 300_000,
        seq: 2,
      },
    ],
  } as unknown as SessionDetail;
  const paused = { ...clone(pausedSummary), queue: [], permissions: [], elicitations: [], currentTurn: null, agentModes: null, availableCommands: null, configOptions: null } as unknown as SessionDetail;
  const errored = { ...base, sessionId: S_ERROR, title: "Upgrade the dependencies", lastSeq: 1, lastActivityAt: T0 - 600_000, queue: [], permissions: [], elicitations: [], currentTurn: null, agentModes: null, availableCommands: null, configOptions: null } as unknown as SessionDetail;
  const long = { ...base, sessionId: S_LONG, title: "Long refactor", state: "idle", errorReason: null, errorMessage: undefined, where: "cloud", lastSeq: 450, lastActivityAt: T0 - 900_000, queue: [], permissions: [], elicitations: [], currentTurn: null, agentModes: null, availableCommands: null, configOptions: null } as unknown as SessionDetail;
  // modes.md §4.1: the main session stays on the cloud machine while the laptop is awake; its page offers the switch.
  main.canSwitchToLaptop = true;
  return new Map([main, elicit, laptop, paused, errored, long].map((s) => [s.sessionId, s]));
}

function file(path: string, bytes: Buffer, version: number, deviceName = "Studio MacBook", extra: Partial<Entry> = {}): FileRec {
  const h = hashContent(bytes);
  const entry = {
    path,
    kind: "file",
    version,
    size: bytes.length,
    mtimeMs: T0 + version * 1000,
    exec: false,
    chunks: h.chunks,
    crc32: h.crc32,
    contentId: h.contentId,
    etag: `"${h.contentId}"`,
    deviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d",
    deviceName,
    committedAt: T0 + version * 1000,
    conflictOf: null,
    ...extra,
  } as unknown as Entry;
  return { entry, bytes };
}

function dir(path: string, version: number): FileRec {
  return {
    entry: { path, kind: "dir", version, size: 0, mtimeMs: T0, exec: false, etag: null, deviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d", deviceName: "Studio MacBook", committedAt: T0, conflictOf: null } as unknown as Entry,
    bytes: null,
  };
}

function namespace(id: string, recs: FileRec[], seq: number): Namespace {
  const files = new Map(recs.map((r) => [r.entry.path, r]));
  const history = new Map(recs.map((r) => [r.entry.path, [r]]));
  return { id, seq, files, history, deleted: new Map(), locks: [], hugeDirs: new Set() };
}

function projects(): Namespace {
  const t = (s: string) => Buffer.from(s, "utf8");
  const planOld = file("docs/plan.md", t("# Plan\n\n- Fix the sync debounce\n"), 20);
  const recs = [
    file("README.md", t("# Projects\n\nShared files for Lunafold.\n"), 2),
    dir("docs", 3),
    file("docs/hello.txt", t("hello world\n"), 43, "Studio MacBook"),
    // The server wrote it while the computer did: its copy stands beside it.
    file("docs/plan.md", t("# Plan\n\n- Fix the sync debounce\n- Ship the web page\n- Write the report\n"), 41, "cloud"),
    file("docs/plan (conflict from Studio MacBook 2026-12-16 143005).md", t("# Plan\n\n- Fix the sync debounce (laptop copy)\n"), 44, "Studio MacBook", {
      conflictOf: { path: "docs/plan.md", deviceName: "Studio MacBook", at: 1_797_431_405_000 },
    } as Partial<Entry>),
    file("docs/report.pdf", makePdf("Lunafold quarterly report"), 30),
    file("docs/budget.xlsx", makeXlsx(), 31),
    file("docs/photo.png", makePng(96, 64, [107, 75, 216]), 32),
    file("docs/invoice‮fdp.exe", t("not really an exe\n"), 33),
    file("docs/notes.txt", t("Line one\r\nLine two\r\n"), 34, "cloud"),
    dir(".claude", 4),
    file(".claude/settings.json", t('{\n  "permissions": {}\n}\n'), 5),
    dir("archive", 6),
    file("archive/old.txt", t("old\n"), 7),
    dir("photos", 8),
    file("photos/beach.png", makePng(64, 48, [30, 144, 200]), 9),
    file(".DS_Store", t("\u0000\u0000\u0000\u0001Bud1"), 10),
  ];
  const ns = namespace(NS, recs, 44);
  ns.history.set("docs/plan.md", [planOld, ns.files.get("docs/plan.md")!]);
  ns.hugeDirs.add("archive");
  const del = deletedExample.items[0]!;
  ns.deleted.set(del.path, { deletedSeq: del.deletedSeq, deletedAt: del.deletedAt, deviceName: del.deviceName, lastEntry: del.lastEntry as unknown as Entry });
  ns.history.set(del.path, [{ entry: del.lastEntry as unknown as Entry, bytes: t("ideas for later\n") }]);
  ns.locks.push({ ...(clone(lockExample) as unknown as Lock), path: "docs/budget.xlsx", depth: 0, reason: "open_in_app", holder: { kind: "app_password", id: "apw_01m68df0e8wmmej243f9qjr5mt", name: "Files app" } } as unknown as Lock);
  return ns;
}

function notes(): Namespace {
  return namespace(NS2, [file("todo.md", Buffer.from("- buy milk\n"), 3), file("journal/2026-12.md", Buffer.from("# December\n"), 4), dir("journal", 2)], 12);
}

/** `ourSessions`: a hub that runs sessions of its own (`agentSessions`). Without it no list and no request has one. */
export function createState(opts: { fresh?: boolean; ourSessions?: boolean } = {}): State {
  const status = clone(statusExample) as unknown as DeploymentStatus;
  if (!opts.ourSessions) delete status.agentSessions;
  // All that sleeps as people get Lunafold is awake here; a test of that hub says `mock.status({ awake: null })` (asleep.spec.ts).
  status.awake = SLEEPING.filter((feature) => feature !== "sessions");
  // The machine runs (the cloud session is waiting on it), and is a server of the owner's own that the hub can start and
  // stop; the guard is still open whatever today's date is.
  status.machine = { ...(clone(machineExample) as unknown as DeploymentStatus["machine"]), provider: "own", size: null, region: null, image: null };
  status.guards = [{ ...(clone(guardExample) as unknown as GuardConfirmation), expiresAt: Date.now() + 7 * 86_400_000 }];
  status.spaces = clone(spacesExample.spaces) as unknown as Space[];
  // The socket's first status has the same machines as GET /v1/status.
  status.devices = clone(devicesExample.devices) as unknown as Device[];
  for (const d of status.devices) if (d.kind === "laptop") d.capabilities = [...(d.capabilities ?? []), CAN_KEEP];
  // One warning that needs the owner, and a bucket with the limit that a hub has without a choice of his.
  status.warnings = [{ code: "multiple_credentials", message: "Two sign-ins are set.", details: { agent: "claude" }, deviceId: status.devices[0]!.deviceId }];
  status.settings.storageBudgetBytes = D.storageBudgetBytes;
  status.storage = { kind: "r2", usedBytes: status.spaces.reduce((n, s) => n + s.totalBytes, 0) };
  const ns =new Map([projects(), notes()].map((n) => [n.id, n]));
  const blobs = new Map<string, Buffer>();
  for (const n of ns.values()) {
    for (const versions of n.history.values()) {
      for (const v of versions) {
        if (!v.bytes) continue;
        const h = hashContent(v.bytes);
        let off = 0;
        for (const c of h.chunks) {
          blobs.set(c.sha256, v.bytes.subarray(off, off + c.size));
          off += c.size;
        }
      }
    }
  }
  const events = new Map<string, CanonicalEvent[]>([
    [S_MAIN, mainEvents()],
    [
      S_ELICIT,
      [
        ev(S_ELICIT, 1, "turn:trn_01m9zm4e40jfg3debmm1py2yrz:start", "turn.started", { turnId: "trn_01m9zm4e40jfg3debmm1py2yrz", promptId: "prm_01m9zm4d4rancj3y4msgagehn9", source: "viewer", prompt: [{ type: "text", text: "Prepare the release" }] }),
        ev(S_ELICIT, 2, `elic:${ELICIT_REQ.requestId}`, "elicitation.requested", clone(ELICIT_REQ)),
      ],
    ],
    [S_LAPTOP, [ev(S_LAPTOP, 1, "turn:trn_laptop:start", "turn.started", { turnId: "trn_laptop", promptId: "prm_laptop", source: "viewer", prompt: [{ type: "text", text: "Run the database migration" }] }), { ...(clone(permRequested) as unknown as CanonicalEvent), seq: 2, eventKey: "perm:per_01m9zm4j1023cc1e44xz2renc9", data: { requestId: "per_01m9zm4j1023cc1e44xz2renc9", toolCall: { toolCallId: "toolu_laptop1", title: "Run make migrate", kind: "execute", status: "pending", rawInput: { command: "make migrate" } }, options: permRequested.data.options, source: "acp" } } as unknown as CanonicalEvent]],
    [S_PAUSED, []],
    [S_ERROR, [ev(S_ERROR, 1, "err:1", "session.error", { error: { code: "resume_failed", message: "claude could not resume the session after 3 attempts", retryable: false } })]],
    [S_LONG, longEvents()],
  ]);
  const all = sessions();
  for (const [id, list] of events) {
    const s = all.get(id);
    if (s) s.lastSeq = list[list.length - 1]?.seq ?? 0;
  }
  return {
    setupCode: SETUP_CODE,
    passkeys: opts.fresh ? [] : [{ passkeyId: "psk_01m7674jy84czdz9ccgj27e4q9", credentialId: TEST_CREDENTIAL_ID, name: "iPhone", createdAt: 1_797_000_000_000, lastUsedAt: 1_797_431_405_000 }],
    webSessions: new Map(),
    ceremonies: new Map(),
    status,
    modeChangedAt: 1_797_431_405_000,
    devices: status.devices,
    guards: status.guards,
    spaces: status.spaces,
    projects: clone(projectsExample.projects) as unknown as Project[],
    kept: [],
    sessions: all,
    events,
    retainedFrom: new Map([[S_MAIN, 101]]),
    requests: new Map(),
    prompts: new Map(),
    commits: new Map(),
    ns,
    blobs,
    appPasswords: clone(appPasswordsExample.appPasswords) as unknown as AppPassword[],
    // Created now with the example's lifetime, so the approve screen shows a live expiry.
    adminRequests: new Map([[adminRequestExample.requestId, { userCode: adminRequestExample.userCode, state: "pending", record: { ...(clone(adminRequestExample) as unknown as Record<string, unknown>), createdAt: Date.now(), expiresAt: Date.now() + adminRequestExample.expiresAt - adminRequestExample.createdAt } }]]),
    log: [],
    failures: [],
    viewerFrames: [],
    push: createPush(),
  };
}
