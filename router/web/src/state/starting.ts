import { D, type AgentKind, type CreateSessionRequest, type SessionRequest, type TrustCard } from "../contract.ts";
import { describeError, isApiError } from "../api/errors.ts";
import { sessionsApi } from "../api/routes.ts";
import { isCancelled } from "../auth/stepUp.ts";
import { idempotencyKey } from "../lib/ulid.ts";
import { agentName } from "./agents.ts";
import { modeChangeProblem } from "./modeProblem.ts";
import { app, leaveRequest, toast, type AppState } from "./app.ts";
import { createStore, type Store } from "./store.ts";

// The start of a session, from the tap to the session (files-api.md §10.3): a request that a machine makes a session of.
// The page shows the start at the tap and asks the hub behind it; when the hub does not take it, the owner is back
// in the form with his words and one line that says why. The session is there as soon as the hub's list has it
// (`createdFrom`); the request is read as well, now and then, for a page whose live connection is gone.

/** What the hub takes, and the model, for one that starts a session with the model it is told. */
export type StartRequest = Omit<CreateSessionRequest, "idempotencyKey"> & { modelId?: string };

export type Starting =
  /** Nothing is asked yet, or it was put back. */
  | { step: "form"; problem: string | null }
  /** Asked, and `request` is the hub's word on it: null until it has answered. */
  | { step: "waiting"; request: SessionRequest | null; problem: string | null }
  /** The folder has commands of its own (D-344): nothing starts until the owner trusts them. */
  | { step: "trust"; request: SessionRequest; card: TrustCard }
  | { step: "created"; sessionId: string };

/** What the hub pushes to the page: its sessions, and the requests that wait for the owner. */
type Pushed = Pick<AppState, "sessions" | "requests">;

export interface StarterDeps {
  create(req: StartRequest & { idempotencyKey: string }): Promise<SessionRequest>;
  read(requestId: string): Promise<SessionRequest>;
  cancel(requestId: string): Promise<SessionRequest>;
  trust(requestId: string, listedAt: number): Promise<SessionRequest>;
  /** The owner has left a start that goes on: its folder's question comes back by itself. */
  leave(requestId: string): void;
  /** One that he left did not become a session, and no page shows it: in one line why. */
  lost(problem: string): void;
  pushed(): Pushed;
  watch(fn: (s: Pushed) => void): () => void;
  setTimeout(fn: () => void, ms: number): unknown;
  clearTimeout(h: unknown): void;
}

export interface StartHow {
  /** Goes around the request: a mode that needs the owner's yes, a prompt that needs his unlock. */
  run?: (send: () => Promise<SessionRequest>) => Promise<SessionRequest>;
  /** The photos and files that go along: `make` gives the whole prompt once they are with the hub, `of` names them. */
  prompt?: { of: string; make: () => Promise<StartRequest["prompt"]> };
}

/**
 * The request is read a moment after the hub took it, then every so often, and less often once it waits for long: after
 * `LONG_AFTER` reads. A start that the owner has left is followed no further then.
 */
export const { webStartReadFirstMs: READ_FIRST_MS, webStartReadEveryMs: READ_EVERY_MS, webStartReadLongMs: READ_LONG_MS, webStartReadLongAfter: LONG_AFTER } = D;

/** Why a session did not start, in one line for the form. `folder` is what it was to start in, `agent` the agent's name. */
export function startProblem(e: unknown, folder: string, agent?: string): string {
  if (isApiError(e, "invalid_request")) {
    switch (e.details.field) {
      case "agentModeId":
        return modeChangeProblem(e) ?? "This mode cannot be picked.";
      case "deviceId":
        return "This machine is gone. Pick another one.";
      case "agent":
        return `${agent ?? "This agent"} is not signed in on your machines any more.`;
    }
  }
  if (isApiError(e, "not_found", "parent_not_dir", "invalid_request")) return `“${folder}” is not a folder any more. Pick another one.`;
  if (isApiError(e, "laptop_not_present", "machine_unavailable")) return "This machine cannot take a session now. Pick another one.";
  return `Not started. ${describeError(e, agent)}`;
}

/** The owner took the start back while its photos and files were on their way: nothing is asked of the hub. */
class Dropped extends Error {}

export class Starter {
  readonly store: Store<{ now: Starting }>;
  private body: StartRequest | null = null;
  private run: StartHow["run"];
  /**
   * One key for one start: sent again after a lost answer it is the same start, and never a second session. The prompt
   * that was made for it goes with it, word for word.
   */
  private key: { of: string; key: string; prompt?: StartRequest["prompt"] } | null = null;
  private timer: unknown = null;
  private reads = 0;
  private offWatch: (() => void) | null = null;
  /** The hub has listed the request among those that wait for the owner. */
  private listed = false;
  /** Counts what the owner did: an answer to something older is not for him any more. */
  private turn = 0;
  /** He closed the page while the hub was answering: the start goes on. */
  private left = false;

