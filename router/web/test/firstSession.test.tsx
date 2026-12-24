// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setFetch } from "../src/api/http.ts";
import type { SessionDetail } from "../src/contract.ts";
import { app, openNewSession, signedOut } from "../src/state/app.ts";
import { firstSession, noteFirstPasskey } from "../src/state/firstSession.ts";
import { HomeScreen } from "../src/ui/home/HomeScreen.tsx";
import { FirstReply } from "../src/ui/sessions/FirstReply.tsx";
import { json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The first session of a workspace (state/firstSession.ts) and the link under its reply. e2e/home.spec.ts has it in a browser.

const MADE = 1_797_400_000_000;
const passkey = (passkeyId: string) => ({ passkeyId, name: "iPhone", createdAt: MADE });
/** Typed in a terminal on the computer, a minute after the passkey. */
const typed = (patch: Partial<SessionDetail> = {}): SessionDetail => session({ sessionId: "s1", state: "running", where: "laptop", registeredByDeviceId: LAPTOP, lastActivityAt: MADE + 60_000, ...patch });
const alone = (patch = {}) => status({ devices: [device({ presence: "online", ...patch })], machine: power({ provider: "none", state: "not_configured", deviceId: null }) });

let root: HTMLElement | null = null;
const show = (node: React.ReactNode) => {
  if (!root) document.body.appendChild((root = document.createElement("div")));
  render(node, root);
};
const settle = async () => {
  for (let i = 0; i < 12; i++) await flush();
};
const made = async (...ids: string[]) => {
  setFetch(async () => json(200, { passkeys: ids.map(passkey) }));
  await noteFirstPasskey();
};

beforeEach(() => {
  location.hash = "";
  sessionStorage.clear();
  app.set({ auth: "signed_in", status: alone(), sessions: {}, sessionsLoaded: true });
});
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  signedOut();
  app.set({ auth: "unknown" });
});

describe("which session is the first", () => {
  const first = (...list: SessionDetail[]) => firstSession({ sessions: byId(...list) }, [device(), serverDevice()], MADE);

  it("is the only one, typed on a computer, with something new in it", () => {
    expect(first(typed())).toBe("s1");
    expect(first()).toBeNull();
    expect(first(typed(), typed({ sessionId: "s2" }))).toBeNull();
    // An archived one was there before it.
    expect(first(typed(), typed({ sessionId: "s2", archived: true }))).toBeNull();
    // A computer brings its sessions of last week along.
    expect(first(typed({ lastActivityAt: MADE - 1 }))).toBeNull();
    // Started on a page, and one that a server registered.
    expect(first(typed({ registeredByDeviceId: undefined }))).toBeNull();
    expect(first(typed({ registeredByDeviceId: SERVER }))).toBeNull();
  });
});

describe("the first session", () => {
  const comes = async (...list: SessionDetail[]) => {
    app.set({ sessions: byId(...list) });
    await settle();
  };

  it("opens by itself, once", async () => {
    await made("a");
    show(<HomeScreen />);
    await comes(typed());
    expect(location.hash).toBe("#/s/s1");
    // Back on Home, and it goes: the next one is opened with a tap.
    location.hash = "";
    await comes();
    await comes(typed({ sessionId: "s2" }));
    expect(location.hash).toBe("");
  });

  it("stays closed on a page that made no passkey, or not the first one", async () => {
    show(<HomeScreen />);
    await comes(typed());
    expect(location.hash).toBe("");
    await comes();
    await made("a", "b");
    await comes(typed());
    expect(location.hash).toBe("");
  });

  it("stays closed where the hub did not say which passkeys there are", async () => {
    // An answer that is not asked for again: the pauses between tries are as long as chance has it.
    setFetch(async () => json(403, { error: { code: "forbidden", message: "no" } }));
    await noteFirstPasskey();
    show(<HomeScreen />);
    await comes(typed());
    expect(location.hash).toBe("");
  });

  it("stays closed while something else is open over Home, and later too", async () => {
    await made("a");
    show(<HomeScreen />);
    openNewSession();
    await comes(typed());
    app.set({ newSession: null });
    await comes(typed({ updatedAt: MADE + 90_000 }));
    expect(location.hash).toBe("");
  });

  it("stays closed when Home opens after it began", async () => {
    await made("a");
    app.set({ sessions: byId(typed()) });
    show(<HomeScreen />);
    await settle();
    expect(location.hash).toBe("");
  });

  it("is forgotten with the sign-out", async () => {
    await made("a");
    expect(sessionStorage.length).toBe(1);
    signedOut();
    expect(sessionStorage.length).toBe(0);
  });
});

describe("the link under the first reply", () => {
  const link = (connects: string[] | undefined, over: Partial<Parameters<typeof app.set>[0]> = {}) => {
    app.set({ status: { ...alone(), connects } as never, sessions: byId(typed({ state: "idle" })), ...over });
    show(<FirstReply />);
    return root!.querySelector("a")?.getAttribute("href") ?? null;
  };

  it("is there while the hub takes a server, has none, and this is the only session", () => {
    expect(link(["computer", "server"])).toBe("#/machines?connect=1");
    expect(root!.textContent).toBe("Add a server");
    expect(link(["computer"])).toBeNull();
    // An older hub says nothing about it.
    expect(link(undefined)).toBeNull();
    expect(link(["server"], { status: { ...status(), connects: ["server"] } as never })).toBeNull();
    expect(link(["server"], { sessions: byId(typed(), typed({ sessionId: "s2" })) })).toBeNull();
  });
});
