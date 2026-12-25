import { useEffect, useRef, useState } from "react";
import { ChevronLeft, ChevronRight, Folder, FolderCheck, FolderTree, Search } from "lucide-react";
import type { Entry } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { useKept } from "../../state/kept.ts";
import { projectAt, projectName, useProjects, type ProjectView } from "../../state/projects.ts";
import { placeName, type Place } from "../../state/start.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useSpaces } from "../hooks.ts";
import { Button } from "../kit.tsx";
import { SlowLine } from "../shared/Lines.tsx";
import { SMALL } from "../shared/Page.tsx";
import { PickWaiting } from "../shared/Pick.tsx";
import { PickRow } from "../shared/PickRow.tsx";
import { PickGroup, PickMore } from "../shared/PickParts.tsx";

// Where a new session works: a project with one tap, or any folder inside a linked one, picked from its folders and
// never typed. The list of projects is there at once; the folders are asked for one level at a time.

/** With more projects than this the list has a field to find one. */
const FIND_FROM = 8;
const PAGES_MAX = 10;

/** What a tool keeps for itself is no place to work in: `.git`, installed packages. */
const isInner = (e: Entry) => [".git", "node_modules"].includes(baseName(e.path));
/** A folder like `.github` is one to work in now and then: it comes after the others. */
const isDotted = (e: Entry) => baseName(e.path).startsWith(".");

async function foldersIn(ns: string, path: string): Promise<Entry[]> {
  const out: Entry[] = [];
  let cursor: string | null = null;
  for (let page = 0; page < PAGES_MAX; page++) {
    const p = await filesApi.entries(ns, path, cursor);
    out.push(...p.entries.filter((e) => e.kind === "dir" && !isInner(e)));
    cursor = p.nextCursor;
    if (!cursor) break;
  }
  return [...out.filter((e) => !isDotted(e)), ...out.filter(isDotted)];
}

const same = (a: Place | null, b: Place) => a !== null && a.spaceId === b.spaceId && a.cwd === b.cwd;
const placeOf = (p: ProjectView): Place => ({ spaceId: p.spaceId, cwd: p.root });

/** The projects, the last used first, and the way to every other folder. */
export function ProjectList({ place, onPick }: { place: Place | null; onPick: (p: Place) => void }) {
  const [inside, setInside] = useState<Place | null>(null);
  const [find, setFind] = useState("");
  const spaces = useSpaces();
  const all = useProjects().filter((p) => !p.missing);
  if (inside) return <Folders at={inside} place={place} onOpen={setInside} onPick={onPick} />;

  const words = find.trim().toLowerCase();
  const found = words ? all.filter((p) => `${projectName(p)} ${p.root}`.toLowerCase().includes(words)) : all;
  const rows = (list: readonly ProjectView[]) =>
    list.map((p) => (
      <PickRow
        key={p.id}
        slot="project-option"
        icon={Folder}
        title={<RemoteText text={projectName(p)} />}
        // Its folder, where the owner gave the project a name of its own, or where two have the same.
        note={p.root !== "" && p.root !== p.name ? <RemoteText className="block max-w-40 truncate" text={p.root} /> : null}
        current={same(place, placeOf(p))}
        onPick={() => onPick(placeOf(p))}
      />
    ));
  const bySpace = spaces.map((s) => ({ s, list: found.filter((p) => p.spaceId === s.spaceId) })).filter((g) => g.list.length > 0);
  const from = place ?? (all[0] ? placeOf(all[0]) : null);
  return (
    <>
      {all.length >= FIND_FROM ? (
        <label className="relative mx-1 mt-1 mb-1.5 flex items-center">
          <Search aria-hidden="true" className="pointer-events-none absolute left-3 size-4 text-muted-foreground" />
          <input
            type="text"
            value={find}
            aria-label="Find a project"
            placeholder="Find a project"
            autoCapitalize="off"
            autoCorrect="off"
            spellCheck={false}
            onChange={(e) => setFind(e.currentTarget.value)}
            className="h-11 w-full min-w-0 rounded-xl bg-muted pr-3 pl-9 type-row outline-none placeholder:text-muted-foreground focus-visible:ring-[3px] focus-visible:ring-ring/60 md:h-10"
          />
        </label>
      ) : null}
      {bySpace.length > 1 ? bySpace.map((g) => <PickGroup key={g.s.spaceId} title={<RemoteText text={g.s.name} />}>{rows(g.list)}</PickGroup>) : rows(found)}
      {found.length === 0 && words ? <p className="px-3 py-3 type-quiet text-muted-foreground">No project has that name.</p> : null}
      {from ? (
        <PickMore icon={FolderTree} after={ChevronRight} slot="other-folder" onClick={() => setInside({ spaceId: from.spaceId, cwd: projectAt(from.spaceId, from.cwd, all)?.root ?? "" })}>
          Another folder
        </PickMore>
      ) : null}
    </>
  );
}

/** One folder: work here, go into one of its own, or go up. */
function Folders({ at, place, onOpen, onPick }: { at: Place; place: Place | null; onOpen: (p: Place | null) => void; onPick: (p: Place) => void }) {
  const projects = useProjects();
  const { data, error, refreshing, reload } = useKept(`folders:${at.spaceId}:${at.cwd}`, () => foldersIn(at.spaceId, at.cwd));
  const up = at.cwd === "" ? null : { spaceId: at.spaceId, cwd: parentOf(at.cwd) };
  // The row that was tapped has gone with its folder: the arrows go on at the top of this one.
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => box.current?.querySelector<HTMLElement>("[data-pick-row]")?.focus({ preventScroll: true }), [at.spaceId, at.cwd]);
  return (
    <div ref={box} data-slot="folders" className="flex min-w-0 flex-col">
      <PickMore icon={ChevronLeft} slot="folder-up" onClick={() => onOpen(up)}>
        {up ? <RemoteText text={placeName(up, projects)} /> : "All projects"}
      </PickMore>
      <PickRow
        key={`here ${at.cwd}`}
        slot="folder-here"
        icon={FolderCheck}
        title={
          <>
            Work in <RemoteText text={placeName(at, projects)} />
          </>
        }
        current={same(place, at)}
        onPick={() => onPick(at)}
      />
      <div className="mx-3 my-1 h-px shrink-0 bg-border" />
      {data === null && error ? (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-3 px-3 py-2 type-quiet">
          <span className="min-w-0 flex-1 basis-40">{describeError(error)}</span>
          <Button variant="outline" size="sm" className={SMALL} onClick={reload}>
            Try again
          </Button>
        </div>
      ) : data === null ? (
        <>
          <SlowLine active={refreshing} onAgain={reload} className="py-1" />
          <PickWaiting rows={4} />
        </>
      ) : data.length === 0 ? (
        <p className="px-3 py-3 type-quiet text-muted-foreground">No folders in here.</p>
      ) : (
        data.map((e) => (
          <PickMore key={e.path} icon={Folder} after={ChevronRight} slot="folder-row" onClick={() => onOpen({ spaceId: at.spaceId, cwd: e.path })}>
            <RemoteText text={baseName(e.path)} />
          </PickMore>
        ))
      )}
    </div>
  );
}
