import { ArrowDownToLine, Folder, HardDrive } from "lucide-react";
import type { DataLine } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { pathOf, type BigRow as BigRowData } from "../../files/bigRows.ts";
import { baseName } from "../../files/paths.ts";
import { formatStored } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { bring, forget, useWays, wasAsked } from "../../state/bigFiles.ts";
import { bringsTo, bringWords, comingWords, insideWords, notThereWords, placeWords, wayFrom, wayWords, whereWords } from "../../state/bigFileWords.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { useFocusKept } from "../focus.ts";
import { addCommand } from "../machines/connects.ts";
import { CommandLine } from "../more/CopyLine.tsx";
import { ActionButton } from "../kit.tsx";
import { BY, CHANGED, SIZE } from "../projects/columns.tsx";
import { QUIET, ROW_TEXT } from "../projects/look.ts";
import { href } from "../router.ts";
import { BigWords } from "../shared/BigWords.tsx";
import { entryIcon, QuietLine } from "./parts.tsx";
import { cn } from "@/lib/utils";

// A big file in Files: its row among the others, and its page, which says where it is and what comes. The hub does not
// hold it, so there is no download here (contracts/data-moves.md §7, §8).

/** What stands in the row of a big file, or of a folder of them; the row itself is FolderRows.tsx's. */
export function BigRowInside({ row, machines }: { row: BigRowData; machines: readonly Machine[] }) {
  const { line, folder } = row;
  const Icon = folder ? Folder : entryIcon({ kind: "file", path: row.path });
  const where = line && whereWords(line, machines);
  const size = line ? formatStored(line.size) : "";
  const quiet = cn(QUIET, "truncate group-aria-[current=true]:text-foreground/75");
  return (
    <>
      <Icon aria-hidden="true" strokeWidth={1.8} className={cn("size-5 shrink-0 self-center", folder ? "fill-accent text-foreground/85" : "text-muted-foreground")} />
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-baseline gap-2.5">
          <span data-slot="file-name" className={cn(ROW_TEXT, "min-w-0 truncate font-medium")}>
            <RemoteText text={baseName(pathOf(row))} />
          </span>
          {where ? (
            <span data-slot="big-where" className={cn(quiet, "hidden min-w-0 @2xl/page:block")}>
              <BigWords of={where} />
            </span>
          ) : null}
        </span>
        {line ? (
          <span data-slot="big-line" className={cn(quiet, "mt-px block @2xl/page:hidden")}>
            {size}
            {where ? <BigWords of={[", ", ...where]} /> : null}
          </span>
        ) : null}
      </span>
      <span className={cn(quiet, SIZE)}>{size}</span>
      <span className={cn(quiet, CHANGED)} />
      <span className={cn(quiet, BY)} />
    </>
  );
}

/** Where a row leads: a folder opens in Files, with its own line at the top; a file has its page. */
export const bigHref = (ns: string, row: BigRowData): string => href([row.folder ? "files" : "file", ns], { path: row.path });

/**
 * Where a big file is, what is coming, and the one button. A folder that is one line has the same at its top. `path` is
 * what was opened: a file inside such a folder has no line of its own.
 */
export function BigPlace({ ns, line, path = line.path }: { ns: string; line: DataLine; path?: string }) {
  const machines = useMachines();
  const part = useFocusKept<HTMLDivElement>();
  const place = placeWords(line, machines);
  const way = wayFrom(line, useWays(ns), machines);
  const to = bringsTo(line, machines, (id) => wasAsked(ns, line.path, id));
  const ask = async (m: Machine) => {
    try {
      await bring(ns, line.path, m.id);
    } catch (e) {
      throw isApiError(e, "not_found") ? new Error(notThereWords(m)) : e;
    }
  };
  return (
    <div ref={part} tabIndex={-1} role="group" aria-label="Where it is" data-slot="big-place" className="flex min-w-0 flex-col items-start gap-3 outline-none">
      {path !== line.path ? (
        <QuietLine icon={Folder}>
          <BigWords of={insideWords(line)} />
        </QuietLine>
      ) : null}
      {place ? (
        <QuietLine icon={HardDrive} data-slot="big-on">
          <BigWords of={place} />
        </QuietLine>
      ) : null}
      {line.coming.map((c) => {
        const words = comingWords(c, machines);
        return words ? (
          <QuietLine key={c.to} icon={ArrowDownToLine} data-slot="big-coming">
            <BigWords of={words} />
          </QuietLine>
        ) : null;
      })}
      {way ? <CommandLine label="Command" where={<BigWords of={wayWords(way)} />} text={addCommand()} className="w-full max-w-md" /> : null}
      {line.wasOn ? (
        <ActionButton variant="outline" className="mt-1" onClick={() => forget(ns, line.path)}>
          Take it off the list
        </ActionButton>
      ) : null}
      {to ? (
        <ActionButton key={to.id} variant="outline" className="mt-1 max-w-full" onClick={() => ask(to)}>
          <span className="truncate">
            <BigWords of={bringWords(to)} />
          </span>
        </ActionButton>
      ) : null}
    </div>
  );
}
