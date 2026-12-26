import {
  startAuthentication,
  startRegistration,
  type PublicKeyCredentialCreationOptionsJSON as SwaCreation,
  type PublicKeyCredentialRequestOptionsJSON as SwaRequest,
} from "@simplewebauthn/browser";
import { D, type AuthenticationResponseJSON, type JoinRequest, type LoginOptionsResponse, type MeResponse, type OwnerYesStatement, type PublicKeyCredentialRequestOptionsJSON, type RegisterOptionsResponse, type RegisterVerifyResponse, type RegistrationResponseJSON } from "../contract.ts";
import { parseValuesYes, type ValuesProject, type ValuesYesStatement } from "../../../../contracts/ts/src/values.ts";
import { isApiError } from "../api/errors.ts";
import { authApi } from "../api/routes.ts";
import { valuesApi } from "../api/values.ts";
import { joinsApi } from "../api/joins.ts";
import { app } from "../state/app.ts";
import { sendTap } from "../state/sending.ts";
import { oldSignInEnded } from "../state/signOut.ts";

export { unlockName } from "./unlock.ts";

// Passkey ceremonies (auth.md §2, §3, §4.4). Options are fetched before the tap when possible, because Safari
// only lets WebAuthn run close to a user gesture.

const FRESH_MS = D.webauthnChallengeTtlMs - 30_000;

export class PasskeyCancelled extends Error {
  /** The browser refused to show the prompt at all: nobody cancelled anything, and a tap of its own may do it. */
  refused = false;
  constructor(message = "Passkey prompt was cancelled") {
    super(message);
    this.name = "PasskeyCancelled";
  }
}

/** Nobody reads a prompt and cancels it this fast: the browser ended it without showing it (Safari, long after a tap). */
const REFUSED_WITHIN_MS = 200;

/** Maps WebAuthn DOM errors to owner-facing outcomes. */
export function passkeyError(e: unknown): Error {
  const name = (e as { name?: string })?.name ?? "";
  const code = (e as { code?: string })?.code ?? "";
  if (name === "NotAllowedError" || name === "AbortError" || code === "ERROR_CEREMONY_ABORTED") return new PasskeyCancelled();
  if (name === "InvalidStateError" || code === "ERROR_AUTHENTICATOR_PREVIOUSLY_REGISTERED") {
    return new Error("This device already has a Lunafold passkey. Sign in with it instead.");
  }
  if (name === "SecurityError") return new Error("Passkeys do not work at this address. Open your hub at its own address.");
  // The browser's own words are for whoever wrote the page. They stay with the error, for the console.
  return new Error("This browser could not use a passkey. Try again, or use another browser or device.", { cause: e });
}

interface Prepared<T> {
  value: T;
  at: number;
}

class Prefetch<T> {
  private p: Promise<Prepared<T>> | null = null;
  constructor(private readonly load: () => Promise<T>) {}
  /** Loads ahead of the tap. Resolves with what it got, or with null when that failed: the tap then loads again. */
  warm(): Promise<T | null> {
    this.p = this.load().then((value) => ({ value, at: Date.now() }));
    return this.p.then(
      (got) => got.value,
      () => (this.p = null),
    );
  }
  /** Single use: a ceremony id is consumed by its verify call. */
  async take(): Promise<T> {
    const p = this.p;
    this.p = null;
    if (p) {
      try {
        const got = await p;
        if (Date.now() - got.at < FRESH_MS) return got.value;
      } catch {
        // fall through to a fresh request
      }
    }
    return this.load();
  }
}

export function guessPasskeyName(ua: string = navigator.userAgent, touch: boolean = navigator.maxTouchPoints > 1): string {
  if (/iPhone/.test(ua)) return "iPhone";
  // An iPad asks for the page of a Mac: only its touch screen tells them apart.
  if (/iPad/.test(ua) || (/Macintosh/.test(ua) && touch)) return "iPad";
  if (/Android/.test(ua)) return "Android phone";
  if (/Macintosh/.test(ua)) return "Mac";
  if (/Windows/.test(ua)) return "Windows PC";
  if (/Linux/.test(ua)) return "Linux PC";
  return "Passkey";
}

/** Opens the device's prompt; what its passkey signed. */
async function answerOf(optionsJSON: PublicKeyCredentialRequestOptionsJSON): Promise<AuthenticationResponseJSON> {
  const asked = performance.now();
  try {
    return (await startAuthentication({ optionsJSON: optionsJSON as unknown as SwaRequest })) as unknown as AuthenticationResponseJSON;
  } catch (e) {
    const error = passkeyError(e);
    if (error instanceof PasskeyCancelled) error.refused = performance.now() - asked < REFUSED_WITHIN_MS;
    throw error;
  }
}

const stepUpOf = ({ webSession }: Pick<MeResponse, "webSession">): number | null => webSession.stepUpAt ?? null;

/** Runs the assertion and has the router check it; returns when the web session last stepped up. */
async function assertion(opts: LoginOptionsResponse): Promise<number | null> {
  const response = await answerOf(opts.optionsJSON);
  await oldSignInEnded();
  return stepUpOf(await authApi.loginVerify(opts.ceremonyId, response));
}

