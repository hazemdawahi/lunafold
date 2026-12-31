import { D } from "../contract.ts";
import { ApiError, isApiError } from "../api/errors.ts";
import { backoffDelay } from "../lib/backoff.ts";
import { serverClock } from "../lib/clock.ts";
import { tapsDb, type Tap } from "../lib/tapsDb.ts";
import { idempotencyKey } from "../lib/ulid.ts";
import { app, whenSignedOut } from "./app.ts";

// A message or an answer that left the owner's finger arrives, once (files-api.md §10.8, D-687). It is kept in the browser
// until the hub has it, and is sent again by itself: when the connection is back, when the page comes to the front, when it
// leaves it, and in between with a growing wait. So a tunnel, a page that was closed and a phone that was locked lose
// nothing. A page that sends an entry has it for a moment, and no other page sends it then. The hub takes a repeat for what
// it is: a message by its key, an answer because the request is answered. Without the browser's database (a private window)
// all of it holds as long as the page does.

export type { Tap } from "../lib/tapsDb.ts";

/** This page among the others of the browser. */
const PAGE = idempotencyKey();

/** It was given up without a word: its time is over, or the owner has signed out. By name, see auth/stepUp.ts `isCancelled`. */
export class TapOver extends Error {
  constructor() {
    super("This tap is over");
    this.name = "TapOver";
  }
}

/** The entries that this page takes care of. */
const mine = new Set<string>();
/** Ends the waits between two tries. */
const waiting = new Set<() => void>();
/** How often the page has signed out: what was tapped before that is not sent after it. */
let outs = 0;

const ignore = () => undefined;
const change = (id: string, next: Parameters<typeof tapsDb.change>[1]): Promise<void> => tapsDb.change(id, next).catch(ignore);

/** Takes an entry out: it is over. */
export const forgetTap = (id: string): Promise<void> => change(id, () => undefined);
/** The photos of a message are at the hub. */
export const noteContent = (id: string, content: NonNullable<Tap["message"]>["content"]): Promise<void> => change(id, (t) => t && { ...t, message: { ...t.message!, content } });

/** Whether a request with this body still gets out when the page closes. */
export function outlives(body: unknown): boolean {
  return JSON.stringify(body).length < (document.hidden ? D.leaveSendMaxBytes : D.webTapSmallMaxBytes);
}

const mayPass = (e: unknown): e is ApiError => e instanceof ApiError && e.retryable && !e.is("upload_budget_exceeded", "platform_quota_exceeded");
/** Nobody knows whether the hub has it: there was no answer, or one that says nothing about it. */
const lost = (e: ApiError) => e.status === 0 || e.status >= 500 || e.code === "rate_limited";

/** Waits so long, or until `wake`: then it says true. */
function pause(ms: number): Promise<boolean> {
  return new Promise((resolve) => {
    const end = (woken = true) => {
      clearTimeout(timer);
      waiting.delete(end);
      resolve(woken);
    };
    const timer = setTimeout(() => end(false), ms);
    waiting.add(end);
  });
}

/** Takes the entry of the tap `at` for this page: 0. How long another page has it; null: it is settled, or a later tap has its place. */
export async function claim(id: string, at: number): Promise<number | null> {
  let left: number | null = 0;
  await change(id, (t) => {
    const now = Date.now();
    left = t?.at !== at ? null : t.by === PAGE ? 0 : Math.min(Math.max(0, t.until - now), D.webRequestTimeoutMs);
    return t && left === 0 ? { ...t, by: PAGE, until: now + D.webRequestTimeoutMs } : t;
  });
  return left;
}

/** While `work` goes on (a photo on its way, the owner at the unlock) the entry stays this page's. */
export async function holding<T>(id: string, at: number, work: Promise<T>): Promise<T> {
  const beat = setInterval(() => void claim(id, at), D.webRequestTimeoutMs / 3);
  try {
    return await work;
  } finally {
    clearInterval(beat);
  }
}

export interface Sending<T> {
  /** After so long it is not sent any more. */
  life: number;
  /** One try. `again`: the hub may have it already, so nothing may be asked of the owner. */
  call: (again: boolean) => Promise<T>;
  /** False for what no browser keeps: words that the owner typed into a question or a form. */
  kept?: boolean;
  /** It comes out of the browser's database: an earlier page may have sent it. */
  again?: boolean;
}

