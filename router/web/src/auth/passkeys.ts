import {
  startAuthentication,
  startRegistration,
  type PublicKeyCredentialCreationOptionsJSON as SwaCreation,
  type PublicKeyCredentialRequestOptionsJSON as SwaRequest,
} from "@simplewebauthn/browser";
import { D, type AuthenticationResponseJSON, type JoinRequest, type LoginOptionsResponse, type MeResponse, type OwnerYesStatement, type PublicKeyCredentialRequestOptionsJSON, type RegisterOptionsResponse, type RegisterVerifyResponse, type RegistrationResponseJSON } from "../contract.ts";
import { parseValuesYes, type SealKey, type ValuesProject, type ValuesYesOptionsResponse, type ValuesYesStatement } from "../../../../contracts/ts/src/values.ts";
import { isApiError } from "../api/errors.ts";
import { authApi } from "../api/routes.ts";
import { valuesApi } from "../api/values.ts";
import { joinsApi } from "../api/joins.ts";
import { app } from "../state/app.ts";
import { sendTap } from "../state/sending.ts";
import { oldSignInEnded } from "../state/signOut.ts";
import type { Asks, KeyPart, OpenedKey, Ready } from "./keyAsk.ts";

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

/**
 * What a prompt needs: the hub's answer, and what to do about the passkey's own key where that answer speaks of one
 * (values.md §11.2). Without that code the prompt is one as ever.
 */
async function ready<T extends Asks>(ask: (sealKey?: SealKey) => Promise<T>): Promise<Ready<T>> {
  const opts = await ask();
  const plain = { opts, key: null };
  if (!opts.ownerKey) return plain;
  const more = await import("./keyAsk.ts").catch(() => null);
  return more ? more.withKey(opts, ask) : plain;
}

/** What the page sends of an answer, and the key that it opened: that one stays here. */
interface Answer {
  response: AuthenticationResponseJSON;
  ownerKey?: { wrapped: string };
  opened?: OpenedKey | null;
}

/** Opens the device's prompt; what its passkey signed. What an extension gave never leaves this function. */
export async function answerOf(optionsJSON: PublicKeyCredentialRequestOptionsJSON, key: KeyPart | null = null): Promise<Answer> {
  const asked = performance.now();
  try {
    const response = (await startAuthentication({ optionsJSON: (key ? { ...optionsJSON, extensions: key.extensions } : optionsJSON) as unknown as SwaRequest })) as unknown as AuthenticationResponseJSON;
    return key ? { response: { ...response, clientExtensionResults: {} }, ...(await key.done(response.clientExtensionResults)) } : { response };
  } catch (e) {
    const error = passkeyError(e);
    if (error instanceof PasskeyCancelled) error.refused = performance.now() - asked < REFUSED_WITHIN_MS;
    throw error;
  }
}

const stepUpOf = ({ webSession }: Pick<MeResponse, "webSession">): number | null => webSession.stepUpAt ?? null;

/** Runs the assertion and has the router check it; returns when the web session last stepped up. */
async function assertion({ opts, key }: Ready<LoginOptionsResponse>): Promise<{ stepUpAt: number | null; opened: OpenedKey | null }> {
  const { response, ownerKey, opened } = await answerOf(opts.optionsJSON, key);
  await oldSignInEnded();
  return { stepUpAt: stepUpOf(await authApi.loginVerify(opts.ceremonyId, response, ownerKey)), opened: opened ?? null };
}

/**
 * The same for an unlock (auth.md §4.4). The owner has shown his face by then, so a check that gets lost on its way is sent
 * again while the page is open, as a tap is (state/sending.ts). It counts once, and one that is over gets a `401`: the web
 * session itself says then whether it was the one before that counted.
 */
async function unlocked({ opts: { ceremonyId, optionsJSON }, key }: Ready<LoginOptionsResponse>): Promise<{ stepUpAt: number | null; opened: OpenedKey | null }> {
  const before = app.get().stepUpAt ?? 0;
  const { response, ownerKey, opened } = await answerOf(optionsJSON, key);
  await oldSignInEnded();
  const call = async () => {
    try {
      return stepUpOf(await authApi.loginVerify(ceremonyId, response, ownerKey));
    } catch (e) {
      if (!isApiError(e, "unauthorized")) throw e;
      const at = stepUpOf(await authApi.me());
      if (at !== null && at > before) return at;
      throw new Error("Your hub did not accept the unlock. Try again.", { cause: e });
    }
  };
  const stepUpAt = await sendTap({ id: ceremonyId, sessionId: "", at: Date.now() }, { life: D.webauthnChallengeTtlMs, kept: false, call });
  return { stepUpAt, opened: opened ?? null };
}

export function createSignIn(stepUp: boolean) {
  const pre = new Prefetch(() => ready((ownerKey) => authApi.loginOptions(stepUp ? { stepUp: true, ownerKey } : {})));
  return {
    warm: () => void pre.warm(),
    /** Runs the assertion; returns the verified web session. */
    run: async (): Promise<{ stepUpAt: number | null }> => ({ stepUpAt: (await (stepUp ? unlocked : assertion)(await pre.take())).stepUpAt }),
  };
}

