import { generateKeyPairSync } from "node:crypto";
import { test as base, expect, type APIRequestContext, type BrowserContext, type Locator, type Page } from "@playwright/test";
import type { Ending } from "./mock/agents.ts";
import type { BigFilesSaid } from "./mock/bigFiles.ts";
import type { DashboardScene } from "./mock/dashboard.ts";
import type { Scene } from "./mock/home.ts";
import type { JobsSaid } from "./mock/jobs.ts";
import { TEST_CREDENTIAL_ID, TEST_USER_HANDLE } from "./mock/ids.ts";
import type { Moment } from "./mock/picture.ts";
import type { PushState } from "./mock/push.ts";
import type { GivenValues, valuesSaid } from "./mock/values.ts";
import type { JobView, KeepAnswer, MachinePower } from "../src/contract.ts";

// Shared fixtures: a mock-router client, a signed-in page and a WebAuthn authenticator.
// Chromium gets a real virtual authenticator (CDP WebAuthn domain); WebKit has none that Playwright can drive, so it gets a
// scripted navigator.credentials that answers with the challenge and origin the mock router checks.

export interface MockClient {
  /** What the test says of itself (the option below): whether this is the page with sessions of our own. */
  readonly ourSessions: boolean;
  /** `ourSessions`: whether the hub runs sessions of its own; without it, what the test says of itself (the option below). */
  reset(opts?: { fresh?: boolean; ourSessions?: boolean }): Promise<void>;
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
  /** Changes the first device of a kind ("laptop", "machine"), as its own reports would, and tells the open pages. */
  patchDevice(kind: string, patch: Record<string, unknown>): Promise<void>;
  /** Changes what the hub says of its server's power, and tells the open pages: `{state: "failed"}` is one that did not start. */
  patchMachine(patch: Record<string, unknown>): Promise<void>;
  /** What a newer hub says that it can take on: `["computer"]`. */
  connects(kinds: string[]): Promise<void>;
  /** A new computer asks to join and shows a number, 482 where none is given (mock/joins.ts); gives the request's id. */
  join(asks?: { name?: string; os?: string; via?: "account" | "line"; number?: string; ttlMs?: number; agoMs?: number; lineUsedTwice?: boolean; sealKey?: string }): Promise<string>;
  /** That computer goes on: it checks the number (after a wrong one it shows `number`), or says hello. */
  joinStep(step: "check" | "hello", requestId: string, number?: string): Promise<{ state: string; typed: string | null; deviceId: string | null }>;
  /** What a new server and the computer that adds it do, away from the page (mock/adds.ts `newServer`): "none" is a hub without one. */
  server(does: "none" | "asks" | "ssh" | "in" | "stopped" | "ended" | "hello", more?: Record<string, unknown>): Promise<void>;
  /** What the hub says of its storage from now on, null for an older hub that says nothing, with settings that go with it; tells the open pages. */
  storage(storage: Record<string, unknown> | null, settings?: Record<string, unknown>): Promise<void>;
  /** The server is one that the owner stops and starts (mock/power.ts), and goes on to this step; `null` for an older hub. `id`: another one than the first. */
  power(patch: Partial<MachinePower> | null, id?: string): Promise<void>;
  /** Where the big files are and what comes, from now on (mock/bigFiles.ts); `{older: true}` for a hub that knows none. */
  bigFiles(said: BigFilesSaid): Promise<void>;
  /** The commands that run on the machines from now on, what they printed, and which machines are there (mock/jobs.ts). */
  jobs(said: JobsSaid): Promise<JobView[]>;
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
  /** The hub knows this credential of the browser as the owner's passkey. */
  passkey(id: string): Promise<void>;
  /** D-344: a folder of the first space whose own files can run commands: a new session there waits for trust. */
  folderCommands(cwd: string, card: { groups: unknown[]; changes: unknown[]; values?: unknown } | null): Promise<void>;
  /** The files with values that the hub knows from now on, the yeses that were given before this test, and the owner's computers (mock/values.ts). */
  values(given: Omit<GivenValues, "files"> & { files?: unknown[] }): Promise<void>;
  /** The owner's keys that the hub has, and what the page sealed for a computer. */
  valuesSaid(): Promise<ReturnType<typeof valuesSaid>>;
  /**
   * A whole workspace in place of the seed (mock/home.ts, ids `SCENE`): "busy" has something of every kind that needs
   * the owner, three projects, two computers and two servers; in "quiet" nothing needs him; "first" has no session. "setup" is
   * the minute in which setup ends: one computer that has not said hello, no server, no session.
   */
  home(scene?: Scene): Promise<void>;
  /** A whole workspace without a session, for the first screen without sessions (mock/dashboard.ts): "well" has nothing wrong. */
  dashboard(scene?: DashboardScene): Promise<void>;
  /** Somebody has used the open setup code. */
  useCode(): Promise<void>;
  /** What another hub would say in its status, and null for a field that it does not have. */
  status(patch: Record<string, unknown>): Promise<void>;
  /** The owner asks something in a terminal on his computer, now or `at` that time: the session's id. */
  terminal(sessionId?: string, at?: number): Promise<string>;
  /**
   * The sample workspace of the public pictures (mock/picture.ts, ids `PICTURE`): three machines, each at work with an agent of its
   * own. Without sessions of our own it has the same machines and projects.
   */
  picture(moment?: Moment): Promise<void>;
  /** A second agent is signed in on the machines that are there, and can start sessions; `false` takes it away. */
  agents(second?: boolean): Promise<void>;
  /** A hub that knows other agents (mock/agents.ts): the owner has added these, and they are ready on every machine that is on. */
  addedAgents(kinds: string[]): Promise<void>;
  /** What the first machine of a kind says of an agent from now on, such as `{ state: "sign_in" }`; null: nothing any more. */
  agentOn(device: "laptop" | "machine", kind: string, patch: Record<string, unknown> | null): Promise<void>;
  /** How a change of a session's agent ends from now on: the new one answers, fails with this code, or holds on starting. */
  agentChanges(how: Ending): Promise<void>;
  /** A newer hub, whose agents say which models they have: a new session names the one the owner picks (mock/start.ts). */
  models(on?: boolean): Promise<void>;
  /** No machine takes a new session from now on, for this reason of the hub's, or for none; `false` ends that. */
  holdStarts(reason?: string | null | false): Promise<void>;
  /** A machine takes a new session from now on and cannot make it: it says why, and the hub keeps that until the owner has closed it. */
  failStarts(why?: string | false): Promise<void>;
  /** From now on the record of a reply comes this long after its end, and so after the next message when one waits. */
  lateRecords(ms: number): Promise<void>;
  /** The machine of a new session begins with its first prompt this late: until then the hub has it in the queue. */
  lateFirst(ms: number): Promise<void>;
  /** As after a pause: the machine of a session at rest starts its agent for the next prompt, and that takes this long. The hub calls it a move. */
  startsAgain(ms: number): Promise<void>;
  /** The hub has these projects from now on, or one for each top folder in which a session ran (mock/projects.ts). */
  projects(projects?: Array<Record<string, unknown> & { root: string }>): Promise<void>;
  /** What a computer answers from now on when a page asks it to keep a project; "silent": nothing. Without it: done, and the hub had it. */
  keepSays(says?: KeepAnswer | "silent"): Promise<void>;
  /** The first computer has finished a click on this project: the hub closes it now. */
  closes(root: string): Promise<void>;
  /** One warning of each code, or of these codes (mock/warnings.ts); `[]` takes them all away. */
  warnings(codes?: string[]): Promise<void>;
  /** Every answer comes `ms` later, or only those of a method and a path; 0 makes the hub fast again. */
  delay(ms: number, only?: { method?: string; path?: string }): Promise<void>;
  /** Nothing reaches the hub, and its socket is gone, until it is turned off again. */
  offline(on: boolean): Promise<void>;
  /** The hub takes the next requests of this method and path (`*` at its end for the start of one), and its answers never arrive. */
  lose(l: { method: string; path: string; times?: number }): Promise<void>;
  /** Adds a session of so many records, in turns with steps, diffs, code and pictures, and gives its id. */
  long(events: number): Promise<string>;
  /** A reply in live pieces, then its record, then the end of the turn. */
  stream(sessionId: string, text: string, everyMs?: number): Promise<void>;
}

