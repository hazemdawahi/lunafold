import type { DataViewChangedMsg, DeploymentStatus, MeResponse, OwnerYesStatus, RouterToViewerMsg, SessionRequest, SessionSummary, Topic } from "../contract.ts";
import { describeError, isApiError } from "../api/errors.ts";
import { onReached, onUnauthorized } from "../api/http.ts";
import { authApi, sessionsApi, statusApi } from "../api/routes.ts";
import { browserEnv, viewerUrl, ViewerClient, type ConnState, type PageScreen } from "../api/viewer.ts";
import { baseName } from "../files/paths.ts";
import { backoffDelay } from "../lib/backoff.ts";
import { serverClock } from "../lib/clock.ts";
import { noteOwnAgents } from "./agents.ts";
import { withoutAnswered } from "./onWay.ts";
import type { HubKept, HubProjects } from "./projects.ts";
import type { Above, Remembered } from "./remember.ts";
import { applySessionsChanged, mergeSessionsPage, requestNeedsOwner, SessionsSnapshot, type SessionMap } from "./sessions.ts";
import { hubWaits, LEAVING_KEY, noteBack, noteLeaving, tellHub } from "./signOut.ts";
import { createStore, Emitter } from "./store.ts";

export type Theme = "auto" | "light" | "dark";

export interface ToastAction {
  /** "Undo". */
  label: string;
  run: () => void;
}

export interface Toast {
  id: number;
  text: string;
  kind: "info" | "error" | "success";
  /** The toast's one button; a toast without one takes no taps. */
  action?: ToastAction;
}

/** Where a new session starts when a screen asks for one: a project's folder, or nowhere in particular. */
export interface NewSessionAt {
  spaceId: string | null;
  cwd: string | null;
}

export interface AppState {
  auth: "unknown" | "signed_in" | "signed_out" | "offline";
  me: MeResponse | null;
  /** Router time of the last step-up in this web session (auth.md §4.4). */
  stepUpAt: number | null;
  conn: ConnState;
  /**
   * Whether Lunafold runs sessions of its own here (`agentSessions` of the status, D-1081). It is the one question that the
   * page asks about that: with `true` it is the page with sessions (ui/shell/AppShell.tsx), else the workspace
   * (ui/shell/WorkspaceShell.tsx). Until the hub has answered it is what the last status in this browser said.
   */
  ourSessions: boolean;
  status: DeploymentStatus | null;
  sessions: SessionMap;
  sessionsLoaded: boolean;
  /**
   * True while the page shows its copy of last time and the hub has not answered yet (state/remember.ts). Rows open then,
   * and nothing else can be pressed: what a button would do may be long done.
   */
  stale: boolean;
  /** How many things needed the owner last time: the count until the hub has answered. */
  lastNeeds: number;
  /** How many jobs there were last time: their list has that room until the hub has said how many there are. */
  lastJobs: number;
  /** How much room the first screen had over its lists when all of it was there last, for the next start. */
  lastAbove: Above | null;
  /** When the hub was last heard, with news or without: how old the page is while it is away. Null before the first time. */
  heardAt: number | null;
  /** The last request never got through to the hub (api/http.ts). */
  unreached: boolean;
  /** Cloudflare's limit is reached and the hub answers nothing else: the sentence for that, with its time. */
  rests: string | null;
  /** The projects of each linked folder (state/projects.ts). */
  projects: HubProjects;
  /** The closed folders of each: a computer keeps them for itself (contracts/keep-here.md §5). */
  kept: HubKept;
  /** What a computer said when it had not finished a click, by `<space>:<folder>`: the project's row says it until the hub has closed the folder. */
  keeping: Readonly<Record<string, string>>;
  /** The live connection has sent the sessions: a linked folder whose list is not here by then has none (ui/projects/known.ts). */
  projectsCame: boolean;
  /** The New session sheet, which the shell shows over any screen; null while it is closed. */
  newSession: NewSessionAt | null;
  /** Session requests that wait, for the owner (a folder's trust, a sign-in) or for their machine, or failed (`sessions.changed.requests`). */
  requests: SessionRequest[];
  /** The one of them whose question is open: the shell shows its sheet, whatever the screen. */
  openRequest: SessionRequest | null;
  toasts: Toast[];
  theme: Theme;
}

const THEME_KEY = "lunafold.theme";

