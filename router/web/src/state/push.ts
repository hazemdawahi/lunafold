import type { PushAddress, PushStatus, PushTestResult } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { pushApi } from "../api/routes.ts";
import type { PageScreen } from "../api/viewer.ts";
import { serverClock } from "../lib/clock.ts";
import { HOME, OPEN_PATH } from "../sw/notification.ts";
import { parseHash } from "../ui/router.ts";
import { docModeFor } from "../ui/shell/layout.ts";
import { createStore } from "./store.ts";

// Push notifications of this browser (push.md §4, §6, §8): whether it rings, its address in the router, what rang while
// the page was in the back, and what the page shows and when it was touched.

/** Whether this browser rings, or what is missing. */
export type Here =
  | "on"
  /** One tap is missing. */
  | "off"
  /** The owner or the system said no. */
  | "blocked"
  /** A tab on an iPhone or iPad: only the app on the Home Screen can ring. */
  | "home_screen"
  | "unsupported";

export interface PushState {
  /** Null until the first look. */
  here: Here | null;
  /** The router's last answer, and why there is no newer one. */
  status: PushStatus | null;
  error: unknown;
  /** This browser's address in `status`. */
  pushId: string | null;
  /** The card "This iPhone does not ring yet" was closed. */
  cardClosed: boolean;
}

// What the browser keeps. ADDRESS: the id of its address, "" while it was asked for and has none, no entry while it is
// off. LEFT: when the page went to the back and where it was. CARD: the card was closed.
const ADDRESS = "lunafold.push";
const LEFT = "lunafold.push.left";
const CARD = "lunafold.push.card";

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function write(key: string, value: string | null): void {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // private mode
  }
}

export const push = createStore<PushState>({ here: null, status: null, error: null, pushId: null, cardClosed: read(CARD) !== null });

/** The service worker, once it runs: main.tsx registers it, in the built app only. */
let worker: ServiceWorkerRegistration | undefined;

/** The phone or tablet the page runs on, as its owner calls it; null on a computer. */
export function handheld(): "iPhone" | "iPad" | "phone" | "tablet" | null {
  const ua = navigator.userAgent;
  if (/\biP(hone|od)\b/.test(ua)) return "iPhone";
  // An iPad says it is a Mac, and no Mac has a touch screen.
  if (/\biPad\b/.test(ua) || (/\bMacintosh\b/.test(ua) && navigator.maxTouchPoints > 1)) return "iPad";
  return /\bAndroid\b/.test(ua) ? (/\bMobile\b/.test(ua) ? "phone" : "tablet") : null;
}

/** Whether the page runs as an app of its own: from the Home Screen, or installed. */
export function installed(): boolean {
  return matchMedia("(display-mode: standalone)").matches || (navigator as { standalone?: boolean }).standalone === true;
}

/** What this browser could do; "off" also while it is on. */
function able(): Here {
  if (!("serviceWorker" in navigator && "PushManager" in window && "Notification" in window)) {
    return handheld()?.startsWith("iP") && !installed() ? "home_screen" : "unsupported";
  }
  return Notification.permission === "denied" ? "blocked" : "off";
}

/** A key as the hub writes it, base64url. The passkey library has the same, but the whole of it would come with the start-up. */
const keyText = (key: ArrayBuffer): string =>
  btoa(String.fromCharCode(...new Uint8Array(key)))
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=/g, "");

const subscribe = (publicKey: string) => worker!.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: publicKey });

/** Gives the router this browser's address, in place of the one it had: from then on it rings. */
async function send(sub: PushSubscription): Promise<void> {
  const old = read(ADDRESS);
  const { endpoint, keys } = sub.toJSON();
  const mine: PushAddress = await pushApi.add({ endpoint: endpoint!, keys: { p256dh: keys!.p256dh!, auth: keys!.auth! } });
  write(ADDRESS, mine.pushId);
  push.set((s) => ({ here: "on", pushId: mine.pushId, status: s.status && { ...s.status, addresses: [...s.status.addresses.filter((a) => a.pushId !== mine.pushId), mine] } }));
  if (old && old !== mine.pushId && push.get().status?.addresses.some((a) => a.pushId === old)) await remove(old).catch(() => undefined);
}

/** A browser that is on sends its address again, or a new one where the old one cannot ring; false when it is off. */
async function sendAgain({ publicKey, addresses }: PushStatus): Promise<boolean> {
  const id = read(ADDRESS);
  if (!worker || able() !== "off" || Notification.permission !== "granted") return false;
  let sub = await worker.pushManager.getSubscription();
  if (!sub && id === null) return false;
  const known = addresses.find((a) => a.pushId === id);
  const key = sub?.options.applicationServerKey;
  // Made with another key, refused by the push service, or gone from the router's list.
  if (sub && ((key && keyText(key) !== publicKey) || (id && (!known || known.refused)))) {
    await sub.unsubscribe();
    sub = null;
  }
  await send(sub ?? (await subscribe(publicKey)));
  return true;
}