  constructor(
    private readonly deps: StarterDeps,
    asked: SessionRequest | null = null,
  ) {
    this.store = createStore<{ now: Starting }>({ now: { step: "form", problem: null } });
    if (asked) this.take(asked);
  }

  /** Asks the hub for the session. */
  async start(body: StartRequest, { run = (send) => send(), prompt }: StartHow = {}): Promise<void> {
    const turn = ++this.turn;
    const of = JSON.stringify([body, prompt?.of ?? null]);
    if (this.key?.of !== of) this.key = { of, key: idempotencyKey() };
    const start = this.key;
    this.body = body;
    this.run = run;
    this.set({ step: "waiting", request: null, problem: null });
    try {
      const made = await run(async () => {
        if (prompt) start.prompt ??= await prompt.make();
        if (turn !== this.turn) throw new Dropped();
        // The same start on another machine has the same prompt (startOn).
        this.body = { ...body, prompt: start.prompt ?? body.prompt };
        return this.deps.create({ idempotencyKey: start.key, ...this.body });
      });
      // Taken back before the hub had answered: what it made then is not wanted any more.
      if (turn !== this.turn) return void ((made.state === "pending" || made.state === "starting") && this.deps.cancel(made.requestId).catch(() => undefined));
      if (this.left) this.deps.leave(made.requestId);
      this.take(made);
    } catch (e) {
      if (turn !== this.turn) return;
      // His own "no" to the unlock is his answer, not a failure. The key stays: the hub may have taken the start all the same.
      this.put(isCancelled(e) ? null : startProblem(e, body.cwd || "The folder", agentName(body.agent)));
    }
  }

  /** Takes the start back: the form again. False when it has begun already; the page then goes on waiting, and says so. */
  async cancel(): Promise<boolean> {
    if (!(await this.drop())) return false;
    this.back(null);
    return true;
  }

  /** The same start on another machine: a request that no machine has taken cannot move, so it is made anew. */
  async startOn(deviceId: string): Promise<void> {
    if (!this.body || !(await this.drop())) return;
    this.quiet();
    await this.start({ ...this.body, deviceId }, { run: this.run });
  }

  /** The owner trusts the list of commands he has read. */
  async trust(listedAt: number): Promise<void> {
    const { now } = this.store.get();
    if (now.step === "trust") this.take(await this.deps.trust(now.request.requestId, listedAt));
  }

  /** Reads the request at once: the hub holds another list of commands than the one on the page, or none any more. */
  async read(): Promise<void> {
    const { now } = this.store.get();
    const request = "request" in now ? now.request : null;
    if (request) this.take(await this.deps.read(request.requestId));
  }

  /**
   * The page goes away. What has begun goes on: its folder's question comes back by itself (state/app.ts), and for some
   * time yet a failure is said (`lost`).
   */
  leave(): void {
    const { now } = this.store.get();
    if (now.step !== "waiting") {
      this.turn++;
      return this.quiet();
    }
    this.left = true;
    if (now.request) this.deps.leave(now.request.requestId);
  }

  private set(now: Starting): void {
    this.store.set({ now });
  }

  /** Puts the form back, with why where there is something to say. */
  private put(problem: string | null): void {
    this.set({ step: "form", problem });
    if (this.left && problem) this.deps.lost(problem);
  }

  private quiet(): void {
    if (this.timer !== null) this.deps.clearTimeout(this.timer);
    this.timer = null;
    this.offWatch?.();
    this.offWatch = null;
    this.listed = false;
  }

  /** Cancels the request at the hub, if there is one. */
  private async drop(): Promise<boolean> {
    const { now } = this.store.get();
    const request = "request" in now ? now.request : null;
    if (!request) return true;
    try {
      await this.deps.cancel(request.requestId);
      return true;
    } catch (e) {
      const still = this.store.get().now;
      if (still.step === "waiting") this.set({ ...still, problem: isApiError(e, "invalid_state") ? "The session is starting already." : `Not cancelled. ${describeError(e)}` });
      return false;
    }
  }

  private back(problem: string | null): void {
    this.turn++;
    this.key = null;
    this.quiet();
    this.put(problem);
  }

