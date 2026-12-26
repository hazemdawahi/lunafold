import { useEffect } from "react";
import type { DataLine, DataView } from "../contract.ts";
import { bigFilesApi } from "../api/bigFiles.ts";
import { isApiError } from "../api/errors.ts";
import { app, bigFilesChanged, retainTopic, whenSignedOut } from "./app.ts";
import { createStore, useStore } from "./store.ts";

// Where the big files of each linked folder are and what is on its way (contracts/data-moves.md §7). A screen that shows
// some of it watches its folder: the hub says when there is something new (`data.view_changed`), and the page asks again.

/** The hub's answer; null where it knows no big files, being an older one, or did not say; undefined until it has answered. */
export type BigFiles = DataView | null | undefined;

const views = createStore<{ by: Readonly<Record<string, DataView | null>> }>({ by: {} });
const put = (ns: string, view: DataView | null) => views.set((s) => ({ by: { ...s.by, [ns]: view } }));

/** The folders that a screen shows now, by how many of them do. */
const watched = new Map<string, number>();
/** The question that is on its way for a folder, and whether something new came since. */
const asking = new Map<string, { again: boolean }>();
/** Something new came while nobody looked at the page. */
const later = new Set<string>();
/** What the owner has asked for on this page, as `<space>\n<path>\n<device>`: it is not offered again. */
let asked: ReadonlySet<string> = new Set();
const keyOf = (ns: string, path: string, deviceId: string) => `${ns}\n${path}\n${deviceId}`;

async function ask(ns: string): Promise<void> {
  const before = asking.get(ns);
  if (before) return void (before.again = true);
  if (document.visibilityState === "hidden" && ns in views.get().by) return void later.add(ns);
  const mine = { again: false };
  asking.set(ns, mine);
  let view: DataView | null;
  try {
    const said = await bigFilesApi.view(ns);
    view = Array.isArray(said?.lines) ? said : null;
  } catch (e) {
    view = isApiError(e, "not_found", "not_supported") ? null : (views.get().by[ns] ?? null);
  }
  // Signed out meanwhile: it is nobody's answer any more.
  if (asking.get(ns) !== mine) return;
  asking.delete(ns);
  put(ns, view);
  if (mine.again && watched.has(ns)) void ask(ns);
}

const askAll = () => {
  for (const ns of watched.keys()) void ask(ns);
};

let stop: (() => void) | null = null;
/** One ear for all folders, while any is watched. */
function listen(): () => void {
  let open = app.get().conn.kind === "open";
  const offs = [
    bigFilesChanged.on((ns) => {
      if (watched.has(ns)) void ask(ns);
    }),
    // What changed before the connection was there, or while it was gone, was told to nobody.
    app.subscribe((s) => {
      const now = s.conn.kind === "open";
      if (now && !open) askAll();
      open = now;
    }),
  ];
  const seen = () => {
    if (document.visibilityState === "hidden") return;
    for (const ns of later) if (watched.has(ns)) void ask(ns);
    later.clear();
  };
  document.addEventListener("visibilitychange", seen);
  return () => {
    for (const off of offs) off();
    document.removeEventListener("visibilitychange", seen);
  };
}

function watch(ns: string): () => void {
  const release = retainTopic(`files:${ns}`);
  const n = watched.get(ns) ?? 0;
  watched.set(ns, n + 1);
  stop ??= listen();
  if (n === 0) void ask(ns);
  return () => {
    release();
    const left = watched.get(ns)! - 1;
    if (left > 0) return void watched.set(ns, left);
    watched.delete(ns);
    if (watched.size > 0) return;
    stop?.();
    stop = null;
  };
}

/** The big files of a linked folder, kept fresh while the component shows; null for no folder. */
export function useBigFiles(ns: string | null): BigFiles {
  useEffect(() => (ns ? watch(ns) : undefined), [ns]);
  const by = useStore(views, (s) => s.by);
  return ns ? by[ns] : null;
}

/** The servers that have a way, as the answer says that the screen around it keeps fresh. */
export const useWays = (ns: string): DataView["ways"] => useStore(views, (s) => s.by[ns]?.ways);

export const wasAsked = (ns: string, path: string, deviceId: string): boolean => asked.has(keyOf(ns, path, deviceId));

/** Asks for a file, or a folder of them, on a machine. What the hub says of it then shows at once. */
export async function bring(ns: string, path: string, deviceId: string): Promise<void> {
  const line = await bigFilesApi.bring({ spaceId: ns, path, deviceId });
  asked = new Set(asked).add(keyOf(ns, path, deviceId));
  const view = views.get().by[ns];
  if (view) put(ns, { ...view, lines: withLine(view.lines, line) });
  // An answer that was on its way may be older than this one.
  const open = asking.get(ns);
  if (open) open.again = true;
}

/** Takes away the line of a file that no machine has any more. */
export async function forget(ns: string, path: string): Promise<void> {
  await bigFilesApi.forget({ spaceId: ns, path });
  const view = views.get().by[ns];
  if (view) put(ns, { ...view, lines: view.lines.filter((l) => l.path !== path) });
  const open = asking.get(ns);
  if (open) open.again = true;
}

const withLine = (lines: readonly DataLine[], line: DataLine): DataLine[] => (lines.some((l) => l.path === line.path) ? lines.map((l) => (l.path === line.path ? line : l)) : [line, ...lines]);

whenSignedOut(() => {
  asking.clear();
  later.clear();
  asked = new Set();
  views.set({ by: {} });
});