function initialTheme(): Theme {
  try {
    const t = localStorage.getItem(THEME_KEY);
    return t === "light" || t === "dark" ? t : "auto";
  } catch {
    return "auto";
  }
}

/**
 * The side of the page that this browser showed last, "on" with sessions of our own and no entry without them: it is known
 * before anything is drawn, so nobody sees the other side for a moment (D-1061).
 */
export const OUR_SESSIONS_KEY = "lunafold.sessions";

function sessionsLastTime(): boolean {
  try {
    return localStorage.getItem(OUR_SESSIONS_KEY) === "on";
  } catch {
    return false;
  }
}

function keepSide(on: boolean): void {
  try {
    if (on) localStorage.setItem(OUR_SESSIONS_KEY, "on");
    else localStorage.removeItem(OUR_SESSIONS_KEY);
  } catch {
    // private mode
  }
}

export const app = createStore<AppState>({
  auth: "unknown",
  me: null,
  stepUpAt: null,
  conn: { kind: "idle" },
  ourSessions: sessionsLastTime(),
  status: null,
  sessions: {},
  sessionsLoaded: false,
  stale: false,
  lastNeeds: 0,
  lastJobs: 0,
  lastAbove: null,
  heardAt: null,
  unreached: false,
  rests: null,
  projects: {},
  kept: {},
  keeping: {},
  projectsCame: false,
  newSession: null,
  requests: [],
  openRequest: null,
  toasts: [],
  theme: initialTheme(),
});

/** The live connection is gone, or was never there. For a moment that is nothing; what the page says after that is in ui/hooks.ts. */
export const connectionCut = (s: AppState): boolean => (s.auth === "signed_in" || s.stale) && (s.conn.kind === "connecting" || s.conn.kind === "waiting");

/** Whether the page knows of a reason why its next request will not get through: a failure now is the network's. */
export function hubAway(): boolean {
  const s = app.get();
  return navigator.onLine === false || s.auth === "offline" || connectionCut(s);
}

/** `files.changed` for subscribed namespaces (stream.md §6). */
export const filesChanged = new Emitter<{ namespace: string; seq: number }>();
/** `session.changed`, `session.events`, `session.ephemeral` for open sessions. */
export const sessionMessages = new Emitter<RouterToViewerMsg>();
/** `data.view_changed`: the linked folder whose big files have news (state/bigFiles.ts). */
export const bigFilesChanged = new Emitter<string>();

/** A short message stays so long: what went wrong longer than the rest, and one with a way back longest (state/optimistic.ts). */
const STAYS_MS: Record<Toast["kind"], number> = { info: 4500, success: 4500, error: 7000 };

let toastId = 1;
/** Says what the screen does not show, or why something was put back. `action` is its one button ("Undo"). Gives back its number. */
export function toast(text: string, kind: Toast["kind"] = "info", ttlMs = STAYS_MS[kind], action?: ToastAction): number {
  const t: Toast = { id: toastId++, text, kind, ...(action ? { action } : {}) };
  app.set((s) => ({ toasts: [...s.toasts.slice(-2), t] }));
  setTimeout(() => dismissToast(t.id), ttlMs);
  return t.id;
}

export function dismissToast(id: number): void {
  if (app.get().toasts.some((t) => t.id === id)) app.set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) }));
}

/** Opens the New session sheet, in a project's folder when one is given. The shell shows it. */
export function openNewSession(at: Partial<NewSessionAt> = {}): void {
  app.set({ newSession: { spaceId: at.spaceId ?? null, cwd: at.cwd ?? null } });
}

export function closeNewSession(): void {
  if (app.get().newSession) app.set({ newSession: null });
}

export function setTheme(theme: Theme): void {
  try {
    localStorage.setItem(THEME_KEY, theme);
  } catch {
    // private mode
  }
  app.set({ theme });
}

let viewer: ViewerClient | null = null;
const sessionsSnapshot = new SessionsSnapshot();
const topicRefs = new Map<Topic, number>();
const BASE_TOPICS: Topic[] = ["sessions", "status"];

function syncTopics(): void {
  viewer?.setTopics([...BASE_TOPICS, ...[...topicRefs.entries()].filter(([, n]) => n > 0).map(([t]) => t)]);
}