let looking: Promise<void> | null = null;

/**
 * At every opening and return to the front (push.md §8): clears the notifications this browser shows, and sends this
 * browser's address again. The app on an iPhone's Home Screen also goes to what rang meanwhile.
 */
export function look(): Promise<void> {
  return (looking ??= lookNow().finally(() => (looking = null)));
}

async function lookNow(): Promise<void> {
  try {
    // A page opened in the back looks when it comes to the front.
    if (document.visibilityState === "hidden") return;
    worker ??= await navigator.serviceWorker?.getRegistration();
    for (const n of (await worker?.getNotifications()) ?? []) n.close();
    const status = await pushApi.status();
    const id = read(ADDRESS) || null;
    push.set({ status, error: null, pushId: id });
    showWhatRang(status);
    // "Remove" in another browser: this one turns itself off, where it would else take its address for one that died.
    if (id && status.removed.includes(id)) return await off();
    if (!(await sendAgain(status))) push.set({ here: able(), pushId: null });
  } catch (error) {
    // Whether an able browser is on, only the router's answer says.
    const here = able();
    push.set((s) => ({ error, here: here === "off" ? s.here : here }));
  }
}

/**
 * Turns it on, from the tap itself: Safari asks for the permission only when nothing was awaited before. False without
 * a yes; one that comes later still counts (installPush).
 */
export async function turnOn(): Promise<boolean> {
  const { status } = push.get();
  if (!worker?.active || !status) throw new Error("Not ready yet. Try again in a moment.");
  if (read(ADDRESS) === null) write(ADDRESS, "");
  let sub: PushSubscription;
  try {
    sub = await subscribe(status.publicKey);
  } catch {
    push.set({ here: able() });
    if (Notification.permission !== "granted") return false;
    throw new Error("This browser did not reach its push service. Try again in a moment.");
  }
  // A look that began before would not find this address in its list, and make another.
  await looking;
  await send(sub);
  return true;
}

export async function turnOff(): Promise<void> {
  await looking;
  await off();
}

/** The browser's own part: its subscription ends, and it forgets its id. */
async function unsubscribe(): Promise<void> {
  worker ??= await navigator.serviceWorker?.getRegistration();
  await (await worker?.pushManager.getSubscription())?.unsubscribe();
  write(ADDRESS, null);
  push.set({ here: able(), pushId: null });
}

/** "Turn off" here, or "Remove" in another browser. */
async function off(): Promise<void> {
  const id = read(ADDRESS);
  await unsubscribe();
  // Who turns it off needs no card that asks to turn it on.
  closeCard();
  if (id) await remove(id);
}

/**
 * "Sign out" ends the subscription first (push.md §8): the router deletes the address with the sign-in, but not for a
 * sign-in that has expired, and not when the request does not arrive.
 */
export const signOutPush = (): Promise<void> => unsubscribe().catch(() => undefined);

/**
 * Takes an address off the router's list. With `off` for another browser: the router keeps its id until that browser
 * has turned itself off (push.md §6).
 */
export async function remove(pushId: string, off = false): Promise<void> {
  await pushApi.remove(pushId, off).catch((e: unknown) => {
    if (!isApiError(e, "not_found")) throw e;
  });
  push.set((s) => ({ status: s.status && { ...s.status, addresses: s.status.addresses.filter((a) => a.pushId !== pushId) } }));
}

/** One of the two switches, which hold for every browser. */
export async function setSwitch(which: "waits" | "finished", on: boolean): Promise<void> {
  const was = push.get().status!;
  push.set({ status: { ...was, [which]: on } });
  try {
    push.set({ status: await pushApi.update({ [which]: on }) });
  } catch (e) {
    push.set({ status: was });
    throw e;
  }
}

const testNow = (pushId: string): Promise<PushTestResult> =>
  pushApi.test(pushId).then(
    (r) => r.result,
    (e: unknown): PushTestResult => {
      // The router has no such address any more.
      if (isApiError(e, "not_found")) return "gone";
      throw e;
    },
  );

/** Sends a test push to this browser. An address that did not work is replaced by a new one, and that gets the test. */
export async function sendTest(): Promise<PushTestResult> {
  const result = await testNow(push.get().pushId!);
  if (result !== "gone" && result !== "refused") return result;
  await look();
  // None when another browser turned this one off meanwhile.
  const { pushId } = push.get();
  return pushId ? testNow(pushId) : result;
}

