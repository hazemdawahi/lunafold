import { useMemo, useState } from "react";
import { askedOf, type Asked, type AskedCall, type AskedChange } from "../../state/asked.ts";
import { lineCount } from "../../state/requestWords.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { BOX_GROUND, BOX_WORDS, ChangedLine } from "./Changed.tsx";
import { PlanText } from "./PlanText.tsx";
import { cn } from "@/lib/utils";

// A tool's request with nothing hidden (contracts/DECISIONS.md D-413; state/asked.ts reads it). The command, the files or
// the address stand in a box, as the agent sent them; a change to a file is the lines that go and the lines that come; a
// plan is its own text; every other field is under it by its name. A long one is folded to a few lines: then `folded` is
// true, and the card's main button opens it: no Allow stands beside text that is cut.
//
//   const request = useRequest(call, 8);
//   <RequestWords request={request} />
//   {request.folded ? <Button onClick={request.showAll}>{request.showWords}</Button> : <Allow … />}

/** A line this long takes more than one line of the box. */
const LINE_CHARS = 200;
/** The lines of a plan are sentences, in the page's own type. */
const PLAN_LINE_CHARS = 60;

export interface ShownRequest {
  asked: Asked;
  /** The lines of everything the box holds. */
  lines: number;
  max: number;
  folded: boolean;
  showAll: () => void;
  /** The words of the button that opens it. */
  showWords: string;
}

const linesOf = (text: string, chars = LINE_CHARS) => text.split("\n").reduce((n, line) => n + Math.max(1, Math.ceil(line.length / chars)), 0);

/** `max`: 8 lines on Home, 12 in the session. */
export function useRequest(call: AskedCall | null | undefined, max: number): ShownRequest {
  const [open, setOpen] = useState(false);
  const asked = useMemo(() => askedOf(call), [call]);
  const { box, files, change, plan, rest } = asked;
  const rows = change?.rows ?? [];
  const texts = [box, files, ...rest.map((f) => f.value)].filter((t): t is string => !!t);
  const lines = texts.reduce((n, t) => n + lineCount(t), rows.length + (plan === null ? 0 : lineCount(plan)));
  const tall = texts.reduce((n, t) => n + linesOf(t), 0) + rows.reduce((n, r) => n + linesOf(r.text), 0) + (plan === null ? 0 : linesOf(plan, PLAN_LINE_CHARS));
  return { asked, lines, max, folded: !open && tall > max, showAll: () => setOpen(true), showWords: plan === null ? `Show all ${lines} lines` : "Show the whole plan" };
}

const BOX = cn(BOX_GROUND, BOX_WORDS, "px-3.5 py-2.5 type-code");

/** A path as it was sent; the name at its end is what one looks for. */
function Path({ path }: { path: string }) {
  const at = path.lastIndexOf("/") + 1;
  return (
    <p data-slot="request-path" className={cn(BOX_WORDS, "px-3.5 pt-2.5 pb-1.5 text-muted-foreground")}>
      {at > 0 ? <RemoteText text={path.slice(0, at)} /> : null}
      <b className="font-medium text-foreground">
        <RemoteText text={path.slice(at)} />
      </b>
    </p>
  );
}

/** A change to a file: its path, and under it every line that goes, comes or stays. A folded one draws what is in sight. */
function Change({ change: { path, rows, plain }, max }: { change: AskedChange; max: number }) {
  const shown = rows.slice(0, max);
  return (
    <div data-slot="request-change" className={cn(BOX_GROUND, "overflow-hidden pb-2.5 type-code")}>
      <Path path={path} />
      {plain ? (
        <pre className={cn(BOX_WORDS, "px-3.5 type-code")}>
          <RemoteText text={shown.map((row) => row.text).join("\n")} />
        </pre>
      ) : (
        shown.map((row, i) => <ChangedLine key={i} row={row} />)
      )}
    </div>
  );
}

export function RequestWords({ request, className }: { request: ShownRequest; className?: string }) {
  const { asked, folded, max } = request;
  const { box, command, files, change, plan, rest } = asked;
  const alone = box === null && change === null && plan === null;
  return (
    <div data-slot="request-words" data-folded={folded || undefined} className={cn("relative min-w-0", folded && "overflow-hidden", className)} style={folded ? { maxHeight: `calc(${max} * 1.375rem + 1.375rem)` } : undefined}>
      <div className="flex min-w-0 flex-col gap-2">
        {box === null ? null : (
          <pre data-slot="request-box" className={BOX}>
            <RemoteText text={box} />
          </pre>
        )}
        {files === null ? null : (
          <pre data-slot="request-files" className={BOX}>
            <RemoteText text={files} />
          </pre>
        )}
        {change === null ? null : <Change change={change} max={folded ? max + 2 : Infinity} />}
        {plan === null ? null : <PlanText text={plan} className={cn(BOX_GROUND, BOX_WORDS, "px-3.5 py-3")} />}
        {rest.length > 0 ? (
          // On their own the names and values are what is asked: they stand in the box.
          <dl data-slot="request-rest" className={cn("flex flex-col gap-1 type-quiet [overflow-wrap:anywhere]", alone && cn(BOX_GROUND, "px-3.5 py-2.5"))}>
            {rest.map((f) => (
              <div key={f.name}>
                {/* What the agent says about its command reads by itself. */}
                <dt className={command && f.name === "description" ? "sr-only" : "mr-2 inline text-muted-foreground"}>
                  <RemoteText text={f.name} />
                </dt>
                <dd className="m-0 inline whitespace-pre-wrap">
                  <RemoteText text={f.value} />
                </dd>
              </div>
            ))}
          </dl>
        ) : null}
      </div>
      {folded ? <div aria-hidden="true" className="pointer-events-none absolute inset-x-0 bottom-0 h-10 bg-linear-to-t from-card to-transparent" /> : null}
    </div>
  );
}
