import { useMemo } from "react";
import { D, type DeploymentStatus, type EnrollmentCodeResponse, type ServerAdd } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { addsApi } from "../api/routes.ts";
import { app, whenSignedOut } from "./app.ts";
import { hasList } from "./list.ts";
import type { Machine } from "./machines.ts";
import { optimistic } from "./optimistic.ts";
import { createStore, useStore } from "./store.ts";

// The new servers that are not there yet (contracts/auth.md §3.1): one that asks to come in, one that gets ready, one
// that stopped on its way. The hub lists them in its status. What this page has just answered holds at once, also while
// a status from before the answer is still on its way.

/** What this page said about an add: its server was let in, or the add is gone. */
type Told = Readonly<Record<string, "let_in" | "gone">>;
const told = createStore<{ byId: Told }>({ byId: {} });
whenSignedOut(() => told.set({ byId: {} }));

function tell(addId: string, what: Told[string]): () => void {
  told.set((s) => ({ byId: { ...s.byId, [addId]: what } }));
  return () => told.set((s) => ({ byId: Object.fromEntries(Object.entries(s.byId).filter(([id]) => id !== addId)) }));
}

const NONE: readonly ServerAdd[] = [];

/** The adds as this page shows them, the newest first. A hub from before has none, and one with a list of machines neither. */
export function addsOf(status: DeploymentStatus | null, said: Told = told.get().byId): readonly ServerAdd[] {
  const adds = status?.adds;
  if (hasList(status) || !Array.isArray(adds) || adds.length === 0) return NONE;
  return adds.flatMap((a) => (said[a.addId] === "gone" ? [] : said[a.addId] === "let_in" && a.state === "asks" ? [{ ...a, state: "waiting" as const, word: undefined }] : [a]));
}

export function useAdds(): readonly ServerAdd[] {
  const status = useStore(app, (s) => s.status);
  const said = useStore(told, (s) => s.byId);
  return useMemo(() => addsOf(status, said), [status, said]);
}

/** A server shows its word, and waits for the owner. */
export const asksOwner = (a: ServerAdd): boolean => a.state === "asks" && Boolean(a.word);
/** It stopped on its way. A line that no server has used and that has ended is nothing to say: the next one is a tap away. */
export const stoppedOnItsWay = (a: ServerAdd): boolean => a.state === "stopped" && a.name !== null;
/** A server is on its way in. */
export const getsReady = (a: ServerAdd): boolean => a.state === "waiting" && a.name !== null;
/** A line that waits to be pasted. */
export const unusedLine = (a: ServerAdd): boolean => a.state === "waiting" && a.name === null;

/** The add of a server that the hub has let in and not heard from yet: it gets ready, or stopped on its way. */
export const addOf = (m: Machine, adds: readonly ServerAdd[]): ServerAdd | undefined =>
  m.device !== null && m.since === null ? adds.find((a) => a.deviceId === m.device!.deviceId && (getsReady(a) || stoppedOnItsWay(a))) : undefined;

const ADD_WORDS: Record<ServerAdd["state"], string> = { waiting: "Getting ready", asks: "Waits for your answer", stopped: "Stopped before it was ready" };
/** What is said of its server until that is there, on every screen. A state of a newer hub reads as on its way. */
export const addWords = (a: ServerAdd): string => ADD_WORDS[a.state] ?? ADD_WORDS.waiting;

/** The hub takes so many servers and no more: when others came in meanwhile, one line says what helps. */
async function whileRoom<T>(run: Promise<T>): Promise<T> {
  try {
    return await run;
  } catch (e) {
    if (!isApiError(e, "invalid_state") || e.details.state !== "too_many") throw e;
    const { limit } = e.details;
    throw new Error(`Your hub has ${typeof limit === "number" ? limit : D.machinesMax} servers. Remove one first.`);
  }
}

/** The line for a server without SSH. The hub shows it this once, and it ends the line before it. Needs the unlock. */
export const createServerLine = (): Promise<EnrollmentCodeResponse> => whileRoom(addsApi.line());

/** "Yes, that is the word my server shows": needs the unlock, so the button waits for the hub. */
export async function letIn(a: ServerAdd): Promise<void> {
  await whileRoom(addsApi.answer(a.addId, true));
  tell(a.addId, "let_in");
}

/** "No": the question goes at once. True when the hub has turned the server away. */
export const turnAway = (a: ServerAdd): Promise<boolean> => optimistic(() => tell(a.addId, "gone"), () => addsApi.answer(a.addId, false), "Not answered.");

/** Takes the card of an add that stopped away. One that has gone by itself is what the owner wanted. */
export const takeAway = (a: ServerAdd): Promise<boolean> =>
  optimistic(
    () => tell(a.addId, "gone"),
    () =>
      addsApi.remove(a.addId).catch((e: unknown) => {
        if (!isApiError(e, "not_found")) throw e;
      }),
    "Not taken away.",
  );
