import { base64URLStringToBuffer } from "@simplewebauthn/browser";
import address from "../../../../contracts/examples/push/AddPushAddressRequest.json";
import statusExample from "../../../../contracts/examples/push/PushStatus.first.json";
import type { AddPushAddressRequest, PushAddress, PushStatus, PushTestResult } from "../../src/contract.ts";
import { setFetch, setSleep } from "../../src/api/http.ts";
import { apiError, json } from "./fakeRouter.ts";

// A browser with the Push API and a router with the routes of push.md §7, for the page's side of notifications.

export const KEY = statusExample.publicKey;
/** The key of a router that was recovered. */
export const OTHER_KEY = address.keys.p256dh;
const NAMES = { [KEY]: "key", [OTHER_KEY]: "other key" };

interface SubscribeOptions {
  userVisibleOnly: boolean;
  applicationServerKey: string;
}

const registration = {
  active: {} as object | null,
  getNotifications: async () => Array.from({ length: browser.shown }, () => ({ close: () => void (browser.closed++, browser.shown--) })),
  pushManager: { getSubscription: async () => browser.subscription, subscribe },
};

/** The browser. There is one, as in a page, and each test resets it. */
export const browser = {
  permission: "default" as NotificationPermission,
  /** What the owner answers when the browser asks. */
  answer: "granted" as NotificationPermission,
  /** Its push service cannot be reached. */
  serviceDown: false,
  subscription: null as object | null,
  /** The endpoints it made, and what the page called. */
  made: 0,
  calls: [] as string[],
  /** Notifications on the screen, and how many the page closed. */
  shown: 0,
  closed: 0,
  registration,
  /** `navigator.serviceWorker`: a test sends the page a worker's message with `dispatchEvent`. */
  serviceWorker: Object.assign(new EventTarget(), { getRegistration: async () => registration, ready: Promise.resolve(registration) }),

  /** A fresh browser in the page. Without the interfaces it is a tab on an iPhone. */
  reset(interfaces = true): void {
    Object.assign(browser, { permission: "default", answer: "granted", serviceDown: false, subscription: null, made: 0, calls: [], shown: 0, closed: 0 });
    browser.registration.active = {};
    Object.defineProperty(navigator, "serviceWorker", { configurable: true, value: browser.serviceWorker });
    const page = window as unknown as Record<string, unknown>;
    delete page.PushManager;
    delete page.Notification;
    if (!interfaces) return;
    page.PushManager = class {};
    page.Notification = class {
      static get permission() {
        return browser.permission;
      }
    };
  },
};

async function subscribe({ userVisibleOnly, applicationServerKey }: SubscribeOptions): Promise<object> {
  browser.calls.push(`subscribe ${NAMES[applicationServerKey]}${userVisibleOnly ? "" : ", not visible"}`);
  if (browser.permission === "default") browser.permission = browser.answer;
  if (browser.permission !== "granted") throw new DOMException("permission denied", "NotAllowedError");
  if (browser.serviceDown) throw new DOMException("push service error", "AbortError");
  const endpoint = `https://web.push.apple.com/${++browser.made}`;
  return (browser.subscription = {
    endpoint,
    options: { userVisibleOnly, applicationServerKey: base64URLStringToBuffer(applicationServerKey) },
    toJSON: () => ({ endpoint, expirationTime: null, keys: address.keys }),
    unsubscribe: async () => {
      browser.calls.push("unsubscribe");
      browser.subscription = null;
      return true;
    },
  });
}

/** The router: it keeps the addresses by their endpoint and writes down each request. */
export class PushRouter {
  status: PushStatus = structuredClone(statusExample);
  /** How the next test pushes end, one after the other; every one after them is sent. */
  tests: PushTestResult[] = [];
  /** Every request fails. */
  down = false;
  /** What `GET /v1/push` answers waits for this, with what the router knew before. */
  slow: Promise<void> | null = null;
  readonly requests: Array<{ call: string; body: unknown }> = [];
  private readonly ids = new Map<string, string>();

  install(): this {
    setFetch(async (input, init) => {
      const { pathname, search } = new URL(input, "https://hub.test");
      const answer = this.handle(init.method ?? "GET", pathname, search, init.body ? JSON.parse(String(init.body)) : undefined);
      if (init.method === "GET") await this.slow;
      return answer;
    });
    setSleep(async () => undefined);
    return this;
  }

  calls(): string[] {
    return this.requests.map((r) => r.call);
  }

  listed(): string[] {
    return this.status.addresses.map((a) => a.pushId);
  }

  /** Puts a browser on the list. */
  add(pushId: string, over: Partial<PushAddress> = {}): PushAddress {
    const a = { pushId, userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/145.0.0.0 Safari/537.36", seenAt: 1_797_431_405_000, ...over };
    this.status.addresses = [...this.status.addresses.filter((x) => x.pushId !== pushId), a];
    return a;
  }

  private handle(method: string, path: string, search: string, body: unknown): Response {
    this.requests.push({ call: `${method} ${path.replace("/v1/push", "") || "/"}${search}`, body });
    if (this.down) return apiError(503, "unavailable");
    const drop = (id: string) => (this.status.addresses = this.status.addresses.filter((a) => a.pushId !== id));
    switch (`${method} ${path}`) {
      case "PATCH /v1/push":
        Object.assign(this.status, body);
        return json(200, this.status);
      case "GET /v1/push":
        return json(200, this.status);
      case "POST /v1/push/addresses": {
        const { endpoint } = body as AddPushAddressRequest;
        if (!this.ids.has(endpoint)) this.ids.set(endpoint, `psh_mine${this.ids.size + 1}`);
        return json(200, this.add(this.ids.get(endpoint)!));
      }
      case "POST /v1/push/test": {
        const mine = this.status.addresses.find((a) => a.pushId === (body as { pushId: string }).pushId);
        if (!mine) return apiError(404, "not_found");
        const result = this.tests.shift() ?? "sent";
        if (result === "gone") drop(mine.pushId);
        if (result === "refused") mine.refused = true;
        return json(200, { result });
      }
    }
    // `off=1` turns another browser off: its id waits in `removed` until that browser deletes it (push.md §6).
    const [id, off] = [path.split("/").pop()!, search === "?off=1"];
    const known = this.listed().includes(id) || (!off && this.status.removed.includes(id));
    if (method !== "DELETE" || !known) return apiError(404, "not_found");
    drop(id);
    this.status.removed = [...this.status.removed.filter((x) => x !== id), ...(off ? [id] : [])];
    return new Response(null, { status: 204 });
  }
}