/** Adds a topic while a screen needs it; returns the release function. */
export function retainTopic(topic: Topic): () => void {
  topicRefs.set(topic, (topicRefs.get(topic) ?? 0) + 1);
  syncTopics();
  return () => {
    const n = (topicRefs.get(topic) ?? 1) - 1;
    if (n <= 0) topicRefs.delete(topic);
    else topicRefs.set(topic, n);
    syncTopics();
  };
}

export function getViewer(): ViewerClient | null {
  return viewer;
}

/** What the start of the page does for sessions of our own only (state/ours.ts): what the page shows, for the rings, and what rang. */
export interface OurStart {
  screenNow(): PageScreen;
  look(): Promise<void>;
}

/** Null until the part of the page with sessions is there: a page without them loads none of it. */
let ours: OurStart | null = null;

/** Called once by state/ours.ts, when its download is there. */
export function withOurs(start: OurStart): void {
  ours = start;
  tellScreen();
  if (app.get().auth === "signed_in") void start.look();
}

/** Tells the hub what the page shows (push.md §4): only a page with sessions says it. */
export function tellScreen(): void {
  if (ours && app.get().ourSessions) viewer?.setScreen(ours.screenNow());
}

function lookAtRings(): void {
  if (ours && app.get().ourSessions) void ours.look();
}

/** Requests whose sheet was closed while they were starting, or waited for their machine. */
const left = new Set<string>();

/** Only a folder's question has a sheet. For one that failed, or waits for something else, Home has a card (state/needs.ts). */
const asks = (r: SessionRequest | undefined): r is SessionRequest => r?.pausedReason === "trust_needed";

/**
 * The New session sheet closed before the session was there: if its folder then needs the owner, the question opens by
 * itself, once. That can be long after: one that waits for its machine is in the list, and asks when that is there.
 */
export function leaveRequest(requestId: string): void {
  const listed = app.get().requests.find((r) => r.requestId === requestId);
  if (asks(listed)) app.set({ openRequest: listed });
  else if (!listed || !requestNeedsOwner(listed)) left.add(requestId);
}

// The copy of last time, until the hub has answered (state/remember.ts).

/** The sessions of the copy, by their very objects: one the hub has sent since is another object. */
let copied = new WeakSet<SessionSummary>();
/** What the hub has said since the page opened or somebody signed in: who is signed in, and the two lists. */
const NOTHING_YET = { me: false, status: false, sessions: false };
let answered = { ...NOTHING_YET };
let heardAt: number | null = null;

/** Shows what the page knew last time, before it asks the hub (main.tsx). */
export function showLastLook(last: Remembered): void {
  copied = new WeakSet(Object.values(last.sessions));
  answered = { ...NOTHING_YET };
  heardAt = last.savedAt;
  noteOwnAgents(last.status.devices, last.status.settings?.agents);
  // A copy from before the hub's sessions were turned off still has some.
  app.set({ status: last.status, sessions: app.get().ourSessions ? last.sessions : {}, sessionsLoaded: true, projects: last.projects, kept: last.kept, lastNeeds: last.needs, lastJobs: last.jobs, lastAbove: last.above, heardAt, stale: true });
}

/** One part of the hub's answer is here; with all three the page is fresh. */
function settled(s: AppState, part: keyof typeof answered): Partial<AppState> {
  heardAt = Date.now();
  answered[part] = true;
  return s.stale && answered.me && answered.status && answered.sessions ? { stale: false } : {};
}

/** Without the sessions that are only in the copy: the hub's whole list did not have them. */
function withoutCopied(sessions: SessionMap): SessionMap {
  return Object.fromEntries(Object.entries(sessions).filter(([, x]) => !copied.has(x)));
}

let statusAt = 0;
function statusCame(status: DeploymentStatus): void {
  statusAt = Date.now();
  serverClock.sync(status.serverTime);
  noteOwnAgents(status.devices, status.settings?.agents);
  const ourSessions = status.agentSessions === true;
  const turned = ourSessions !== app.get().ourSessions;
  keepSide(ourSessions);
  app.set((s) => {
    // The copy is of another deployment at the same address: nothing of it holds.
    const other = s.stale && s.status !== null && s.status.deploymentId !== status.deploymentId;
    return {
      status,
      ourSessions,
      lastJobs: 0,
      ...(other ? { sessions: withoutCopied(s.sessions), projects: {}, kept: {} } : {}),
      // Without sessions of our own none are on their way: the status is all that a screen of machines waits for.
      ...(ourSessions ? {} : { sessionsLoaded: true, ...settled(s, "sessions") }),
      ...(turned ? { sessions: {}, sessionsLoaded: !ourSessions, requests: [], openRequest: null, newSession: null } : {}),
      ...settled(s, "status"),
    };
  });
  // The root draws the other side in place (ui/App.tsx). What the hub sent of its sessions until now was not kept.
  if (turned && ourSessions) askSessionsAnew();
}

