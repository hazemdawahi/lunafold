import { useMemo, useState } from "react";
import type { Entry } from "../../contract.ts";
import { decodeText } from "../../files/editorDoc.ts";
import { diffOf } from "../../state/diff.ts";
import { useFocusKept } from "../focus.ts";
import { PLAIN_BUTTON, QUIET } from "../projects/look.ts";
import { Arriving, SkeletonContent } from "../projects/skeletons.tsx";
import { BOX_GROUND, ChangedLine, Sign } from "../shared/Changed.tsx";
import { Failed } from "../shared/Page.tsx";
import { Whose } from "../shared/Whose.tsx";
import { Note } from "./parts.tsx";
import { useContents } from "./useContents.ts";
import { cn } from "@/lib/utils";

/** So many lines show at once; the rest is one button away. */
const LINES = 200;

/**
 * Two versions of a text against each other: the lines that only one of them has, each marked by whose it is, and a few
 * equal ones around them. It stands in the place of the file while the owner chooses between the two (TwoVersions.tsx).
 */
export function Compare({ ns, entry, copy }: { ns: string; entry: Entry; copy: Entry }) {
  const file = useContents({ ns, entry });
  const other = useContents({ ns, entry: copy });
  const [all, setAll] = useState(false);
  const kept = useFocusKept<HTMLDivElement>();
  const diff = useMemo(() => {
    const [a, b] = [file.bytes, other.bytes].map((bytes) => bytes && decodeText(bytes));
    return a && b ? diffOf(a.text, b.text, 1) : null;
  }, [file.bytes, other.bytes]);
  const error = file.error ?? other.error;
  const waiting = !error && !(file.bytes && other.bytes);
  const again = () => {
    file.reload();
    other.reload();
  };
  const rows = diff?.rows ?? [];
  return (
    <Arriving waiting={waiting} shape={<SkeletonContent kind="code" />} onAgain={again} className="gap-3">
      {waiting ? null : error ? (
        <Failed error={error} onRetry={again} />
      ) : !diff ? (
        <Note>One of the two is not text, so they cannot be compared here.</Note>
      ) : diff.added + diff.removed === 0 ? (
        <Note>Every line is the same in both.</Note>
      ) : (
        <>
          <p className={cn(QUIET, "flex flex-wrap gap-x-5 gap-y-1")}>
            <span className="flex gap-1.5">
              <Sign kind="removed" />
              <span>
                Only in <Whose of={entry} other={copy} />
              </span>
            </span>
            <span className="flex gap-1.5">
              <Sign kind="added" />
              <span>
                Only in <Whose of={copy} other={entry} />
              </span>
            </span>
          </p>
          <div ref={kept} tabIndex={-1} role="group" aria-label="What differs" className="flex min-w-0 flex-col gap-3 outline-none">
            <div data-slot="compared" className={cn(BOX_GROUND, "overflow-hidden py-2.5 type-code")}>
              {rows.slice(0, all ? undefined : LINES).map((row, i) =>
                row.kind === "gap" ? (
                  <p key={i} data-kind="gap" className="px-3.5 py-1.5 type-quiet text-muted-foreground">
                    {row.hidden} lines the same
                  </p>
                ) : (
                  <ChangedLine key={i} row={row} />
                ),
              )}
            </div>
            {!all && rows.length > LINES ? (
              <button type="button" className={cn(PLAIN_BUTTON, "self-start")} onClick={() => setAll(true)}>
                Show all {rows.length} lines
              </button>
            ) : null}
          </div>
        </>
      )}
    </Arriving>
  );
}