/** Whether the first screen says that this phone does not ring yet (push.md §8): from the first ring on, until it rings or its card was closed. */
export function offersToRing({ here, status, cardClosed }: PushState): boolean {
  const device = handheld();
  if (!device || !status?.last || cardClosed || !here || here === "on" || here === "unsupported") return false;
  // The owner turned both switches off: nothing rings anywhere, and that is what he asked for.
  if (!status.waits && !status.finished) return false;
  // A tab beside the app on the Home Screen, which rings.
  return !(here === "home_screen" && status.addresses.some((a) => a.userAgent.includes(device)));
}

export function closeCard(): void {
  write(CARD, "closed");
  push.set({ cardClosed: true });
}

// What rang while the page was in the back.

/** The fields of the page that something was typed in. */
const typedIn = new Set<HTMLInputElement>();

function noteTyping(e: Event): void {
  for (const el of typedIn) if (!el.isConnected) typedIn.delete(el);
  const field = e.target as HTMLInputElement;
  if (field.type !== "checkbox") typedIn.add(field);
}

/** Whether one of them still has its text; the editor's is not in a `value`. */
const typing = () => [...typedIn].some((el) => el.isConnected && (el.value ?? el.textContent ?? "").trim() !== "");

/** The page that is open, as a ring names it in `open` (push.md §7); null where no ring leads. */
function ringPath(): string | null {
  const { parts } = parseHash(location.hash);
  if (parts.length === 0) return HOME;
  // A new server asks in the sheet of Machines, whose address has it. No ring names another page there.
  if (parts[0] === "machines") return `/${location.hash}`;
  return parts[0] === "s" && parts[1] ? `${HOME}s/${encodeURIComponent(parts[1])}` : null;
}

/**
 * In the app on an iPhone's or iPad's Home Screen that rings: goes to what rang since the page went to the back, once.
 * There a tap on a notification can bring the app to the front on its old page (D-368). Not where a tap or a link has
 * just led somewhere else, not from a page with a ring of its own, which the tap can have meant, and not while
 * something is typed. Everywhere else a tap finds its page, and the page never moves by itself.
 */
function showWhatRang({ last, open }: PushStatus): void {
  const left = read(LEFT);
  write(LEFT, null);
  if (!push.get().pushId || !handheld()?.startsWith("iP") || !installed()) return;
  if (!left || !last?.path || location.pathname !== "/") return;
  const { at, hash } = JSON.parse(left) as { at: number; hash: string };
  const same = ["", "#/", hash].includes(location.hash);
  const meant = ringPath();
  if (last.at > at && same && !(meant && open.includes(meant)) && !typing()) location.assign(last.path);
}

// The page tells the router what it shows and when it was touched.

let touchedAt = Date.now();

export function screenNow(): PageScreen {
  const { parts, query } = parseHash(location.hash);
  // On a phone an open document covers the chat.
  const covered = query.has("doc") && docModeFor(window.innerWidth) === "cover";
  return { sessionId: parts[0] === "s" && parts[1] && !covered ? parts[1] : null, visible: document.visibilityState === "visible", touchedAt };
}

/** The page's listeners, once at its start. `tell` is called when `screenNow()` may have changed. */
export function installPush(tell: () => void): void {
  const listen = { capture: true, passive: true };
  const touched = () => {
    touchedAt = Date.now();
    tell();
  };
  // Not a scroll: a chat scrolls by itself while text arrives.
  for (const type of ["pointerdown", "keydown", "wheel"]) document.addEventListener(type, touched, listen);
  window.addEventListener("hashchange", tell);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") return touched();
    // The first time counts until the page has looked again.
    if (read(LEFT) === null) write(LEFT, JSON.stringify({ at: serverClock.now(), hash: location.hash }));
    tell();
  });
  document.addEventListener("input", noteTyping, listen);
  void navigator.serviceWorker?.ready.then((r) => (worker = r));
  // A tap on a notification that the service worker showed (sw/sw.ts).
  navigator.serviceWorker?.addEventListener("message", (e: MessageEvent<{ type?: unknown; path?: unknown } | null>) => {
    if (e.data?.type !== OPEN_PATH) return;
    write(LEFT, null);
    location.assign(String(e.data.path));
  });
  // A yes that came after the browser's own question had closed.
  navigator.permissions?.query({ name: "notifications" }).then(
    (p) => (p.onchange = () => void look()),
    () => undefined,
  );
}
