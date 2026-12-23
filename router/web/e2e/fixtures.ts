import { generateKeyPairSync } from "node:crypto";
import { test as base, expect, type APIRequestContext, type BrowserContext, type Page } from "@playwright/test";
import { TEST_CREDENTIAL_ID, TEST_USER_HANDLE } from "./mock/ids.ts";
import type { PushState } from "./mock/push.ts";

// Shared fixtures: a mock-router client, a signed-in page and a WebAuthn authenticator.
// Chromium gets a real virtual authenticator (CDP WebAuthn domain); WebKit has none that Playwright can drive, so it gets a
// scripted navigator.credentials that answers with the challenge and origin the mock router checks.

export interface MockClient {
  reset(opts?: { fresh?: boolean }): Promise<void>;
  /** Signs in without a ceremony and puts the cookie into the browser context. */
  signIn(context: BrowserContext, opts?: { stepUp?: boolean }): Promise<void>;
  log(): Promise<Array<{ method: string; path: string; query: string; csrf: string | null; body: unknown }>>;
  clearLog(): Promise<void>;
  frames(): Promise<Array<Record<string, unknown>>>;
  state(): Promise<{ setupCode: string; passkeys: number; webSessions: number; viewers: number }>;
  fail(f: { method: string; path: string; status: number; code: string; details?: Record<string, unknown>; times?: number; retryAfterMs?: number }): Promise<void>;
  remoteWrite(ns: string, path: string, text: string | null): Promise<void>;
  closeViewers(code: number): Promise<void>;
  emit(sessionId: string, type: string, eventKey: string, data: Record<string, unknown>): Promise<void>;
  ephemeral(sessionId: string, events: unknown[]): Promise<void>;
  patchSession(sessionId: string, patch: Record<string, unknown>): Promise<void>;
  /** Changes the first device of a kind ("laptop", "machine"), as its own reports would: `{ presence: "online" }`. */
  patchDevice(kind: string, patch: Record<string, unknown>): Promise<void>;
  /** Changes what the router knows about notifications (mock/push.ts), and says what it knows now. */
  push(patch?: Partial<PushState>): Promise<PushState>;
  /** Adds the demo session and its document (mock/demo.ts, ids `S_DEMO` and `DEMO_DOC`). */
  demo(): Promise<void>;
  /** Removes a session without telling the viewers, as if it went while this page was offline. */
  forgetSession(sessionId: string): Promise<void>;
  staleStepUp(): Promise<void>;
  /** The owner's yes to Auto mode and Bypass permissions stands, given before this test (auth.md §4.5); `refusedBy` did not take it. */
  ownerYes(refusedBy?: "laptop" | "machine"): Promise<void>;
  /** A passkey of this name is older than the one this browser signs in with: the router asks it for the yes. */
  olderPasskey(name: string): Promise<void>;
  /** D-344: a folder of the first space whose own files can run commands: a new session there waits for trust. */
  folderCommands(cwd: string, card: { groups: unknown[]; changes: unknown[] } | null): Promise<void>;
}

function mockClient(request: APIRequestContext, baseURL: string): MockClient {
  const post = async (path: string, data: unknown = {}) => {
    const res = await request.post(`${baseURL}/__mock/${path}`, { data });
    expect(res.ok(), `mock ${path}`).toBeTruthy();
    return res.json() as Promise<unknown>;
  };
  const get = async (path: string) => (await request.get(`${baseURL}/__mock/${path}`)).json() as Promise<unknown>;
  return {
    reset: async (opts = {}) => void (await post("reset", opts)),
    signIn: async (context, opts = {}) => {
      const c = (await post("login", opts)) as { name: string; value: string };
      await context.addCookies([{ name: c.name, value: c.value, url: baseURL, httpOnly: true, sameSite: "Strict" }]);
    },
    log: () => get("log") as ReturnType<MockClient["log"]>,
    clearLog: async () => void (await request.delete(`${baseURL}/__mock/log`)),
    frames: () => get("frames") as ReturnType<MockClient["frames"]>,
    state: () => get("state") as ReturnType<MockClient["state"]>,
    fail: async (f) => void (await post("fail", f)),
    remoteWrite: async (ns, path, text) => void (await post("remote-write", { ns, path, text })),
    closeViewers: async (code) => void (await post("close-viewers", { code })),
    emit: async (sessionId, type, eventKey, data) => void (await post("emit", { sessionId, type, eventKey, data })),
    ephemeral: async (sessionId, events) => void (await post("ephemeral", { sessionId, events })),
    patchSession: async (sessionId, patch) => void (await post("session", { sessionId, patch })),
    patchDevice: async (kind, patch) => void (await post("device", { kind, patch })),
    push: (patch = {}) => post("push", patch) as Promise<PushState>,
    demo: async () => void (await post("demo")),
    forgetSession: async (sessionId) => void (await post("forget-session", { sessionId })),
    staleStepUp: async () => void (await post("stale-step-up")),
    ownerYes: async (refusedBy) => void (await post("owner-yes", { refusedBy })),
    olderPasskey: async (name) => void (await post("older-passkey", { name })),
    folderCommands: async (cwd, card) => void (await post("folder-commands", { cwd, card })),
  };
}

