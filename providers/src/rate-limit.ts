import type { Clock } from "./clock.ts";

/**
 * Token bucket: `ratePerS` tokens a second, at most `burst` saved. `take()` resolves in call order once a token is
 * free, so the callers of one bucket are serialized and paced instead of polling. A caller with a deadline never
 * waits past it, neither behind earlier callers nor for a Retry-After block: it gets `false` and takes no token.
 */
export class TokenBucket {
  private tokens: number;
  private refilledAt: number;
  private blockedUntil = 0;
  private tail: Promise<unknown> = Promise.resolve();

  constructor(
    private readonly ratePerS: number,
    private readonly burst: number,
    private readonly clock: Clock,
  ) {
    this.tokens = burst;
    this.refilledAt = clock.now();
  }

  /** True once a token is taken; false when none is free before `deadline` (clock time). */
  take(deadline?: number): Promise<boolean> {
    const ticket = { abandoned: false };
    const turn = this.tail.then(() => this.acquire(deadline, ticket));
    this.tail = turn.catch(() => undefined);
    if (deadline === undefined) return turn;
    return new Promise<boolean>((resolve, reject) => {
      const cancel = this.clock.setTimer(Math.max(0, deadline - this.clock.now()), () => {
        ticket.abandoned = true;
        resolve(false);
      });
      turn.then(
        (ok) => {
          cancel();
          resolve(ok);
        },
        (err: unknown) => {
          cancel();
          reject(err);
        },
      );
    });
  }

  /** No token before `until` (the API answered 429); afterwards one call, then the normal pace. */
  blockUntil(until: number): void {
    if (until <= this.blockedUntil) return;
    this.blockedUntil = until;
    this.tokens = Math.min(this.tokens, 1);
    this.refilledAt = until;
  }

  /** When the next token is free, not counting callers already waiting. */
  readyAt(): number {
    const now = this.clock.now();
    if (now < this.blockedUntil) return this.blockedUntil;
    const tokens = Math.min(this.burst, this.tokens + ((now - this.refilledAt) * this.ratePerS) / 1000);
    return tokens >= 1 ? now : now + Math.ceil(((1 - tokens) * 1000) / this.ratePerS);
  }

  private async acquire(deadline: number | undefined, ticket: { abandoned: boolean }): Promise<boolean> {
    for (;;) {
      const now = this.clock.now();
      if (ticket.abandoned || (deadline !== undefined && now >= deadline)) return false;
      let wait: number;
      if (now < this.blockedUntil) {
        wait = this.blockedUntil - now;
      } else {
        this.tokens = Math.min(this.burst, this.tokens + ((now - this.refilledAt) * this.ratePerS) / 1000);
        this.refilledAt = now;
        if (this.tokens >= 1) {
          this.tokens -= 1;
          return true;
        }
        wait = Math.ceil(((1 - this.tokens) * 1000) / this.ratePerS);
      }
      if (deadline !== undefined && now + wait >= deadline) return false;
      await this.clock.sleep(wait);
    }
  }
}
