// A conversation that somebody types and carries from computer to computer while the storm goes on: he closes the window
// before he leaves or forgets it, types in an old one, and now and then in both at once. What each window knew is written
// down, and at the end every word has to be in the sessions once.
import { steady } from "../../src/holding.ts";
import { knownAt } from "../../src/talk.ts";
import { heard, open, TypedClaude, type Conversation, type Kind, type Typed } from "../../src/typed.ts";
import { sleep } from "../../src/wait.ts";
import type { Seat } from "./seat.ts";
import { between, pick, type Finds, type Stream } from "./storm.ts";

/** A message is held back once for each reason, and there are three of them (agents.md §4.1). A daemon that starts anew forgets that it was sent again. */
const HELD_AT_MOST = 3;
/** So long somebody waits for the newest words before he opens the session all the same. */
const PATIENCE_S = 20;

/** Ends every message that was typed when all was at rest again: it says nothing about the storm. */
export const AFTER = ", after the storm";

export class Talk {
  sid = "";
  /** Everything that was said, and where: a person's texts and the replies. */
  readonly words = new Map<string, Seat>();
  /** When a reply ran, and where. */
  readonly replies: { seat: Seat; from: number; to: number }[] = [];
  /** What the window knew after each answered message. */
  readonly knew: string[][] = [];
  private readonly open = new Map<Seat, Typed>();
  private n = 0;

  constructor(
    /** Begins every text of this conversation. */
    readonly name: string,
    readonly kind: Kind,
    /** Its folder in the linked folder. */
    readonly folder: string,
    private readonly seats: readonly [Seat, Seat],
    private readonly r: Stream,
    private readonly finds: Finds,
  ) {}

  async run(on: () => boolean): Promise<void> {
    const { r } = this;
    let seat = pick(r, this.seats);
    await this.opens(seat);
    for (let first = true; on(); first = false) {
      if (!seat.awake) await sleep(100);
      // Nobody sits before a computer that sleeps: he goes to the other one, and this window stays open.
      for (let i = Math.floor(between(r, 1, 4)); i > 0 && on() && seat.awake; i--) {
        await this.says(seat);
        await sleep(between(r, 200, 1_500));
      }
      const other = this.seats.find((s) => s !== seat)!;
      const how = first ? 1 : r();
      if (how < 0.45 && seat.awake) await this.closes(seat);
      else if (how > 0.7 && this.open.has(seat) && (await this.opens(other))) {
        await Promise.all([this.says(seat), this.says(other)]);
      }
      if (!on()) return;
      if (await this.opens(other)) seat = other;
      else if (!this.open.has(seat)) await this.opens(seat); // it did not come to the other one: he stays where it is
    }
  }

  /** The person sits down at that computer: in the window that he left open there, or in a new one. False: the session is not there. */
  private async opens(seat: Seat): Promise<boolean> {
    const { r } = this;
    if (this.open.has(seat)) {
      if (r() < 0.5) return true;
      await this.closes(seat);
    }
    if (this.sid !== "") {
      const all = r() < 0.7 ? [...this.words.keys()].at(-1) : undefined;
      let there: string[] | null = null;
      for (const end = Date.now() + PATIENCE_S * 1000; Date.now() < end; await sleep(250)) {
        there = steady(() => knownAt(this.kind, seat.laptop, this.sid));
        if (there !== null && (all === undefined || there.includes(all))) break;
      }
      if (there === null) return false;
    }
    for (const end = Date.now() + PATIENCE_S * 1000; ; await sleep(1_000)) {
      const { still } = this.finds;
      try {
        const t = await seat.opens(() => open(this.kind, seat.laptop, this.folder, this.sid === "" ? undefined : this.sid));
        this.open.set(seat, t);
        this.sid ||= t.sid;
        return true;
      } catch (e) {
        const why = String((e as Error).message).slice(0, 400);
        if (this.finds.still > still) this.finds.noted("a window that did not open while the whole machine stood still", `${this.name} on the ${seat.name}`);
        else if (!why.includes("in use by another Codex")) this.finds.find(`${this.name} did not open on the ${seat.name}: ${why}`);
        else if (Date.now() < end) continue; // Codex's own server still has it from the window before
        return false;
      }
    }
  }

  /** Closes the window there. Codex's own background server can keep the session open for a while. */
  private async closes(seat: Seat, serverMs = this.r() < 0.3 ? between(this.r, 1_000, 15_000) : 0): Promise<void> {
    const t = this.open.get(seat);
    if (t === undefined) return;
    while (!seat.awake) await sleep(100);
    this.open.delete(seat);
    this.heardBy(seat, t);
    if (t instanceof TypedClaude) await t.exit();
    else await t.exit(Math.floor(serverMs));
    if (serverMs === 0 || t instanceof TypedClaude) seat.windows.delete(t);
  }

  /** Every window is closed, and nothing of it is left. */
  async ends(): Promise<void> {
    for (const seat of this.seats) await this.closes(seat, 0);
  }