/** A step-up that opens the owner's key (values.md §11.4); `opened` is null when this passkey cannot do it here. */
export function createKeyOpening() {
  const pre = new Prefetch(() => ready(() => authApi.loginOptions({ stepUp: true, openOwnerKey: true })));
  return { warm: () => void pre.warm(), run: async () => unlocked(await pre.take()) };
}

/**
 * The owner's yes to Auto mode and Bypass permissions (auth.md §4.5): a step-up whose passkey signs the text the router
 * answers with. An answer without that text, from an older router, would be a step-up only, so here it is an error.
 */
export function createOwnerYes() {
  const pre = new Prefetch(async () => {
    const asks = await ready((ownerKey) => authApi.loginOptions({ stepUp: true, ownerYes: true, ownerKey }));
    if (!asks.opts.statement) throw new Error("Your hub is older than this page. Update Lunafold, then try again.");
    return { asks, statement: JSON.parse(asks.opts.statement) as OwnerYesStatement };
  });
  return {
    warm: () => pre.warm(),
    async run(): Promise<{ stepUpAt: number | null; statement: OwnerYesStatement }> {
      const { asks, statement } = await pre.take();
      return { stepUpAt: (await assertion(asks)).stepUpAt, statement };
    },
  };
}

/**
 * The owner's yes to a new computer (auth.md §4.7): his passkey signs a text with the number he typed, which the router
 * writes. So the options are for one number, and are there before the tap once the number is whole.
 */
export function createJoinYes(requestId: string) {
  let asked: { number: string; pre: Prefetch<Ready<LoginOptionsResponse>> } | null = null;
  const of = (number: string) => {
    if (asked?.number !== number) asked = { number, pre: new Prefetch(() => ready((ownerKey) => joinsApi.yesOptions(requestId, number, ownerKey))) };
    return asked.pre;
  };
  return {
    warm: (number: string) => void of(number).warm(),
    async run(number: string): Promise<JoinRequest> {
      const { opts, key } = await of(number).take();
      if (!opts.statement) throw new Error("Your hub is older than this page. Update Lunafold, then try again.");
      const { response, ownerKey, opened } = await answerOf(opts.optionsJSON, key);
      const answered = await joinsApi.yes(requestId, opts.ceremonyId, response, ownerKey);
      // The same touch opened the owner's copies: they follow once the computer is in.
      if (opened) void import("../state/bringValues.ts").then((m) => m.bringAfterJoin(requestId, opened)).catch(() => undefined);
      return answered;
    },
  };
}

/**
 * The owner's yes to a project's values, on one machine or on every one (values.md §5.2), or with no project to those of
 * every project on one of his computers (§10.2). It is a step-up too. A text that
 * is no such yes, or one to something else than the page asked for, is never put before the passkey.
 */
export function createValuesYes(project: ValuesProject | null, deviceId: string | null) {
  const pre = new Prefetch(async () => {
    const asks = await ready<ValuesYesOptionsResponse>((ownerKey) => valuesApi.yesOptions({ project, deviceId, ownerKey }));
    const says = parseValuesYes(asks.opts.statement);
    if (!says || says.project?.spaceId !== project?.spaceId || says.project?.root !== project?.root || says.deviceId !== deviceId) throw new Error("Your hub asked for something else. Update Lunafold, then try again.");
    return { asks, says };
  });
  return {
    warm: async () => (await pre.warm())?.says ?? null,
    async run(): Promise<ValuesYesStatement> {
      const { asks: { opts, key }, says } = await pre.take();
      const { response, ownerKey, opened } = await answerOf(opts.optionsJSON, key);
      await valuesApi.giveYes(opts.ceremonyId, response, ownerKey);
      if (opened && project === null && deviceId) void import("../state/bringValues.ts").then((m) => m.bringSoon(deviceId, opened)).catch(() => undefined);
      return says;
    },
  };
}

export function createRegistration(setupCode: string | null) {
  const pre = new Prefetch<RegisterOptionsResponse>(() => authApi.registerOptions(setupCode ?? undefined));
  return {
    warm: () => void pre.warm(),
    /** The new passkey was sent, and the hub said neither yes nor no: it may have it, and its code is used then (auth.md §3). */
    unheard: false,
    async run(name: string): Promise<RegisterVerifyResponse> {
      const opts = await pre.take();
      let response: RegistrationResponseJSON;
      try {
        response = (await startRegistration({ optionsJSON: opts.optionsJSON as unknown as SwaCreation })) as unknown as RegistrationResponseJSON;
      } catch (e) {
        throw passkeyError(e);
      }
      await oldSignInEnded();
      try {
        return await authApi.registerVerify({ ceremonyId: opts.ceremonyId, response, name: name.slice(0, 64) || undefined });
      } catch (e) {
        // A browser sends a request again by itself when its connection breaks. The hub has the passkey from the first time
        // then, and to the second one it says that it does not know this ceremony any more. So it does when the answer is late.
        const gone = isApiError(e, "invalid_request") && e.details.field === "ceremonyId";
        if (gone || (isApiError(e) && (e.status === 0 || e.status >= 500) && !e.is("platform_quota_exceeded"))) this.unheard = true;
        throw gone ? new Error("That took too long, or the connection broke. Tap the button to try again.") : e;
      }
    },
  };
}

export async function fetchMe(): Promise<MeResponse> {
  return authApi.me();
}

export function webAuthnAvailable(): boolean {
  return typeof window !== "undefined" && typeof window.PublicKeyCredential === "function";
}