function askSessionsAnew(): void {
  if (!viewer) return;
  sessionsSnapshot.reset();
  viewer.setTopics([]);
  syncTopics();
  tellScreen();
  void loadSessions().catch(() => undefined);
}

function requestsChanged(requests: SessionRequest[]): void {
  const back = requests.find((r) => requestNeedsOwner(r) && left.delete(r.requestId) && asks(r));
  app.set((s) => ({ requests, openRequest: s.openRequest ?? back ?? null }));
}

/** Copies this page puts back itself, as `<space>:<path>` (files/twoVersions.ts): no toast tells the owner of his own Undo. */
export const ownCopies = new Set<string>();

export function onViewerMessage(msg: RouterToViewerMsg | DataViewChangedMsg): void {
  heardAt = Date.now();
  switch (msg.type) {
    case "projects.changed":
      // The whole list of one space, ahead of its sessions (D-386).
      if (Array.isArray(msg.projects))
        app.set((s) => {
          const keeping = { ...s.keeping };
          for (const k of msg.kept ?? []) delete keeping[`${k.spaceId}:${k.path}`];
          return { projects: { ...s.projects, [msg.spaceId]: msg.projects }, kept: { ...s.kept, [msg.spaceId]: msg.kept ?? [] }, keeping };
        });
      return;
    case "sessions.changed":
      // Without sessions of our own this message only says that the list of projects is whole (stream.md §6).
      if (!app.get().ourSessions) {
        app.set({ projectsCame: true });
        return;
      }
      app.set((s) => ({
        sessions: sessionsSnapshot.apply(s.sessions, Array.isArray(msg.sessions) ? msg.sessions.map(withoutAnswered) : [], Array.isArray(msg.removed) ? msg.removed : [], msg.snapshot),
        sessionsLoaded: true,
        projectsCame: true,
        ...(msg.snapshot?.done === true ? settled(s, "sessions") : {}),
      }));
      if (Array.isArray(msg.requests)) requestsChanged(msg.requests);
      return;
    case "status.changed":
      if (msg.status) statusCame(msg.status);
      return;
    case "files.changed":
      filesChanged.emit({ namespace: msg.namespace, seq: msg.seq });
      return;
    case "files.conflict":
      if (!ownCopies.delete(`${msg.namespace}:${msg.path}`)) toast(`Two machines changed ${baseName(msg.originalPath)} at once. Both versions are kept.`, "info", 8000);
      filesChanged.emit({ namespace: msg.namespace, seq: -1 });
      return;
    case "session.changed":
      if (msg.session && app.get().ourSessions) app.set((s) => ({ sessions: applySessionsChanged(s.sessions, [withoutAnswered(msg.session as SessionSummary)], []) }));
      sessionMessages.emit(msg);
      return;
    case "session.events":
    case "session.ephemeral":
      sessionMessages.emit(msg);
      return;
    case "data.view_changed":
      bigFilesChanged.emit(msg.spaceId);
      return;
    default:
      return; // unknown types are ignored (README.md §2)
  }
}

/** A hub without news is there too: what the page shows holds until now, unless it is still the copy of last time. */
export function onViewerPong(): void {
  if (heardAt === null || app.get().stale) return;
  heardAt = Date.now();
  app.set({ heardAt });
}

const restsWith = (e: unknown): string | null => (isApiError(e, "platform_quota_exceeded") ? describeError(e) : null);

async function probeAuth(): Promise<"ok" | "unauthorized" | "unknown"> {
  try {
    await authApi.me();
    app.set({ rests: null });
    return "ok";
  } catch (e) {
    app.set({ rests: restsWith(e) });
    return isApiError(e, "unauthorized") ? "unauthorized" : "unknown";
  }
}