function mockClient(request: APIRequestContext, baseURL: string, ourSessions: boolean): MockClient {
  const post = async (path: string, data: unknown = {}) => {
    const res = await request.post(`${baseURL}/__mock/${path}`, { data });
    expect(res.ok(), `mock ${path}`).toBeTruthy();
    return res.json() as Promise<unknown>;
  };
  const get = async (path: string) => (await request.get(`${baseURL}/__mock/${path}`)).json() as Promise<unknown>;
  return {
    ourSessions,
    reset: async (opts = {}) => void (await post("reset", { ourSessions, ...opts })),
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
    patchMachine: async (patch) => void (await post("machine", patch)),
    connects: async (kinds) => void (await post("connects", { kinds })),
    join: async (asks = {}) => ((await post("join", asks)) as { requestId: string }).requestId,
    joinStep: (step, requestId, number) => post(`join-${step}`, { requestId, number }) as ReturnType<MockClient["joinStep"]>,
    server: async (does, more = {}) => void (await post("server", { does, ...more })),
    storage: async (storage, settings = {}) => void (await post("storage", { storage, settings })),
    power: async (power, id) => void (await post("power", { power, id })),
    bigFiles: async (said) => void (await post("big-files", said)),
    jobs: (said) => post("jobs", said) as Promise<JobView[]>,
    push: (patch = {}) => post("push", patch) as Promise<PushState>,
    demo: async () => void (await post("demo")),
    forgetSession: async (sessionId) => void (await post("forget-session", { sessionId })),
    staleStepUp: async () => void (await post("stale-step-up")),
    ownerYes: async (refusedBy) => void (await post("owner-yes", { refusedBy })),
    olderPasskey: async (name) => void (await post("older-passkey", { name })),
    passkey: async (id) => void (await post("passkey", { id })),
    folderCommands: async (cwd, card) => void (await post("folder-commands", { cwd, card })),
    values: async (given) => void (await post("values", given)),
    valuesSaid: () => get("values") as ReturnType<MockClient["valuesSaid"]>,
    home: async (scene = "busy") => void (await post("home", { scene })),
    dashboard: async (scene = "well") => void (await post("dashboard", { scene })),
    useCode: async () => void (await post("use-code")),
    status: async (patch) => void (await post("status", patch)),
    terminal: async (sessionId, at) => ((await post("terminal", { sessionId, at })) as { sessionId: string }).sessionId,
    picture: async (moment = "work") => void (await post("picture", { moment, ourSessions })),
    agents: async (second = true) => void (await post("agents", { second })),
    addedAgents: async (kinds) => void (await post("added-agents", { kinds })),
    agentOn: async (device, kind, patch) => void (await post("agent-on", { device, kind, patch })),
    agentChanges: async (how) => void (await post("agent-changes", { how })),
    models: async (on = true) => void (await post("models", { on })),
    holdStarts: async (reason = null) => void (await post("hold-starts", reason === false ? { on: false } : { reason })),
    failStarts: async (why = "npm is missing") => void (await post("fail-starts", { why })),
    lateRecords: async (ms) => void (await post("late-records", { ms })),
    lateFirst: async (ms) => void (await post("late-first", { ms })),
    startsAgain: async (ms) => void (await post("starts-again", { ms })),
    projects: async (projects) => void (await post("projects", projects ? { projects } : {})),
    keepSays: async (says) => void (await post("keep-says", { says })),
    closes: async (root) => void (await post("closes", { root })),
    warnings: async (codes) => void (await post("warnings", codes ? { codes } : {})),
    delay: async (ms, only = {}) => void (await post("delay", { ms, ...only })),
    offline: async (on) => void (await post("offline", { on })),
    lose: async (l) => void (await post("lose", l)),
    long: async (events) => ((await post("long", { events })) as { sessionId: string }).sessionId,
    stream: async (sessionId, text, everyMs) => void (await post("stream", { sessionId, text, ...(everyMs ? { everyMs } : {}) })),
  };
}