/**
 * The same for an unlock (auth.md §4.4). The owner has shown his face by then, so a check that gets lost on its way is sent
 * again while the page is open, as a tap is (state/sending.ts). It counts once, and one that is over gets a `401`: the web
 * session itself says then whether it was the one before that counted.
 */
async function unlocked({ ceremonyId, optionsJSON }: LoginOptionsResponse): Promise<number | null> {
  const before = app.get().stepUpAt ?? 0;
  const response = await answerOf(optionsJSON);
  await oldSignInEnded();
  const call = async () => {
    try {
      return stepUpOf(await authApi.loginVerify(ceremonyId, response));
    } catch (e) {
      if (!isApiError(e, "unauthorized")) throw e;
      const at = stepUpOf(await authApi.me());
      if (at !== null && at > before) return at;
      throw new Error("Your hub did not accept the unlock. Try again.", { cause: e });
    }
  };
  return sendTap({ id: ceremonyId, sessionId: "", at: Date.now() }, { life: D.webauthnChallengeTtlMs, kept: false, call });
}

export function createSignIn(stepUp: boolean) {
  const pre = new Prefetch<LoginOptionsResponse>(() => authApi.loginOptions(stepUp ? { stepUp: true } : {}));
  return {
    warm: () => void pre.warm(),
    /** Runs the assertion; returns the verified web session. */
    run: async (): Promise<{ stepUpAt: number | null }> => ({ stepUpAt: await (stepUp ? unlocked : assertion)(await pre.take()) }),
  };
}

/**
 * The owner's yes to Auto mode and Bypass permissions (auth.md §4.5): a step-up whose passkey signs the text the router
 * answers with. An answer without that text, from an older router, would be a step-up only, so here it is an error.
 */
export function createOwnerYes() {
  const pre = new Prefetch(async () => {
    const opts = await authApi.loginOptions({ stepUp: true, ownerYes: true });
    if (!opts.statement) throw new Error("Your hub is older than this page. Update Lunafold, then try again.");
    return { opts, statement: JSON.parse(opts.statement) as OwnerYesStatement };
  });
  return {
    warm: () => pre.warm(),
    async run(): Promise<{ stepUpAt: number | null; statement: OwnerYesStatement }> {
      const { opts, statement } = await pre.take();
      return { stepUpAt: await assertion(opts), statement };
    },
  };
}

/**
 * The owner's yes to a new computer (auth.md §4.7): his passkey signs a text with the number he typed, which the router
 * writes. So the options are for one number, and are there before the tap once the number is whole.
 */
export function createJoinYes(requestId: string) {
  let asked: { number: string; pre: Prefetch<LoginOptionsResponse> } | null = null;
  const of = (number: string) => {
    if (asked?.number !== number) asked = { number, pre: new Prefetch(() => joinsApi.yesOptions(requestId, number)) };
    return asked.pre;
  };
  return {
    warm: (number: string) => void of(number).warm(),
    async run(number: string): Promise<JoinRequest> {
      const opts = await of(number).take();
      if (!opts.statement) throw new Error("Your hub is older than this page. Update Lunafold, then try again.");
      return joinsApi.yes(requestId, opts.ceremonyId, await answerOf(opts.optionsJSON));
    },
  };
}

/**
 * The owner's yes to a project's values, on one machine or on every one (values.md §5.2). It is a step-up too. A text that
 * is no such yes, or one to something else than the page asked for, is never put before the passkey.
 */
export function createValuesYes(project: ValuesProject, deviceId: string | null) {
  const pre = new Prefetch(async () => {
    const opts = await valuesApi.yesOptions({ project, deviceId });
    const says = parseValuesYes(opts.statement);
    if (says?.project?.spaceId !== project.spaceId || says.project.root !== project.root || says.deviceId !== deviceId) throw new Error("Your hub asked for something else. Update Lunafold, then try again.");
    return { opts, says };
  });
  return {
    warm: async () => (await pre.warm())?.says ?? null,
    async run(): Promise<ValuesYesStatement> {
      const { opts, says } = await pre.take();
      await valuesApi.giveYes(opts.ceremonyId, await answerOf(opts.optionsJSON));
      return says;
    },
  };
}

export function createRegistration(setupCode: string | null) {
  const pre = new Prefetch<RegisterOptionsResponse>(() => authApi.registerOptions(setupCode ?? undefined));
  return {
    warm: () => void pre.warm(),
    async run(name: string): Promise<RegisterVerifyResponse> {
      const opts = await pre.take();
      let response: RegistrationResponseJSON;
      try {
        response = (await startRegistration({ optionsJSON: opts.optionsJSON as unknown as SwaCreation })) as unknown as RegistrationResponseJSON;
      } catch (e) {
        throw passkeyError(e);
      }
      await oldSignInEnded();
      return authApi.registerVerify({ ceremonyId: opts.ceremonyId, response, name: name.slice(0, 64) || undefined });
    },
  };
}

export async function fetchMe(): Promise<MeResponse> {
  return authApi.me();
}

export function webAuthnAvailable(): boolean {
  return typeof window !== "undefined" && typeof window.PublicKeyCredential === "function";
}
