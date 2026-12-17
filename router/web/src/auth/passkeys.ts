import {
  startAuthentication,
  startRegistration,
  type PublicKeyCredentialCreationOptionsJSON as SwaCreation,
  type PublicKeyCredentialRequestOptionsJSON as SwaRequest,
} from "@simplewebauthn/browser";
import { D, type AuthenticationResponseJSON, type LoginOptionsResponse, type MeResponse, type RegisterOptionsResponse, type RegisterVerifyResponse, type RegistrationResponseJSON } from "../contract.ts";
import { authApi } from "../api/routes.ts";

// Passkey ceremonies (auth.md §2, §3, §4.4). Options are fetched before the tap when possible, because Safari
// only lets WebAuthn run close to a user gesture.

const FRESH_MS = D.webauthnChallengeTtlMs - 30_000;

export class PasskeyCancelled extends Error {
  constructor(message = "Passkey prompt was cancelled") {
    super(message);
    this.name = "PasskeyCancelled";
  }
}

/** Maps WebAuthn DOM errors to owner-facing outcomes. */
export function passkeyError(e: unknown): Error {
  const name = (e as { name?: string })?.name ?? "";
  const code = (e as { code?: string })?.code ?? "";
  if (name === "NotAllowedError" || name === "AbortError" || code === "ERROR_CEREMONY_ABORTED") return new PasskeyCancelled();
  if (name === "InvalidStateError" || code === "ERROR_AUTHENTICATOR_PREVIOUSLY_REGISTERED") {
    return new Error("This device already has a Lunafold passkey. Sign in with it instead.");
  }
  if (name === "SecurityError") return new Error("Passkeys are not allowed on this address. Open the router's own URL.");
  return e instanceof Error ? e : new Error(String(e));
}

interface Prepared<T> {
  value: T;
  at: number;
}

class Prefetch<T> {
  private p: Promise<Prepared<T>> | null = null;
  constructor(private readonly load: () => Promise<T>) {}
  warm(): void {
    this.p = this.load().then((value) => ({ value, at: Date.now() }));
    this.p.catch(() => (this.p = null));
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

export function guessPasskeyName(ua: string = navigator.userAgent): string {
  if (/iPhone/.test(ua)) return "iPhone";
  if (/iPad/.test(ua)) return "iPad";
  if (/Android/.test(ua)) return "Android phone";
  if (/Macintosh/.test(ua)) return "Mac";
  if (/Windows/.test(ua)) return "Windows PC";
  return "Passkey";
}

export function createSignIn(stepUp: boolean) {
  const pre = new Prefetch<LoginOptionsResponse>(() => authApi.loginOptions(stepUp));
  return {
    warm: () => pre.warm(),
    /** Runs the assertion; returns the verified web session. */
    async run(): Promise<{ stepUpAt: number | null }> {
      const opts = await pre.take();
      let response: AuthenticationResponseJSON;
      try {
        response = (await startAuthentication({ optionsJSON: opts.optionsJSON as unknown as SwaRequest })) as unknown as AuthenticationResponseJSON;
      } catch (e) {
        throw passkeyError(e);
      }
      const res = await authApi.loginVerify(opts.ceremonyId, response);
      return { stepUpAt: res.webSession.stepUpAt ?? null };
    },
  };
}

export function createRegistration(setupCode: string | null) {
  const pre = new Prefetch<RegisterOptionsResponse>(() => authApi.registerOptions(setupCode ?? undefined));
  return {
    warm: () => pre.warm(),
    async run(name: string): Promise<RegisterVerifyResponse> {
      const opts = await pre.take();
      let response: RegistrationResponseJSON;
      try {
        response = (await startRegistration({ optionsJSON: opts.optionsJSON as unknown as SwaCreation })) as unknown as RegistrationResponseJSON;
      } catch (e) {
        throw passkeyError(e);
      }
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