export interface Authenticator {
  /** Number of create/get calls the page made. */
  calls(): Promise<{ create: number; get: number }>;
}

const b64 = (s: string) => Buffer.from(s, "base64url").toString("base64");

async function chromiumAuthenticator(context: BrowserContext, page: Page, withCredential: boolean, prf: boolean): Promise<Authenticator> {
  const cdp = await context.newCDPSession(page);
  await cdp.send("WebAuthn.enable", { enableUI: false });
  const { authenticatorId } = await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: { protocol: "ctap2", transport: "internal", hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true, ...(prf ? { ctap2Version: "ctap2_1", hasPrf: true } : {}) },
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
function scriptedCredentials({ credentialId, userHandle, prf }: { credentialId: string; userHandle: string | null; prf: boolean }): void {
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
  /** What a passkey with `prf` gives: the same for the same question, as long as this browser context has the storage. */
  const prfResults = async (opts: CredentialRequestOptions): Promise<object> => {
    const first = (opts.publicKey as { extensions?: { prf?: { eval?: { first?: BufferSource } } } }).extensions?.prf?.eval?.first;
    if (!prf || !first) return {};
    const secret = sessionStorage.getItem("__e2e_prf") ?? toB64url(crypto.getRandomValues(new Uint8Array(32)));
    sessionStorage.setItem("__e2e_prf", secret);
    const key = await crypto.subtle.importKey("raw", fromB64url(secret), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
    return { prf: { results: { first: await crypto.subtle.sign("HMAC", key, first) } } };
  };
  const credential = (response: Record<string, unknown>, extensions: object = {}) => ({
    id: current,
    rawId: fromB64url(current),
    type: "public-key",
    authenticatorAttachment: "platform",
    response,
    getClientExtensionResults: () => extensions,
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
      }, await prfResults(opts));
    },
  };
  Object.defineProperty(window, "PublicKeyCredential", { value: FakePublicKeyCredential, configurable: true });
  Object.defineProperty(navigator, "credentials", { value: container, configurable: true });
  Object.defineProperty(window, "__webauthnCalls", { get: () => ({ ...calls }) });
}

