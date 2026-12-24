import { memo, useContext, useMemo, useState, type ReactNode } from "react";
import { Coloured, languageOfPath, useColours, type Colour } from "../../render/colours.tsx";
import { LinkResolver } from "../../render/Markdown.tsx";
import { RemoteText } from "../../render/remoteText.tsx";
import { baseName } from "../../files/paths.ts";
import type { DiffRow } from "../../state/diff.ts";
import { diffOfPiece, type DiffPiece } from "../../state/steps.ts";
import { Changed, SIGN } from "../shared/Changed.tsx";
import { useDisplay } from "./content.tsx";

// A change to a file (state/diff.ts): as wide as the column, so that its lines have room; they wrap where they do not
// fit, and nothing scrolls sideways.

/** So many rows show at once; the rest of a long change is one button away. */
const ROWS = 40;

/**
 * A file that a step names, a link to itself where the page can open it. `words`: its path as it reads here; a long one
 * gives up its folders and keeps its name.
 */
export function FileName({ path, words }: { path: string; words?: string }) {
  const show = useDisplay();
  const to = useContext(LinkResolver)?.(path) ?? null;
  const shown = words ?? show(path);
  const name = baseName(shown);
  const inside =
    words === undefined ? (
      <RemoteText text={name} />
    ) : (
      <>
        {name.length < words.length ? <RemoteText className="file-folder" text={words.slice(0, -name.length)} /> : null}
        <RemoteText className="file-own" text={name} />
      </>
    );
  return to ? (
    <a href={to} title={shown} aria-label={`Open ${shown}`} data-path={words === undefined ? undefined : ""}>
      {inside}
    </a>
  ) : (
    <span title={shown} data-path={words === undefined ? undefined : ""}>
      {inside}
    </span>
  );
}

export function Sums({ added, removed }: { added: number; removed: number }) {
  return (
    <span className="diff-sums">
      {added > 0 ? <ins aria-label={`${added} added`}>+{added}</ins> : null}
      {removed > 0 ? <del aria-label={`${removed} removed`}>−{removed}</del> : null}
    </span>
  );
}

/** The place of each line in a text: colours are found in the whole of it. */
const startsOf = (text: string): number[] => {
  const starts = [0];
  for (let i = text.indexOf("\n"); i >= 0; i = text.indexOf("\n", i + 1)) starts.push(i + 1);
  return starts;
};

/** The words of a line that went, set apart from the ones that stay. */
function marked(row: DiffRow, colours: readonly Colour[], from: number): ReactNode {
  if (!row.marks) return <Coloured text={row.text} colours={colours} from={from} />;
  const out: ReactNode[] = [];
  let at = 0;
  const part = (to: number) => <Coloured text={row.text.slice(at, to)} colours={colours} from={from + at} />;
  for (const [start, end] of row.marks) {
    if (start > at) out.push(<span key={at}>{part(start)}</span>);
    at = start;
    out.push(<mark key={`m${start}`}>{part(end)}</mark>);
    at = end;
  }
  if (at < row.text.length) out.push(<span key={at}>{part(row.text.length)}</span>);
  return out;
}

const sumsOf = (rows: readonly DiffRow[]) => ({ rows, added: rows.filter((r) => r.kind === "added").length, removed: rows.filter((r) => r.kind === "removed").length });

/**
 * `words`: the path over it, where its line has said the name already. `asked`: it stands in a request (PermissionCard.tsx),
 * with every line that stays too. There its path is never cut, and the card has the button for the rest.
 */
export const DiffView = memo(function DiffView({ piece, words, asked }: { piece: DiffPiece; words?: string; asked?: { rows: readonly DiffRow[]; max: number } }) {
  const { path, oldText, newText } = piece;
  const { rows, added, removed } = asked ? sumsOf(asked.rows) : diffOfPiece(piece);
  const [open, setOpen] = useState(false);
  const lang = languageOfPath(path);
  const was = useColours(oldText ?? "", lang);
  const now = useColours(newText, lang);
  const [wasAt, nowAt] = useMemo(() => [startsOf(oldText ?? ""), startsOf(newText)], [oldText, newText]);
  const folded = !asked && !open && rows.length > ROWS + 4;
  const shown = asked ? rows.slice(0, asked.max) : folded ? rows.slice(0, ROWS) : rows;
  const last = rows.reduce((n, r) => Math.max(n, r.line ?? 0), 0);
  // Lines that have a number have their sign beside it; without one the sign stands in its place.
  const numbered = last > 0;
  return (
    <figure data-slot="diff" data-asked={asked ? "" : undefined} className="diff">
      <figcaption className="diff-name">
        <FileName path={path} words={words} />
        <Sums added={added} removed={removed} />
      </figcaption>
      <div className="diff-rows" data-numbered={numbered || undefined} style={{ "--numbers": `${Math.max(3, String(last).length + 1)}ch` } as React.CSSProperties}>
        {shown.map((row, i) =>
          row.kind === "gap" ? (
            <div key={i} className="diff-gap">
              {row.hidden} lines the same
            </div>
          ) : (
            <div key={i} className="diff-row" data-kind={row.kind}>
              {numbered ? <i aria-hidden="true">{row.line}</i> : null}
              <b aria-hidden="true">{SIGN[row.kind]}</b>
              <code>
                <Changed kind={row.kind}>{row.kind === "removed" ? marked(row, was, wasAt[row.at] ?? 0) : <Coloured text={row.text} colours={now} from={nowAt[row.at] ?? 0} />}</Changed>
              </code>
            </div>
          ),
        )}
      </div>
      {folded ? (
        <button type="button" data-grows className="more-button mb-2 ml-3" onClick={() => setOpen(true)}>
          Show all {rows.length} lines
        </button>
      ) : null}
    </figure>
  );
});