export function onViewerState(conn: ConnState): void {
  if (conn.kind !== "open") sessionsSnapshot.reset();
  else if (copyTaken) void askWho();
  app.set({ conn, heardAt, ...(conn.kind === "open" ? { rests: null } : {}) });
}

function startViewer(): void {
  if (viewer) return;
  viewer = new ViewerClient(viewerUrl(), { onMessage: onViewerMessage, onPong: onViewerPong, onState: onViewerState, onUnauthorized: signedOut }, browserEnv(probeAuth));
  tellScreen();
  syncTopics();
  viewer.start();
}

function stopViewer(): void {
  viewer?.stop();
  viewer = null;
}

const cleaners = new Set<() => void>();
/** What must not outlive the web session says here how to empty itself: the copy of last time, kept lists, details. */
export function whenSignedOut(clean: () => void): () => void {
  cleaners.add(clean);
  return () => cleaners.delete(clean);
}

/** How often this page has signed out: an answer that was asked for before that says nothing about now. */
let outs = 0;

export function signedOut(): void {
  outs++;
  stopViewer();
  clearTimeout(bootTimer);
  bootTries = 0;
  left.clear();
  answered = { ...NOTHING_YET };
  copyTaken = false;
  for (const clean of cleaners) clean();
  heardAt = null;
  app.set({
    auth: "signed_out",
    me: null,
    stepUpAt: null,
    status: null,
    sessions: {},
    sessionsLoaded: false,
    stale: false,
    lastNeeds: 0,
    lastJobs: 0,
    lastAbove: null,
    heardAt: null,
    projects: {},
    kept: {},
    keeping: {},
    projectsCame: false,
    newSession: null,
    requests: [],
    openRequest: null,
  });
}

/** The owner signs this browser out: here and in its other tabs at once, and at the hub as soon as that can be reached. */
export async function leave(): Promise<void> {
  noteLeaving();
  const told = tellHub();
  signedOut();
  if (!(await told)) toast("Signed out here. Your hub could not be reached, so it is told later.", "info", 8000);
}

/**
 * Another tab has taken the copy of last time away, and nobody knows yet whether that was a sign-out: until the hub has
 * said that this browser is still signed in, no other copy is written (state/remember.ts).
 */
let copyTaken = false;
export const mayRemember = (): boolean => !copyTaken;

let askingWho = false;
/** A 401 signs this tab out too. Without an answer nobody knows, and the hub is asked again once it is there. */
async function askWho(): Promise<void> {
  if (askingWho) return;
  askingWho = true;
  try {
    await authApi.me();
    copyTaken = false;
  } catch {
    // see above
  } finally {
    askingWho = false;
  }
}

export async function refreshStatus(): Promise<void> {
  try {
    const status = await statusApi.status();
    const had = app.get().status;
    // What the live connection has said since is newer. The copy of last time has the time of this browser.
    if (answered.status && had?.deploymentId === status.deploymentId && status.serverTime < had.serverTime) return;
    statusCame(status);
  } catch (e) {
    if (!isApiError(e, "unauthorized")) throw e;
  }
}

/** What is stored is no news (files-api.md §12), so the hub is asked for it again, but for a status that has just come. */
const JUST_NOW_MS = 5000;
export function askStored(): void {
  if (Date.now() - statusAt > JUST_NOW_MS) void refreshStatus().catch(() => undefined);
}

export async function loadSessions(): Promise<void> {
  const page = await sessionsApi.list({ limit: 200 });
  // The status came first and said that there are none.
  if (!app.get().ourSessions) return;
  app.set((s) => {
    const merged = mergeSessionsPage(s.sessions, page.sessions.map(withoutAnswered));
    return { sessions: s.stale && page.nextCursor === null ? withoutCopied(merged) : merged, sessionsLoaded: true, ...settled(s, "sessions") };
  });
}

let lists: Promise<unknown> | null = null;
/**
 * Asks for the lists that every page needs, each once at a time: the status, and the sessions where Lunafold runs some of
 * its own. Without them the hub refuses to list any.
 */
function askLists(): void {
  lists ??= Promise.allSettled([refreshStatus(), ...(app.get().ourSessions ? [loadSessions()] : [])]).then(() => void (lists = null));
}

let bootTimer: ReturnType<typeof setTimeout> | undefined;
let bootTries = 0;
let bootRuns = 0;

