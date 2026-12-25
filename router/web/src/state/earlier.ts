import type { SessionDetail } from "../contract.ts";
import type { ViewBlock } from "./chatView.ts";
import { goesOn, passagesOf, withoutHandover, type Passage } from "./passages.ts";
import type { SessionController, SessionView } from "./sessionController.ts";
import { closeSession, heldSession, openSession } from "./sessionDeps.ts";
import { createStore, type Store } from "./store.ts";

// The earlier part of a conversation. Each agent has a session of its own (handoff.md §13), and the page shows them as
// one: over the first message of the one on the screen stands the session before it, and so on, each loaded when the
// owner scrolls up to it.

export interface EarlierPart {
  id: string;
  session: SessionDetail | null;
  blocks: ViewBlock[];
  /** Its first message is here, and another agent had the conversation before it. */
  goesOn: boolean;
}

export interface EarlierView {
  /** The oldest first. */
  parts: EarlierPart[];
  older: SessionView["older"];
  error: string | null;
}

/** What it needs of sessionDeps.ts; a test has its own. */
export interface EarlierDeps {
  open(id: string): SessionController;
  close(c: SessionController, broken?: boolean): void;
  /** One that is in memory with its messages. */
  held(id: string): SessionController | null;
}

export class Earlier {
  readonly store: Store<EarlierView>;
  private readonly parts: SessionController[] = [];
  private readonly offs = new Map<SessionController, () => void>();
  private opening = false;
  /** Why the next part did not come. */
  private problem: string | null = null;
  /** The next part is gone: what is here is all there is. */
  private gone = false;
  private closed = false;

  /** `before`: the session before the one on the screen; null for a conversation with one agent. */
  constructor(
    private readonly before: string | null,
    private readonly deps: EarlierDeps = { open: openSession, close: closeSession, held: heldSession },
  ) {
    // The one that the owner has just looked at stays where it was when another agent goes on.
    const held = before ? deps.held(before) : null;
    if (held) this.parts.push(held);
    this.store = createStore(this.view());
  }

  /** The screen is there: the part it began with is its own from now on. */
  start(): void {
    this.closed = false;
    for (const c of this.parts) this.follow(this.deps.open(c.sessionId));
    this.publish();
  }

  close(): void {
    this.closed = true;
    for (const c of this.parts) {
      this.offs.get(c)?.();
      this.deps.close(c);
    }
    this.offs.clear();
  }

  /** Loads what stands before the oldest message shown. `calm` ends when the page may put it above what is read right now. */
  async load(calm?: () => Promise<void>): Promise<void> {
    if (this.store.get().older !== "more") return;
    const [oldest] = this.parts;
    if (oldest?.store.get().older === "more") return oldest.loadOlder(calm);
    const id = this.next();
    if (!id) return;
    this.opening = true;
    this.problem = null;
    this.publish();
    const c = this.deps.open(id);
    await c.start();
    const { phase, error } = c.store.get();
    const broken = phase === "not_found" || phase === "failed";
    if (!broken) await calm?.();
    this.opening = false;
    if (this.closed || broken) {
      this.deps.close(c, broken);
      this.gone = phase === "not_found";
      this.problem = this.gone ? null : error;
    } else {
      this.parts.unshift(c);
      this.follow(c);
    }
    this.publish();
  }

  clearError(): void {
    this.problem = null;
    for (const c of this.parts) c.clearError();
    this.publish();
  }

  /** The session before the oldest part that is here. */
  private next(): string | null {
    if (this.gone) return null;
    const [oldest] = this.parts;
    return oldest ? (oldest.store.get().detail?.continues ?? null) : this.before;
  }

  private follow(c: SessionController): void {
    if (!this.offs.has(c)) this.offs.set(c, c.store.subscribe(() => this.publish()));
  }

  private publish(): void {
    if (!this.closed) this.store.set(this.view());
  }

  private view(): EarlierView {
    const [oldest] = this.parts;
    const older = oldest?.store.get().older ?? "start";
    return {
      parts: this.parts.map((c) => {
        const { detail, blocks, older: own } = c.store.get();
        return { id: c.sessionId, session: detail, blocks, goesOn: own === "start" && detail?.continues !== undefined };
      }),
      older: this.opening ? "loading" : older === "start" && this.next() ? "more" : older,
      error: this.problem ?? oldest?.store.get().error ?? null,
    };
  }
}

const drawn = new WeakMap<ViewBlock[], Passage[]>();

/** A message that only waited there for its project stands where an agent got it, in the session after (D-981). */
const saidThere = (blocks: ViewBlock[]): ViewBlock[] => withoutHandover(blocks).filter((b) => b.kind !== "user" || b.waited !== "left");

/** The passages of a part under keys of their own, as two sessions can name a message alike. Nothing in it changes any more. */
export function passagesIn({ id, session, blocks, goesOn: first }: EarlierPart): Passage[] {
  let own = drawn.get(blocks);
  if (!own) drawn.set(blocks, (own = passagesOf(saidThere(blocks)).map((p) => ({ ...p, key: `${id}:${p.key}` }))));
  return first && session ? [goesOn(id, session.agent), ...own] : own;
}