/** For a page of a test's own context: it answers a passkey's question at once. Call it before the page opens. */
export async function scriptedAuthenticator(page: Page, withCredential = true, prf = false): Promise<Authenticator> {
  await page.addInitScript(scriptedCredentials, { credentialId: withCredential ? TEST_CREDENTIAL_ID : "", userHandle: withCredential ? TEST_USER_HANDLE : null, prf });
  return { calls: () => page.evaluate(() => (window as unknown as { __webauthnCalls: { create: number; get: number } }).__webauthnCalls) };
}

/** Runs in the page before its scripts, once for each browser: what a visit before this one kept (state/app.ts OUR_SESSIONS_KEY). */
function rememberSessions(): void {
  try {
    if (localStorage.getItem("e2e.sessions") !== null) return;
    localStorage.setItem("e2e.sessions", "said");
    localStorage.setItem("lunafold.sessions", "on");
  } catch {
    // A page without storage (about:blank).
  }
}

export const test = base.extend<{ mock: MockClient; ourSessions: boolean; withCredential: boolean; prf: boolean; authenticator: Authenticator; signedIn: boolean }>({
  // WebKit sometimes cancels the first load of a page, the one that leaves about:blank (leaveApp below), and nothing is ever
  // asked for. That load is begun once more. One that anything answered is the test's own matter.
  page: async ({ page, browserName }, use) => {
    if (browserName === "webkit") {
      const goto = page.goto.bind(page);
      page.goto = async (url, options) => {
        if (page.url() !== "about:blank") return goto(url, options);
        let answered = false;
        page.once("response", () => (answered = true));
        try {
          return await goto(url, { timeout: 10_000, ...options });
        } catch (e) {
          if (answered || page.url() !== "about:blank") throw e;
          return goto(url, options);
        }
      };
    }
    await use(page);
  },
  // The page with sessions of our own (`agentSessions` of the hub's status) is the other side of the page. A file or a group of
  // tests that is about them says `test.use({ ourSessions: true })`: the hub has them, and the browser knows it from last time.
  ourSessions: [false, { option: true }],
  mock: [
    async ({ request, baseURL, context, ourSessions }, use) => {
      const m = mockClient(request, baseURL!, ourSessions);
      await m.reset();
      if (ourSessions) await context.addInitScript(rememberSessions);
      await use(m);
    },
    { auto: true },
  ],
  withCredential: [true, { option: true }],
  /** The passkey gives `prf` (contracts/values.md §11). */
  prf: [false, { option: true }],
  authenticator: [
    async ({ context, page, browserName, withCredential, prf }, use) => {
      await use(browserName === "chromium" ? await chromiumAuthenticator(context, page, withCredential, prf) : await scriptedAuthenticator(page, withCredential, prf));
    },
    { auto: true },
  ],
  signedIn: [false, { option: true }],
});

