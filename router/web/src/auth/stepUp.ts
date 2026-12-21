import { D } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { serverClock } from "../lib/clock.ts";
import { app } from "../state/app.ts";
import { createStore } from "../state/store.ts";

// Step-up orchestration (auth.md §4.4): a fresh passkey assertion on the same web session before sensitive
// actions. The sheet (ui/StepUpSheet.tsx) performs the ceremony and calls `completeStepUp`.

export interface StepUpRequest {
  reason: string;
  resolve(): void;
  reject(e: Error): void;
}

export const stepUpState = createStore<{ request: StepUpRequest | null }>({ request: null });

export class StepUpCancelled extends Error {
  constructor() {
    super("Passkey confirmation cancelled");
    this.name = "StepUpCancelled";
  }
}

/** True when the last step-up is recent enough for `maxAgeMs` (router time). */
export function stepUpFresh(maxAgeMs: number = D.stepUpMaxAgeMs, now: number = serverClock.now()): boolean {
  const at = app.get().stepUpAt;
  // Keep a margin so the router does not see a step-up that expired in flight.
  return at !== null && now - at <= maxAgeMs - 5000;
}

/** Opens the passkey sheet and resolves once the owner confirmed. */
export function requestStepUp(reason: string): Promise<void> {
  const prev = stepUpState.get().request;
  if (prev) prev.reject(new StepUpCancelled());
  return new Promise<void>((resolve, reject) => {
    stepUpState.set({ request: { reason, resolve, reject } });
  });
}

export function completeStepUp(ok: boolean): void {
  const req = stepUpState.get().request;
  stepUpState.set({ request: null });
  if (!req) return;
  if (ok) req.resolve();
  else req.reject(new StepUpCancelled());
}

export interface StepUpOptions {
  reason: string;
  /** Runs the passkey in the sheet's place, for a button that says so itself. */
  confirm?: () => Promise<void>;
  /** Default `stepUpMaxAgeMs`; `stepUpApproveMaxAgeMs` for allow answers on laptop sessions. */
  maxAgeMs?: number;
  /** Ask before the first attempt when the last step-up is too old (default true). */
  precheck?: boolean;
}

/** Runs `action`; asks for a step-up first when needed and once more on `403 step_up_required`. */
export async function withStepUp<T>(action: () => Promise<T>, opts: StepUpOptions): Promise<T> {
  const maxAge = opts.maxAgeMs ?? D.stepUpMaxAgeMs;
  const confirm = opts.confirm ?? (() => requestStepUp(opts.reason));
  if (opts.precheck !== false && !stepUpFresh(maxAge)) await confirm();
  try {
    return await action();
  } catch (e) {
    if (!isApiError(e, "step_up_required")) throw e;
    await confirm();
    return action();
  }
}