/** Called after sign-in or on start with a valid cookie. */
export function signedIn(me: MeResponse): void {
  clearTimeout(bootTimer);
  bootTries = 0;
  noteBack();
  app.set((s) => ({ auth: "signed_in", me, rests: null, stepUpAt: me.webSession.stepUpAt ?? null, ...settled(s, "me") }));
  startViewer();
  if (!answered.status || !answered.sessions) askLists();
  lookAtRings();
}

/**
 * Startup: `GET /v1/auth/me` decides between the app and sign-in (auth.md §2). While the hub does not answer the page
 * goes on asking, with longer and longer waits; "Try again" asks at once.
 */
export async function bootAuth(): Promise<void> {
  clearTimeout(bootTimer);
  // He has signed out while the hub could not be reached: it hears of that now, and the page opens on the sign-in.
  if (hubWaits()) {
    signedOut();
    void tellHub();
    return;
  }
  const run = ++bootRuns;
  const since = outs;
  // With the copy of last time on the screen the owner was signed in: the socket and the lists start beside the question
  // and not after its answer, which on a slow line is a second or more. A hub that did not answer is asked for one thing.
  if (app.get().stale) {
    startViewer();
    if (bootTries === 0) askLists();
  }
  try {
    const me = await authApi.me();
    // Asked twice, by the page and with a tap: the first answer counts.
    if (app.get().auth !== "signed_in" && since === outs) signedIn(me);
  } catch (e) {
    if (run !== bootRuns || since !== outs || app.get().auth === "signed_in") return;
    if (isApiError(e, "unauthorized")) return signedOut();
    app.set({ auth: "offline", heardAt, rests: restsWith(e) });
    bootTimer = setTimeout(() => void bootAuth(), Math.max(1000, backoffDelay(++bootTries)));
  }
}

/** "Try again" of the offline and the slow line: asks the hub for everything the page needs, at once. */
export function askAgain(): void {
  if (app.get().auth !== "signed_in") {
    void bootAuth();
    return;
  }
  viewer?.checkHealth();
  askLists();
}

/** The key of the copy of last time in `localStorage` (state/remember.ts), whose end every tab sees. */
export const LAST_LOOK_KEY = "lunafold.last";

export function installGlobalHandlers(): void {
  onUnauthorized(() => {
    if (app.get().auth === "signed_in") signedOut();
  });
  onReached((there) => {
    if (app.get().unreached === there) {
      app.set({ unreached: !there });
      // A request got through again, and the browser does not always say so: the live connection tries now, not at its own time.
      if (there && app.get().conn.kind === "waiting") viewer?.checkHealth();
    }
    if (there && copyTaken) void askWho();
  });
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible") return;
    viewer?.checkHealth();
    if (app.get().auth === "signed_in") lookAtRings();
  });
  window.addEventListener("online", () => {
    viewer?.checkHealth();
    // A browser can say so a moment before a request gets through: the next one comes soon.
    bootTries = 0;
    if (hubWaits()) void tellHub();
    if (app.get().auth === "offline") void bootAuth();
  });
  window.addEventListener("storage", (e) => {
    // The owner has signed this browser out in another tab: this one goes too, whether or not the hub can be asked.
    if (e.key === LEAVING_KEY && e.newValue !== null) {
      noteLeaving(true);
      signedOut();
    }
    // The copy went for another reason: this tab asks the hub, and a 401 signs it out too.
    if (e.key === LAST_LOOK_KEY && e.newValue === null && app.get().auth === "signed_in") {
      copyTaken = true;
      void askWho();
    }
  });
}

export function noteStepUp(at: number | null | undefined): void {
  app.set({ stepUpAt: typeof at === "number" ? at : serverClock.now() });
}

/** The owner's yes as he just gave it (auth.md §4.5): it counts here before the router's next status says it too. */
export function noteOwnerYes({ at, modes }: OwnerYesStatus): void {
  app.set((s) => ({ status: s.status && { ...s.status, ownerYes: { at, modes } } }));
}

/** Saves the mode the New session form starts on. Alone it needs a step-up only for some modes (config.md §6, D-377). */
export async function saveStartMode(mode: string): Promise<void> {
  const settings = await statusApi.patchSettings({ newSessionModes: { claude: mode } });
  app.set((s) => ({ status: s.status && { ...s.status, settings } }));
}