export { expect };

/** The first screen of the side that the test is on, once it has its rows: Home, or the page without sessions of our own. */
export const firstScreen = (page: Page, mock: MockClient): Locator =>
  page.locator(mock.ourSessions ? '[data-slot="home-recent"]' : '[data-slot="workspace-screen"] [data-slot="project-row"]').first();

/**
 * From the first screen to Projects or Machines with a tap: the tabs or the sidebar have it, and without sessions of our own
 * a heading, once the lists are there. They take the place of the shapes of a first visit, and a tap in that moment is lost.
 */
export const toPlace = (page: Page, mock: MockClient, name: "Projects" | "Machines"): Locator => {
  const lists = page.locator('[data-slot="workspace-screen"]').filter({ hasNot: page.locator('[aria-busy="true"]') });
  const place = mock.ourSessions ? page.getByRole("navigation", { name: "Main", exact: true }) : lists.getByRole("region", { name, exact: true });
  return place.getByRole("link", { name, exact: true });
};

/** Cases that hold on both sides of the page, each once without and once with sessions of our own. */
export function onBothSides(cases: () => void): void {
  cases();
  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });
    cases();
  });
}

/** The hub's own name for a machine. */
export async function idOf(page: Page, name: string): Promise<string> {
  const { devices } = (await (await page.request.get("/v1/status")).json()) as { devices: Array<{ deviceId: string; name: string }> };
  return devices.find((d) => d.name === name)!.deviceId;
}

/** Opens the page signed in (a web session without a recent step-up unless asked). */
export async function openSignedIn(page: Page, mock: MockClient, path = "/", opts: { stepUp?: boolean } = {}): Promise<void> {
  await mock.signIn(page.context(), opts);
  await page.goto(path);
  // The page with sessions of our own has its tabs or its side list, and every other screen a top bar; the sign-in screen has
  // neither.
  await expect(page.getByRole("navigation", { name: "Main" }).or(page.locator('[data-slot="screen-header"]')).first()).toBeVisible();
  await expect(signInButton(page)).toHaveCount(0);
}

/** The one button of the sign-in screen, which names the unlock of the device: "Sign in with Face ID". */
export const signInButton = (page: Page): Locator => page.getByRole("button", { name: /^Sign in with ./ });