export interface Authenticator {
  /** Number of create/get calls the page made. */
  calls(): Promise<{ create: number; get: number }>;
}

const b64 = (s: string) => Buffer.from(s, "base64url").toString("base64");

async function chromiumAuthenticator(context: BrowserContext, page: Page, withCredential: boolean): Promise<Authenticator> {
  const cdp = await context.newCDPSession(page);
  await cdp.send("WebAuthn.enable", { enableUI: false });
  const { authenticatorId } = await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: { protocol: "ctap2", transport: "internal", hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  });
  if (withCredential) {
    const { privateKey } = generateKeyPairSync("ec", { namedCurve: "P-256" });
    await cdp.send("WebAuthn.addCredential", {
      authenticatorId,
      credential: {
        credentialId: b64(TEST_CREDENTIAL_ID),
        isResidentCredential: true,
        rpId: "localhost",
        privateKey: privateKey.export({ format: "der", type: "pkcs8" }).toString("base64"),
        userHandle: b64(TEST_USER_HANDLE),
        signCount: 0,
      },
    });
  }
  let create = 0;
  let get = 0;
  cdp.on("WebAuthn.credentialAdded", () => create++);
  cdp.on("WebAuthn.credentialAsserted", () => get++);
  return { calls: async () => ({ create, get }) };
}

/** Runs in the page before its scripts: a scripted authenticator holding one credential. */
function scriptedCredentials({ credentialId, userHandle }: { credentialId: string; userHandle: string | null }): void {
  const enc = new TextEncoder();
  const fromB64url = (s: string) => {
    const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/"));
    return Uint8Array.from(bin, (c) => c.charCodeAt(0)).buffer;
  };
  const toB64url = (buf: ArrayBuffer | ArrayBufferView) => {
    const bytes = buf instanceof ArrayBuffer ? new Uint8Array(buf) : new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength);
    return btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  };
  // Kept in sessionStorage so counts and a created credential survive the page's own navigations.
  const KEY = "__e2e_authenticator";
  const saved = JSON.parse(sessionStorage.getItem(KEY) ?? "null") as { create: number; get: number; current: string } | null;
  const calls = { create: saved?.create ?? 0, get: saved?.get ?? 0 };
  let current = saved?.current ?? credentialId;
  const save = () => sessionStorage.setItem(KEY, JSON.stringify({ ...calls, current }));
  const clientData = (type: string, challenge: BufferSource) =>
    enc.encode(JSON.stringify({ type, challenge: toB64url(challenge as ArrayBuffer), origin: location.origin, crossOrigin: false })).buffer;
  class FakePublicKeyCredential {
    static isConditionalMediationAvailable = async () => false;
    static isUserVerifyingPlatformAuthenticatorAvailable = async () => true;
  }
  const credential = (response: Record<string, unknown>) => ({
    id: current,
    rawId: fromB64url(current),
    type: "public-key",
    authenticatorAttachment: "platform",
    response,
    getClientExtensionResults: () => ({}),
  });
  const container = {
    create: async (opts: CredentialCreationOptions) => {
      calls.create++;
      current = toB64url(crypto.getRandomValues(new Uint8Array(16)));
      save();
      return credential({
        clientDataJSON: clientData("webauthn.create", opts.publicKey!.challenge),
        attestationObject: new Uint8Array([0xa0]).buffer,
        getTransports: () => ["internal"],
        getAuthenticatorData: () => new Uint8Array(37).buffer,
        getPublicKey: () => null,
        getPublicKeyAlgorithm: () => -7,
      });
    },
    get: async (opts: CredentialRequestOptions) => {
      calls.get++;
      save();
      return credential({
        clientDataJSON: clientData("webauthn.get", opts.publicKey!.challenge),
        authenticatorData: new Uint8Array(37).buffer,
        signature: new Uint8Array(64).buffer,
        userHandle: userHandle ? fromB64url(userHandle) : null,
      });
    },
  };
  Object.defineProperty(window, "PublicKeyCredential", { value: FakePublicKeyCredential, configurable: true });
  Object.defineProperty(navigator, "credentials", { value: container, configurable: true });
  Object.defineProperty(window, "__webauthnCalls", { get: () => ({ ...calls }) });
}

