// The free day as forwarding sees it (stream.md §12.5, D-528): all requests of the hub, with each socket message as one.
// Forwarding stops at its share of them, so that sync and sessions keep the rest. The tunnels' messages are counted here,
// everything else where the day's quota is (`RowQuota`).
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { nextUtcMidnight, utcDay } from "../lib/clock.ts";
import type { Db } from "./db.ts";

const META = "tunnel_messages";

/** The messages of open tunnels, counted in their sockets' attachments (tunnel.ts). A restart of the hub loses those. */
export interface TunnelCount {
  counted(day: string): number;
  /** The row has them now. */
  uncount(): void;
}

export class DayCount {
  private day = "";
  /** What the row says, and when it was written. `paused`: the day reached the share, which ends only with it. */
  private saved = 0;
  private savedAt = 0;
  private paused = false;
  /** The messages of sockets that closed since then. */
  private closed = 0;

  /** `limit` null (Paid): nothing is counted, and forwarding never pauses. `others`: the day's requests beside the tunnels'. */
  constructor(
    private readonly db: Db,
    private readonly limit: number | null,
    private readonly tunnels: TunnelCount,
    private readonly others: (at: number) => number,
  ) {}

  private load(at: number): void {
    const day = utcDay(at);
    if (day === this.day) return;
    const row = this.db.getMeta<{ day: string; used: number; at: number; paused: boolean }>(META);
    const today = row?.day === day ? row : null;
    this.day = day;
    this.saved = today?.used ?? 0;
    this.savedAt = row?.at ?? 0;
    this.paused = today?.paused ?? false;
    this.closed = 0;
  }

  /** The messages of a socket that closed. */
  add(at: number, n: number): void {
    if (this.limit === null) return;
    this.load(at);
    this.closed += n;
  }

  /** The tunnels' messages of the day. */
  forwarded(at: number): number {
    if (this.limit === null) return 0;
    this.load(at);
    return this.saved + this.closed + this.tunnels.counted(this.day);
  }

  used(at: number): number {
    return this.forwarded(at) + this.others(at);
  }

  /** The end of the day once its share is reached, else null. */
  pausedUntil(at: number): number | null {
    if (this.limit === null) return null;
    this.load(at);
    return this.paused || this.used(at) >= this.limit ? nextUtcMidnight(at) : null;
  }

  /** Whether a tunnel's message must end like every other entry (App.afterEntry): to pause, or to save. */
  due(at: number): boolean {
    return this.limit !== null && (this.used(at) >= this.limit || at - this.savedAt >= DEFAULTS.dayCountSaveMs);
  }

  /**
   * From App.flush. Saved at once is what only the memory has: the messages of a socket that closed, and that the share is
   * reached, because the pause must outlive the tunnels that it closes.
   */
  save(at: number): void {
    if (this.limit === null) return;
    const used = this.forwarded(at);
    const reached = !this.paused && this.used(at) >= this.limit;
    if (!reached && this.closed === 0 && (used === this.saved || at - this.savedAt < DEFAULTS.dayCountSaveMs)) return;
    this.paused ||= reached;
    this.savedAt = at; // also when the day has no row left for it (D-504): then the count stays where it is
    if (!this.db.note(() => this.db.setMeta(META, { day: this.day, used, at, paused: this.paused }))) return;
    this.tunnels.uncount();
    this.saved = used;
    this.closed = 0;
  }
}
