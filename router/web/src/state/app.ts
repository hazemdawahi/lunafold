import type { DeploymentStatus, MeResponse, OwnerYesStatus, RouterToViewerMsg, SessionRequest, SessionSummary, Topic } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { onUnauthorized } from "../api/http.ts";
import { authApi, sessionsApi, statusApi } from "../api/routes.ts";
import { browserEnv, viewerUrl, ViewerClient, type ConnState } from "../api/viewer.ts";
import { serverClock } from "../lib/clock.ts";
import { installPush, look, screenNow } from "./push.ts";
import { applySessionsChanged, mergeSessionsPage, requestNeedsOwner, SessionsSnapshot, type SessionMap } from "./sessions.ts";
import { createStore, Emitter } from "./store.ts";

export type Theme = "auto" | "light" | "dark";

export interface Toast {
  id: number;
  text: string;
  kind: "info" | "error" | "success";
}

export interface AppState {
  auth: "unknown" | "signed_in" | "signed_out" | "offline";
  me: MeResponse | null;
  /** Router time of the last step-up in this web session (auth.md §4.4). */
  stepUpAt: number | null;
  conn: ConnState;
  status: DeploymentStatus | null;
  sessions: SessionMap;
  sessionsLoaded: boolean;
  /** Session requests that wait, for the owner (a folder's trust, a sign-in) or for their device, or failed (`sessions.changed.requests`). */
  requests: SessionRequest[];
  /** The one of them whose sheet is open, whatever the screen. */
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

export const app = createStore<AppState>({
  auth: "unknown",
  me: null,
  stepUpAt: null,
  conn: { kind: "idle" },
  status: null,
  sessions: {},
  sessionsLoaded: false,
  requests: [],
  openRequest: null,
  toasts: [],
  theme: initialTheme(),
});

/** `files.changed` for subscribed namespaces (stream.md §6). */
export const filesChanged = new Emitter<{ namespace: string; seq: number }>();
/** `session.changed`, `session.events`, `session.ephemeral` for open sessions. */
export const sessionMessages = new Emitter<RouterToViewerMsg>();

let toastId = 1;
export function toast(text: string, kind: Toast["kind"] = "info", ttlMs = 4500): void {
  const t: Toast = { id: toastId++, text, kind };
  app.set((s) => ({ toasts: [...s.toasts.slice(-2), t] }));
  setTimeout(() => app.set((s) => ({ toasts: s.toasts.filter((x) => x.id !== t.id) })), ttlMs);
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

/** Requests whose sheet was closed before they needed the owner, with what it said they wait for: null while they started. */
const left = new Map<string, SessionRequest["pausedReason"]>();

/**
 * The New session sheet closed before the session was there: if its request then waits, for the owner or for its device,
 * or fails, the sheet opens by itself, once. One that waits already stays in the list when that is for the reason the sheet
 * showed (`told`), and opens at once when he has not read it yet. One left waiting for its device comes back when it needs
 * the owner.
 */
export function leaveRequest(requestId: string, told: SessionRequest["pausedReason"] = null): void {
  const waiting = app.get().requests.find((r) => r.requestId === requestId);
  if (waiting && (told === null || waiting.pausedReason !== told)) app.set({ openRequest: waiting });
  else if (!waiting || !requestNeedsOwner(waiting)) left.set(requestId, told);
}

function requestsChanged(requests: SessionRequest[]): void {
  const back = requests.find((r) => {
    const told = left.get(r.requestId);
    return told !== undefined && (told === null || (r.pausedReason !== told && requestNeedsOwner(r))) && left.delete(r.requestId);
  });
  app.set((s) => ({ requests, openRequest: s.openRequest ?? back ?? null }));
}

export function onViewerMessage(msg: RouterToViewerMsg): void {
  switch (msg.type) {
    case "sessions.changed":
      app.set((s) => ({
        sessions: sessionsSnapshot.apply(s.sessions, Array.isArray(msg.sessions) ? msg.sessions : [], Array.isArray(msg.removed) ? msg.removed : [], msg.snapshot),
        sessionsLoaded: true,
      }));
      if (Array.isArray(msg.requests)) requestsChanged(msg.requests);
      return;
    case "status.changed":
      if (msg.status) {
        serverClock.sync(msg.status.serverTime);
        app.set({ status: msg.status });
      }
      return;
    case "files.changed":
      filesChanged.emit({ namespace: msg.namespace, seq: msg.seq });
      return;
    case "files.conflict":
      toast(`Conflict copy saved: ${msg.path} (from ${msg.deviceName})`, "info", 8000);
      filesChanged.emit({ namespace: msg.namespace, seq: -1 });
      return;
    case "session.changed":
      if (msg.session) app.set((s) => ({ sessions: applySessionsChanged(s.sessions, [msg.session as SessionSummary], []) }));
      sessionMessages.emit(msg);
      return;
    case "session.events":
    case "session.ephemeral":
      sessionMessages.emit(msg);
      return;
    default:
      return; // unknown types are ignored (README.md §2)
  }
}

async function probeAuth(): Promise<"ok" | "unauthorized" | "unknown"> {
  try {
    await authApi.me();
    return "ok";
  } catch (e) {
    return isApiError(e, "unauthorized") ? "unauthorized" : "unknown";
  }
}

export function onViewerState(conn: ConnState): void {
  if (conn.kind !== "open") sessionsSnapshot.reset();
  app.set({ conn });
}

function startViewer(): void {
  if (viewer) return;
  viewer = new ViewerClient(viewerUrl(), { onMessage: onViewerMessage, onState: onViewerState, onUnauthorized: signedOut }, browserEnv(probeAuth));
  viewer.setScreen(screenNow());
  syncTopics();
  viewer.start();
}

function stopViewer(): void {
  viewer?.stop();
  viewer = null;
}

export function signedOut(): void {
  stopViewer();
  left.clear();
  app.set({ auth: "signed_out", me: null, stepUpAt: null, status: null, sessions: {}, sessionsLoaded: false, requests: [], openRequest: null });
}

export async function refreshStatus(): Promise<void> {
  try {
    const status = await statusApi.status();
    serverClock.sync(status.serverTime);
    app.set({ status });
  } catch (e) {
    if (!isApiError(e, "unauthorized")) throw e;
  }
}

export async function loadSessions(): Promise<void> {
  const page = await sessionsApi.list({ limit: 200 });
  app.set((s) => ({ sessions: mergeSessionsPage(s.sessions, page.sessions), sessionsLoaded: true }));
}

/** Called after sign-in or on start with a valid cookie. */
export function signedIn(me: MeResponse): void {
  app.set({ auth: "signed_in", me, stepUpAt: me.webSession.stepUpAt ?? null });
  startViewer();
  void refreshStatus().catch(() => undefined);
  void loadSessions().catch(() => undefined);
  void look();
}

/** Startup: `GET /v1/auth/me` decides between the app and sign-in (auth.md §2). */
export async function bootAuth(): Promise<void> {
  try {
    const me = await authApi.me();
    signedIn(me);
  } catch (e) {
    if (isApiError(e, "unauthorized")) app.set({ auth: "signed_out" });
    else app.set({ auth: "offline" });
  }
}

export function installGlobalHandlers(): void {
  onUnauthorized(() => {
    if (app.get().auth === "signed_in") signedOut();
  });
  installPush(() => viewer?.setScreen(screenNow()));
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible") return;
    viewer?.checkHealth();
    if (app.get().auth === "signed_in") void look();
  });
  window.addEventListener("online", () => viewer?.checkHealth());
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
