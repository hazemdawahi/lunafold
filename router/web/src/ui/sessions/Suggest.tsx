import { useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { FileText, Folder, type LucideIcon } from "lucide-react";
import type { AcpAvailableCommand, Entry } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { baseName, isHiddenLitter } from "../../files/paths.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useKept } from "../../state/kept.ts";
import { mention } from "../../state/prompt.ts";
import type { Place } from "../../state/start.ts";
import type { Token } from "./token.ts";

// The list at a prompt while a word begins with "/" or "@" (useSuggest.tsx): the commands of the agent, or the files of
// the session's folder, one folder at a time. The focus stays in the text: the arrows go through the list, Enter takes
// one, Escape puts it away.

export interface SuggestProps {
  token: Token;
  id: string;
  commands: readonly AcpAvailableCommand[];
  place: Place | null;
  /** The keys that the text gives to the list first; true when the list took one. */
  keys: RefObject<((e: KeyboardEvent) => boolean) | null>;
  onActive: (id: string | null) => void;
  /** `more`: the word goes on (a folder was opened). */
  onPick: (words: string, more: boolean) => void;
  onAway: () => void;
}

interface Row {
  key: string;
  icon: LucideIcon | null;
  name: string;
  note: string | null;
  words: string;
  more: boolean;
}

/** So many rows; who does not see the one he means types another letter. */
const ROWS = 40;

/** What begins with the letters first, then what has them anywhere. */
function matching<T>(all: readonly T[], letters: string, nameOf: (x: T) => string): T[] {
  const wanted = letters.toLowerCase();
  if (!wanted) return all.slice(0, ROWS);
  const starts: T[] = [];
  const has: T[] = [];
  for (const x of all) {
    const at = nameOf(x).toLowerCase().indexOf(wanted);
    if (at === 0) starts.push(x);
    else if (at > 0) has.push(x);
  }
  return [...starts, ...has].slice(0, ROWS);
}

function List({ rows, line, token, id, keys, onActive, onPick, onAway }: SuggestProps & { rows: Row[]; /** Said instead of rows. */ line: string | null }) {
  const [at, setAt] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  const on = Math.min(at, Math.max(0, rows.length - 1));
  // Other letters, another list: it begins at its top.
  useEffect(() => setAt(0), [token.letters, token.sign]);
  useEffect(() => onActive(rows.length > 0 ? `${id}-${on}` : null), [id, on, rows.length, onActive]);
  useEffect(() => () => onActive(null), [onActive]);
  useLayoutEffect(() => {
    // In braces: a browser may give back a promise for a scroll, which is no way to clean up.
    list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [on]);
  const pick = (r: Row) => onPick(r.words, r.more);
  keys.current = (e) => {
    if (e.key === "Escape") {
      onAway();
      return true;
    }
    if (rows.length === 0) return false;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      setAt((on + (e.key === "ArrowDown" ? 1 : rows.length - 1)) % rows.length);
      return true;
    }
    if ((e.key === "Enter" && !e.shiftKey && !e.metaKey && !e.ctrlKey) || e.key === "Tab") {
      pick(rows[on]!);
      return true;
    }
    return false;
  };
  useEffect(() => () => void (keys.current = null), [keys]);
  if (rows.length === 0 && line === null) return null;
  // Nothing to choose from is no list: a sentence, which a screen reader says.
  if (rows.length === 0) {
    return (
      <div id={id} role="status" data-slot="suggest" className="suggest">
        <p className="suggest-line">{line}</p>
      </div>
    );
  }
  return (
    <div ref={list} id={id} role="listbox" aria-label={token.sign === "/" ? "Commands" : "Files"} data-slot="suggest" className="suggest">
      {rows.map((r, i) => (
        <div
          key={r.key}
          id={`${id}-${i}`}
          role="option"
          aria-selected={i === on}
          // The text keeps the focus, and a phone its keyboard.
          onMouseDown={(e) => e.preventDefault()}
          onMouseMove={() => i !== on && setAt(i)}
          onClick={() => pick(r)}
        >
          {r.icon ? <r.icon aria-hidden="true" strokeWidth={1.8} /> : null}
          <span className="font-medium">
            <RemoteText text={r.name} />
          </span>
          {r.note ? (
            <span className="suggest-note">
              <RemoteText text={r.note} />
            </span>
          ) : null}
        </div>
      ))}
    </div>
  );
}

function Commands(props: SuggestProps) {
  const { commands, token } = props;
  const rows = useMemo(
    () => matching(commands, token.letters, (c) => c.name).map((c): Row => ({ key: c.name, icon: null, name: `/${c.name}`, note: c.description || null, words: `/${c.name} `, more: false })),
    [commands, token.letters],
  );
  return <List {...props} rows={rows} line={commands.length === 0 ? "The agent names its commands once it runs." : token.letters.includes(" ") ? null : "No command has that name."} />;
}

/** A name that the folder has not is looked for in so many of its own folders. */
const BELOW = 12;
/** From so many letters on: one alone is in every folder. */
const BELOW_LETTERS = 2;

const shows = (e: Entry, letters: string) => !isHiddenLitter(baseName(e.path)) && (letters.startsWith(".") || !baseName(e.path).startsWith("."));

function Files(props: SuggestProps) {
  const { token, place } = props;
  const { spaceId, cwd } = place!;
  const cut = token.letters.lastIndexOf("/") + 1;
  const [dir, letters] = [token.letters.slice(0, cut), token.letters.slice(cut)];
  const path = [cwd, dir.replace(/\/+$/, "")].filter(Boolean).join("/");
  const page = useKept(`suggest:${spaceId}:${path}`, () => filesApi.entries(spaceId, path));
  const all = useMemo(() => (page.data?.entries ?? []).filter((e) => shows(e, letters)).sort((a, b) => Number(b.kind === "dir") - Number(a.kind === "dir") || a.path.localeCompare(b.path)), [page.data, letters]);
  const here = useMemo(() => matching(all, letters, (e) => baseName(e.path)), [all, letters]);
  const folders = all.filter((e) => e.kind === "dir").slice(0, BELOW);
  const looks = page.data !== null && here.length === 0 && letters.length >= BELOW_LETTERS && folders.length > 0;
  const below = useKept(`suggest-below:${spaceId}:${path}`, async () => (await Promise.all(folders.map((f) => filesApi.entries(spaceId, f.path).then((p) => p.entries, () => [])))).flat(), looks);
  const rows = useMemo(
    () =>
      (looks ? matching((below.data ?? []).filter((e) => shows(e, letters)), letters, (e) => baseName(e.path)) : here).map((e): Row => {
        const name = baseName(e.path);
        const folder = e.kind === "dir";
        // From the folder the word names: one that was found further down says where.
        const from = path === "" ? e.path : e.path.slice(path.length + 1);
        // A folder's name goes on as a path, and the list with it.
        return { key: e.path, icon: folder ? Folder : FileText, name: folder ? `${name}/` : name, note: from === name ? null : `in ${from.slice(0, -name.length - 1)}`, words: folder ? `@${dir}${from}/` : `${mention(dir + from)} `, more: folder };
      }),
    [looks, below.data, here, letters, dir, path],
  );
  const missing = page.data ? (looks && below.refreshing && !below.data ? null : letters ? "No file has that name here or one folder down." : "This folder is empty.") : page.error ? "The files are out of reach right now." : null;
  return <List {...props} rows={rows} line={missing} />;
}

export function Suggest(props: SuggestProps) {
  if (props.token.sign === "/") return <Commands {...props} />;
  return props.place ? <Files {...props} /> : null;
}