  /** The hub's newest word on the request. */
  private take(r: SessionRequest): void {
    if (r.state === "created" && r.sessionId) return this.created(r.sessionId);
    if (r.state === "failed") {
      // A hub that keeps a start that failed keeps it for Home (state/needs.ts). Said here, it is seen, and goes.
      if (!this.left) void this.deps.cancel(r.requestId).catch(() => undefined);
      return this.back(`Not started. ${r.error ? describeError(r.error, r.agent && agentName(r.agent)) : "The machine could not make the session."}`);
    }
    // Cancelled on another screen.
    if (r.state === "cancelled") return this.back(null);
    this.set(r.state === "pending" && r.pausedReason === "trust_needed" && r.trust ? { step: "trust", request: r, card: r.trust } : { step: "waiting", request: r, problem: null });
    // Nobody looks any more: a folder's question opens by itself, and a start that takes long is found on Home.
    if (this.left && (this.store.get().now.step === "trust" || this.reads >= LONG_AFTER)) return this.quiet();
    this.follow(r.requestId);
  }

  private created(sessionId: string): void {
    this.turn++;
    this.key = null;
    this.quiet();
    this.set({ step: "created", sessionId });
  }

  /** Waits for what comes next: what the hub pushes at once, and the request itself every so often. */
  private follow(requestId: string): void {
    if (!this.offWatch) {
      this.reads = 0;
      this.offWatch = this.deps.watch((s) => this.look(requestId, s));
      this.look(requestId, this.deps.pushed());
      if (!this.offWatch) return;
    }
    if (this.timer !== null) this.deps.clearTimeout(this.timer);
    const slow = this.store.get().now.step === "trust" || this.reads >= LONG_AFTER;
    this.timer = this.deps.setTimeout(() => void this.readAgain(requestId), slow ? READ_LONG_MS : this.reads === 0 ? READ_FIRST_MS : READ_EVERY_MS);
  }

  private look(requestId: string, s: Pushed): void {
    const made = Object.values(s.sessions).find((x) => x.createdFrom === requestId);
    if (made) return this.created(made.sessionId);
    const { now } = this.store.get();
    if (now.step !== "waiting" && now.step !== "trust") return;
    const waits = s.requests.find((r) => r.requestId === requestId);
    if (!waits) {
      // It was in the list and is not any more: another screen has answered.
      if (this.listed && now.step === "trust") {
        this.listed = false;
        void this.readAgain(requestId);
      }
      return;
    }
    this.listed = true;
    if (waits.state === "failed") return this.take(waits);
    const known = now.step === "trust" ? now.card.listedAt : null;
    if (waits.trust && waits.trust.listedAt !== known && waits.updatedAt >= (now.request?.updatedAt ?? 0)) this.take(waits);
  }

  private async readAgain(requestId: string): Promise<void> {
    const turn = this.turn;
    if (this.timer !== null) this.deps.clearTimeout(this.timer);
    this.timer = null;
    this.reads++;
    try {
      const r = await this.deps.read(requestId);
      if (turn === this.turn) this.take(r);
    } catch (e) {
      if (turn !== this.turn) return;
      // A connection that dropped does not end the wait; only the hub's own no does.
      if (isApiError(e) && !e.retryable) this.back(`Not started. ${describeError(e)}`);
      else this.follow(requestId);
    }
  }
}

/** Browser wiring: the hub's routes, what the page knows, and the window's timers. `on` hears of a start that was left. */
export function browserStarter(asked: SessionRequest | null = null, on: Partial<Pick<StarterDeps, "leave" | "lost">> = {}): Starter {
  return new Starter(
    {
      create: (req) => sessionsApi.create(req),
      read: (id) => sessionsApi.request(id),
      cancel: (id) => sessionsApi.cancelRequest(id),
      trust: (id, listedAt) => sessionsApi.trustRequest(id, listedAt),
      leave: (id) => {
        on.leave?.(id);
        leaveRequest(id);
      },
      lost: (problem) => {
        if (app.get().auth !== "signed_in") return;
        toast(problem, "error");
        on.lost?.(problem);
      },
      pushed: () => app.get(),
      watch: (fn) => app.subscribe(fn),
      setTimeout: (fn, ms) => window.setTimeout(fn, ms),
      clearTimeout: (h) => window.clearTimeout(h as number),
    },
    asked,
  );
}

/** The request for a session: what the hub does not take, or the owner did not pick, is left out. An agent without modes has none. */
export function startRequest(from: { agent: AgentKind; spaceId: string; cwd: string; prompt: StartRequest["prompt"]; mode: string | null; deviceId?: string | null; modelId?: string | null }): StartRequest {
  const { agent, spaceId, cwd, prompt, mode, deviceId, modelId } = from;
  return { agent, spaceId, cwd, prompt, ...(mode ? { agentModeId: mode } : {}), ...(deviceId ? { deviceId } : {}), ...(modelId ? { modelId } : {}) };
}