/** Sends a tap until the hub has it. Gives back the hub's answer, null when another page has seen to it, or throws why not. */
export async function sendTap<T>(tap: Omit<Tap, "owner" | "by" | "until">, { life, call, kept = true, again = false }: Sending<T>): Promise<T | null> {
  const { id, at } = tap;
  const began = outs;
  mine.add(id);
  let written = kept;
  let refused = 0;
  let waits = 0;
  let stays = false;
  // The first try waits for nothing: the entry is written beside it.
  if (kept && !again) {
    const entry: Tap = { ...tap, owner: app.get().me?.webSession.createdAt ?? null, by: PAGE, until: Date.now() + D.webRequestTimeoutMs };
    void tapsDb.change(id, () => entry).catch(() => (written = false));
  }
  try {
    for (let tries = 1; ; tries++) {
      if (written && (again || tries > 1)) {
        const left = await claim(id, at);
        if (left === null && outs === began) return null;
        if (left) {
          // It looks again soon: the other page may have sent it long before its time is over.
          await pause(Math.min(left, D.webTapWaitMinMs));
          continue;
        }
      }
      if (outs !== began || Date.now() - at >= life) throw new TapOver();
      try {
        const trying = call(again || tries > 1);
        return await (kept ? holding(id, at, trying) : trying);
      } catch (e) {
        // The hub's free day is used up: the page says so, and the next one asks again as long as the words are good.
        stays = tap.message !== undefined && isApiError(e, "platform_quota_exceeded");
        if (!mayPass(e) || (!lost(e) && ++refused >= D.webTapRefusedMax)) throw e;
        void change(id, (t) => (t?.by === PAGE ? { ...t, until: 0 } : t));
        const wait = Math.max(D.webTapWaitMinMs, e.retryAfterMs ?? backoffDelay(++waits));
        // The connection is back, and the first try can be a moment too early: the waits start over.
        if (await pause(Math.min(wait, Math.max(0, at + life - Date.now())))) waits = 0;
      }
    }
  } finally {
    mine.delete(id);
    if (kept) void change(id, (t) => (t?.at !== at ? t : stays ? { ...t, until: 0 } : undefined));
  }
}

/** Whether an entry belongs to the web session of today: only that one sends it. */
function ours(t: Tap): boolean {
  const began = app.get().me!.webSession.createdAt;
  return t.owner !== null ? t.owner === began : serverClock.now() - (Date.now() - t.at) >= began;
}

/** What an earlier page of this browser has left, and what another one could not send. */
async function takeUp(): Promise<void> {
  const left = (await tapsDb.all().catch((): Tap[] => [])).filter((t) => !mine.has(t.id));
  for (const t of left) {
    if (app.get().auth !== "signed_in" || !app.get().me || mine.has(t.id)) return;
    if (!ours(t)) void forgetTap(t.id);
    else if (t.answer) void import("./answers.ts").then((m) => m.takeUpAnswer(t));
    else if (t.message) void import("./outbox.ts").then((m) => m.takeUpMessage(t));
  }
}

/** This page has the entry, and does not send it: the words are for the owner. False: it has it already. */
export function holdTap(id: string): boolean {
  if (mine.has(id)) return false;
  mine.add(id);
  return true;
}
/** Another page has it after all. */
export const leaveTap = (id: string): void => void mine.delete(id);

/** The connection is back, or the page comes or goes: every wait ends now. */
function wake(): void {
  for (const end of [...waiting]) end();
}

export function lookAgain(): void {
  wake();
  if (app.get().auth === "signed_in") void takeUp();
}

whenSignedOut(() => {
  outs++;
  mine.clear();
  wake();
  void tapsDb.clear().catch(ignore);
});

/** Called once, when the page starts (main.tsx). */
export function installSending(): void {
  let was = app.get();
  app.subscribe((s) => {
    const back = (s.conn.kind === "open" && was.conn.kind !== "open") || (s.auth === "signed_in" && was.auth !== "signed_in");
    was = s;
    if (back) lookAgain();
  });
  // The page may be signed in before this download is there.
  if (was.auth === "signed_in") lookAgain();
  window.addEventListener("online", lookAgain);
  // One last try when it goes: what has a small body gets out even if the page is closed now.
  document.addEventListener("visibilitychange", () => (document.hidden ? wake() : lookAgain()));
  // The next page need not wait for one that is gone.
  window.addEventListener("pagehide", () => {
    for (const id of mine) void change(id, (t) => (t?.by === PAGE ? { ...t, until: 0 } : t));
  });
}
