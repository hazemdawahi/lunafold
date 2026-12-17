// Manual clock and timers for code that takes setTimeout/clearTimeout/now as dependencies.

interface Timer {
  at: number;
  fn: () => void;
}

export class FakeTimers {
  now = 1_797_431_405_000;
  private nextId = 1;
  private timers = new Map<number, Timer>();

  readonly setTimeout = (fn: () => void, ms: number): number => {
    const id = this.nextId++;
    this.timers.set(id, { at: this.now + Math.max(0, ms), fn });
    return id;
  };

  readonly clearTimeout = (handle: unknown): void => {
    this.timers.delete(handle as number);
  };

  get pending(): number {
    return this.timers.size;
  }

  /** Delay until the earliest timer, or null when none is set. */
  nextDelay(): number | null {
    let min: number | null = null;
    for (const t of this.timers.values()) if (min === null || t.at < min) min = t.at;
    return min === null ? null : min - this.now;
  }

  /** Moves time forward, running every timer that comes due (in due order, ties by creation). */
  advance(ms: number): void {
    const end = this.now + ms;
    for (;;) {
      let id = -1;
      let at = Infinity;
      for (const [k, t] of this.timers) {
        if (t.at <= end && t.at < at) {
          at = t.at;
          id = k;
        }
      }
      if (id < 0) break;
      const t = this.timers.get(id)!;
      this.timers.delete(id);
      this.now = Math.max(this.now, t.at);
      t.fn();
    }
    this.now = end;
  }
}

/** Lets pending promise callbacks run. */
export const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));
