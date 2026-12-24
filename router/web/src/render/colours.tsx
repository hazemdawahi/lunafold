import { useSyncExternalStore, type ReactNode } from "react";
import { extOf, baseName } from "../files/paths.ts";
import { Escaped } from "./remoteText.tsx";

// Code with its colours. It shows at once in one colour and gets the others when its language is there: only colours
// change, nothing moves. What finds them is a download of its own (highlight.ts).

/** Keyword, string, number, name, type or tag, comment; `gone` is a removed line of a diff. */
export type Tone = "k" | "s" | "m" | "n" | "t" | "c" | "gone";

export interface Colour {
  from: number;
  to: number;
  tone: Tone;
}

type Finder = typeof import("./highlight.ts");

let finder: Finder | null = null;
let loading: Promise<Finder> | null = null;
let version = 0;
const watchers = new Set<() => void>();
const asked = new Set<string>();

function arrived(): void {
  version++;
  for (const fn of [...watchers]) fn();
}

/** Starts the download before the first code shows. */
export function preloadColours(): void {
  loading ??= import("./highlight.ts").then((m) => (finder = m));
  void loading.catch(() => (loading = null));
}

function ask(lang: string): void {
  if (asked.has(lang)) return;
  asked.add(lang);
  preloadColours();
  loading?.then((m) => m.ready(lang)).then(arrived, () => asked.delete(lang));
}

/** The colours found last, by language and text: a block that shows again is not read again. */
const found = new Map<string, readonly Colour[]>();
const FOUND_MAX = 160;
/** Longer code stays in one colour: reading it would hold the page up. */
const MAX_CHARS = 60_000;
const LIVE_MAX_LINES = 200;

const watch = (fn: () => void) => {
  watchers.add(fn);
  return () => void watchers.delete(fn);
};

/** The language of a file, by its name. */
export function languageOfPath(path: string): string {
  const name = baseName(path).toLowerCase();
  return extOf(name) || name;
}

/** While code is written its colours go to the end of the last whole line. */
export function useColours(text: string, lang: string | null, live = false): readonly Colour[] {
  useSyncExternalStore(watch, () => version);
  if (!lang || text.length > MAX_CHARS) return NONE;
  let read = text;
  if (live) {
    read = text.slice(0, text.lastIndexOf("\n") + 1);
    if (read === "" || read.split("\n").length > LIVE_MAX_LINES) return NONE;
  }
  if (!finder?.isReady(lang)) {
    ask(lang);
    return NONE;
  }
  const key = `${lang}\n${read}`;
  let colours = found.get(key);
  if (!colours) {
    try {
      colours = finder.coloursOf(read, lang);
    } catch {
      colours = NONE;
    }
    found.set(key, colours);
    if (found.size > FOUND_MAX) found.delete(found.keys().next().value!);
  }
  return colours;
}
const NONE: readonly Colour[] = [];

/** The first colour that ends after `at`: they stand in order, one after the other. */
function firstAfter(colours: readonly Colour[], at: number): number {
  let [low, high] = [0, colours.length];
  while (low < high) {
    const middle = (low + high) >> 1;
    if (colours[middle]!.to <= at) low = middle + 1;
    else high = middle;
  }
  return low;
}

/** Text in its colours. `from` is where it begins in what `colours` was found in: one line of a file. */
export function Coloured({ text, colours, from = 0 }: { text: string; colours: readonly Colour[]; from?: number }): ReactNode {
  if (colours.length === 0) return <Escaped text={text} />;
  const out: ReactNode[] = [];
  const end = from + text.length;
  let at = from;
  for (let i = firstAfter(colours, from); i < colours.length; i++) {
    const c = colours[i]!;
    if (c.from >= end) break;
    const start = Math.max(c.from, at);
    const stop = Math.min(c.to, end);
    if (start > at) out.push(<Escaped key={at} text={text.slice(at - from, start - from)} />);
    out.push(
      <span key={`${start}${c.tone}`} className={`hl-${c.tone}`}>
        <Escaped text={text.slice(start - from, stop - from)} />
      </span>,
    );
    at = stop;
  }
  if (at < end) out.push(<Escaped key={at} text={text.slice(at - from)} />);
  return out;
}