/** Signs this browser out on Settings: one question, and it holds at once. */
export async function signOut(page: Page): Promise<void> {
  await page.getByRole("button", { name: "Sign out" }).click();
  await page.getByRole("alertdialog", { name: "Sign out?" }).getByRole("button", { name: "Sign out" }).click();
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

/** What the page calls the unlock of the device it runs on: Face ID on the iPhone, Windows Hello on the laptop. */
export async function unlockOf(page: Page): Promise<string> {
  const ua = await page.evaluate(() => navigator.userAgent);
  return /iPhone/.test(ua) ? "Face ID" : /Android/.test(ua) ? "your fingerprint or face" : /Macintosh/.test(ua) ? "Touch ID" : "Windows Hello";
}

/** Confirms the sheet that asks for the device's unlock, by the name the device has for it. */
export async function confirmStepUp(page: Page): Promise<void> {
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await expect(sheet).toBeVisible();
  await sheet.getByRole("button", { name: `Confirm with ${await unlockOf(page)}`, exact: true }).click();
  await expect(sheet).toBeHidden();
}

/**
 * Lets the owner unlock whichever way the page asks: a button that runs the device's prompt by itself needs nothing
 * more (the test's authenticator says yes at once); a browser that wants a tap of its own shows the sheet.
 */
export async function unlock(page: Page, tap: () => Promise<void>): Promise<void> {
  const verified = page.waitForResponse((r) => new URL(r.url()).pathname === "/v1/auth/login/verify" && r.ok());
  await tap();
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await Promise.race([verified, sheet.waitFor({ state: "visible" }).then(() => confirmStepUp(page))]);
  await verified;
}

const watchesShifts = new WeakSet<Page>();

/**
 * How far what the page shows has jumped while `run` went on, as Chromium measures it (the sum of its `layout-shift`
 * entries, without those of a tap): 0 when everything stood where it was. Null where the browser cannot say. `run`
 * loads the page anew: the sum is the one of its last load.
 */
export async function shiftOf(page: Page, run: () => Promise<void>): Promise<{ sum: number; what: string[] } | null> {
  if (!watchesShifts.has(page)) await watchShifts(page);
  watchesShifts.add(page);
  await run();
  const shifts = await page.evaluate(() => (window as unknown as { __shifts?: Array<{ value: number; what: string[] }> }).__shifts ?? null);
  return shifts && { sum: shifts.reduce((n, s) => n + s.value, 0), what: shifts.flatMap((s) => s.what.map((w) => `${s.value.toFixed(3)} ${w}`)) };
}

async function watchShifts(page: Page): Promise<void> {
  await page.addInitScript(() => {
    if (!PerformanceObserver.supportedEntryTypes.includes("layout-shift")) return;
    const shifts: Array<{ value: number; what: string[] }> = [];
    Object.defineProperty(window, "__shifts", { value: shifts });
    interface Shift extends PerformanceEntry {
      value: number;
      hadRecentInput: boolean;
      sources: Array<{ node: Node | null; previousRect: DOMRectReadOnly; currentRect: DOMRectReadOnly }>;
    }
    const nameOf = (n: Node | null) => {
      const el = n instanceof Element ? n : (n?.parentElement ?? null);
      return el ? `${el.closest("[data-slot]")?.getAttribute("data-slot") ?? el.tagName.toLowerCase()} "${(el.textContent ?? "").trim().slice(0, 30)}"` : "gone";
    };
    new PerformanceObserver((list) => {
      for (const e of list.getEntries() as Shift[]) {
        if (e.hadRecentInput) continue;
        shifts.push({ value: e.value, what: e.sources.map((s) => `${nameOf(s.node)} ${Math.round(s.previousRect.y)} to ${Math.round(s.currentRect.y)}`) });
      }
    }).observe({ type: "layout-shift", buffered: true });
  });
}