async function scriptedAuthenticator(page: Page, withCredential: boolean): Promise<Authenticator> {
  await page.addInitScript(scriptedCredentials, { credentialId: withCredential ? TEST_CREDENTIAL_ID : "", userHandle: withCredential ? TEST_USER_HANDLE : null });
  return { calls: () => page.evaluate(() => (window as unknown as { __webauthnCalls: { create: number; get: number } }).__webauthnCalls) };
}

export const test = base.extend<{ mock: MockClient; withCredential: boolean; authenticator: Authenticator; signedIn: boolean }>({
  mock: [
    async ({ request, baseURL }, use) => {
      const m = mockClient(request, baseURL!);
      await m.reset();
      await use(m);
    },
    { auto: true },
  ],
  withCredential: [true, { option: true }],
  authenticator: [
    async ({ context, page, browserName, withCredential }, use) => {
      await use(browserName === "chromium" ? await chromiumAuthenticator(context, page, withCredential) : await scriptedAuthenticator(page, withCredential));
    },
    { auto: true },
  ],
  signedIn: [false, { option: true }],
});

export { expect };

/** Opens the page signed in (a web session without a recent step-up unless asked). */
export async function openSignedIn(page: Page, mock: MockClient, path = "/", opts: { stepUp?: boolean } = {}): Promise<void> {
  await mock.signIn(page.context(), opts);
  await page.goto(path);
  // Full-screen routes (chat, editor) have a top bar and no tab bar; the sign-in screen has neither. The top bar is
  // inside the page's main landmark at every width, so it is no banner: a new screen's has a hook, an old one's a class.
  await expect(page.getByRole("navigation", { name: "Main" }).or(page.locator('[data-slot="screen-header"], .topbar')).first()).toBeVisible();
  await expect(page.getByRole("button", { name: "Sign in with passkey" })).toHaveCount(0);
}

/**
 * Leaves the app for an empty page on its origin, which the mock serves with the shell's headers (/__mock/blank): the
 * next goto then loads the app anew, where the same address again would only change its hash. Never about:blank: it
 * has another origin and no Cross-Origin-Opener-Policy, so WebKit moves each load of the app from it into another
 * process, and it sometimes cancels that load in a race that Playwright never reports: the goto then waits for "load"
 * until the test times out.
 */
export async function leaveApp(page: Page): Promise<void> {
  await page.goto("/__mock/blank");
}

/** What the page calls the device's own unlock in the tests' browsers: the iPhone's, the Android phone's, or a desktop's. */
export const UNLOCK = /(Face ID|your fingerprint or face|Touch ID|Windows Hello|your face, fingerprint or screen lock)/;

/** The button of the step-up sheet. */
export const CONFIRM = new RegExp(`^Confirm with ${UNLOCK.source}$`);

/** Confirms the step-up sheet with the passkey. */
export async function confirmStepUp(page: Page): Promise<void> {
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await expect(sheet).toBeVisible();
  await sheet.getByRole("button", { name: CONFIRM }).click();
  await expect(sheet).toBeHidden();
}
