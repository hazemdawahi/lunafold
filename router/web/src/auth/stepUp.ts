import { D } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { serverClock } from "../lib/clock.ts";
import { modeLabel, needsYes, yesStands } from "../state/agentMode.ts";
import { app } from "../state/app.ts";
import { createStore } from "../state/store.ts";

// Step-up orchestration (auth.md §4.4): a fresh passkey assertion on the same web session before sensitive
// actions. The sheet (ui/auth/StepUpSheet.tsx) performs the ceremony and calls `completeStepUp`. The owner's yes to Auto
// mode and Bypass permissions (§4.5) is such a request too, with a card of its own in the sheet's place.

/** What the card of the owner's yes asks about (ui/sessions/OwnerYesCard.tsx). */
export interface OwnerYesAsk {
  /** The mode he picked. */
  mode: string;
  /** Offers the mode for new sessions as well. */
  newSessions: boolean;
}

export interface StepUpRequest {
  reason: string;
  yes?: OwnerYesAsk;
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

/**
 * The owner's own "no" to the unlock, in the sheet or in the device's prompt, and a tap whose time is over
 * (state/sending.ts): nothing failed, so nothing is reported. By name, because the prompt's own error comes from code that
 * loads later (auth/passkeys.ts).
 */
export function isCancelled(e: unknown): boolean {
  const name = (e as { name?: unknown } | null)?.name;
  return name === "StepUpCancelled" || name === "PasskeyCancelled" || name === "TapOver";
}

/** True when the last step-up is recent enough for `maxAgeMs` (router time). */
export function stepUpFresh(maxAgeMs: number = D.stepUpMaxAgeMs, now: number = serverClock.now()): boolean {
  const at = app.get().stepUpAt;
  // Keep a margin so the router does not see a step-up that expired in flight.
  return at !== null && now - at <= maxAgeMs - 5000;
}

/** Opens the passkey sheet, or the card of the owner's yes, and resolves once the owner confirmed. */
export function requestStepUp(reason: string, yes?: OwnerYesAsk): Promise<void> {
  const prev = stepUpState.get().request;
  if (prev) prev.reject(new StepUpCancelled());
  return new Promise<void>((resolve, reject) => {
    stepUpState.set({ request: { reason, yes, resolve, reject } });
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

/**
 * Runs `action` for a mode the owner picked. The first time ever that it is Auto mode or Bypass permissions, the card asks
 * for his yes before it (auth.md §4.5, D-370); from then on nothing asks, on any machine. The router has the last word: its
 * refusal brings the card too, for a page that has no status of the hub's own yet or whose yes was just taken back elsewhere.
 */
export async function withOwnerYes<T>(mode: string, action: () => Promise<T>, newSessions = true): Promise<T> {
  const ask = () => requestStepUp(`Use ${modeLabel(mode)}`, { mode, newSessions });
  const { status, stale } = app.get();
  if (needsYes(mode) && status && !stale && !yesStands(status)) await ask();
  try {
    return await action();
  } catch (e) {
    if (!needsYes(mode) || !isApiError(e, "invalid_request") || e.details.reason !== "not_allowed") throw e;
    await ask();
    return action();
  }
}