  /** One more message there while all is at rest, in a window of its own. Nothing may hold it back. */
  async once(seat: Seat): Promise<void> {
    if (this.sid === "" || this.words.size === 0) return;
    const text = `${this.name} n${this.n++} on the ${seat.name}${AFTER}`;
    try {
      const t = await open(this.kind, seat.laptop, this.folder, this.sid);
      const held = await t.says(text);
      if (held !== null) this.finds.find(`${text} was held back though all was at rest: ${held.slice(0, 200)}`);
      this.heardBy(seat, t);
      await t.exit();
    } catch (e) {
      this.finds.find(`${text}: ${String((e as Error).message).slice(0, 400)}`);
    }
  }

  private heardBy(seat: Seat, t: Typed): void {
    for (const w of t.known) if (!this.words.has(w)) this.words.set(w, seat);
  }

  /** One message with its reply. One that is held back is sent again, or the person does what the text says and opens the session anew. */
  private async says(seat: Seat): Promise<void> {
    const { r, finds } = this;
    const t = this.open.get(seat);
    if (t === undefined) return;
    const text = `${this.name} n${this.n++} on the ${seat.name}`;
    const { died } = seat;
    for (let held = 0; ; ) {
      while (!seat.awake) await sleep(100);
      const { froze } = seat;
      const { still } = finds;
      const from = Date.now();
      let answer: string | null;
      try {
        answer = await this.turn(seat, t, text);
      } catch (e) {
        const why = String((e as Error).message).slice(0, 400);
        if ((seat.froze > froze || finds.still > still) && / null\b/.test(why)) { // the hook's 30 s went by while the computer stood still
          finds.noted("a hook that a sleep cut", `${text}: ${why.slice(0, 80)}`);
          if (t.known.includes(text)) return this.heardBy(seat, t);
          continue;
        }
        finds.find(`${text}: ${why} (from ${finds.at(from)} to ${finds.at()})`);
        this.open.delete(seat);
        this.heardBy(seat, t);
        t.kill();
        return void seat.windows.delete(t);
      }
      if (answer === null) {
        this.replies.push({ seat, from, to: Date.now() });
        this.heardBy(seat, t);
        return void this.knew.push([...t.known]);
      }
      held++;
      const why = /still answering/.test(answer) ? "still answering" : /are still on/.test(answer) ? "behind" : /has newer messages/.test(answer) ? "old window" : answer.slice(0, 80);
      finds.noted(`held back: ${why}`, text);
      if (held > HELD_AT_MOST + seat.died - died) return finds.find(`${text} was held back ${held} times, the last time with: ${answer.slice(0, 200)}`);
      if (why === "old window" && r() < 0.6) {
        await this.closes(seat);
        return void (await this.opens(seat));
      }
      await sleep(between(r, 1_500, 3_000));
    }
  }

  /** Claude's reply takes a while and calls a tool now and then. */
  private async turn(seat: Seat, t: Typed, text: string): Promise<string | null> {
    if (!(t instanceof TypedClaude)) return t.says(text);
    const { r } = this;
    const held = await t.begins(text);
    if (held !== null) return held;
    const rests = async (): Promise<void> => {
      await sleep(between(r, 100, 3_000));
      while (!seat.awake) await sleep(100);
    };
    await rests();
    if (r() < 0.4) {
      await t.calls("make test");
      await rests();
    }
    await t.ends(heard(text));
    return null;
  }
}

/** What followed each beginning of the conversation, and the words that somebody typed at another computer than the words before while the storm was on. */
function ways(talk: Talk, lists: Iterable<string[]>): { next: Map<string, Set<string>>; moves: number } {
  const next = new Map<string, Set<string>>();
  const moves = new Set<string>();
  for (const said of lists) {
    let last: Seat | undefined;
    said.forEach((w, i) => {
      const before = JSON.stringify(said.slice(0, i));
      next.set(before, (next.get(before) ?? new Set()).add(w));
      const seat = talk.words.get(w);
      if (last !== undefined && seat !== undefined && seat !== last && !w.endsWith(AFTER)) moves.add(w);
      last = seat ?? last;
    });
  }
  return { next, moves: moves.size };
}

/** How often a conversation went on at another computer and became two so far, by what the windows knew. The sessions at the end decide. */
export function soFar(talk: Talk): { moves: number; second: number } {
  const { next, moves } = ways(talk, talk.knew);
  return { moves, second: [...next.values()].filter((words) => words.size > 1).length };
}

/** What came of a conversation: how often it went on at another computer while the storm was on, and the sessions that became two. */
export function cameOf(talk: Talk, sessions: Conversation[], finds: Finds): { moves: number; second: number } {
  const { next, moves } = ways(talk, sessions.map((s) => s.said));
  // Two computers can go on from one place in two ways, and never in three.
  for (const [before, words] of next) if (words.size > 2) finds.find(`${talk.name} went on in ${words.size} ways after ${before.slice(-120)}: ${[...words].join(", ").slice(0, 200)}`);
  const unknown = sessions.flatMap((s) => s.said).filter((w) => !talk.words.has(w));
  if (unknown.length > 0) finds.find(`${talk.name} has words that nobody said: ${unknown.slice(0, 3).join(", ")}`);
  return { moves, second: sessions.length - 1 };
}
