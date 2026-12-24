import type { ReactNode } from "react";
import { RemoteText } from "../../render/remoteText.tsx";
import { cn } from "@/lib/utils";

// The plan an agent asks to start with. It is remote text (contracts/auth.md §9): no address in it is a link and no word
// is left out. Only what Markdown marks with signs looks like what it is: a heading, a list, strong words, code.

const FENCE = /^\s*(?:```|~~~)/;
const HEADING = /^#{1,6}\s+(.*)$/;
const ITEM = /^(\s*)([-*+]|\d+[.)])\s+(.*)$/;
const INLINE = /(\*\*[^*]+\*\*|`[^`]+`)/;

/** The words of a line; every second piece of the split is strong or code. */
function Inline({ text }: { text: string }): ReactNode {
  return text.split(INLINE).map((piece, i) => {
    if (i % 2 === 0) return piece ? <RemoteText key={i} text={piece} /> : null;
    if (piece.startsWith("`"))
      return (
        <code key={i} className="font-mono text-[0.92em]">
          <RemoteText text={piece.slice(1, -1)} />
        </code>
      );
    return (
      <b key={i} className="font-semibold">
        <RemoteText text={piece.slice(2, -2)} />
      </b>
    );
  });
}

export function PlanText({ text, className }: { text: string; className?: string }) {
  let code = false;
  return (
    <div data-slot="request-plan" className={cn("type-quiet", className)}>
      {text.split("\n").map((line, i) => {
        const fence = FENCE.test(line);
        if (fence) code = !code;
        if (code || fence) return <Code key={i} line={line} quiet={fence} />;
        if (!line.trim()) return <div key={i} className="h-2.5" />;
        const heading = HEADING.exec(line);
        if (heading)
          return (
            <p key={i} className="type-row font-semibold">
              <Inline text={heading[1]!} />
            </p>
          );
        const item = ITEM.exec(line);
        if (!item)
          return (
            <p key={i}>
              <Inline text={line} />
            </p>
          );
        const [, before, sign, words] = item;
        return (
          <p key={i} className="mt-1 flex gap-2" style={before ? { paddingInlineStart: `${Math.min(before.length, 8) * 0.5}em` } : undefined}>
            <span className="shrink-0 text-muted-foreground tabular-nums">{/\d/.test(sign!) ? sign : "•"}</span>
            <span className="min-w-0 flex-1">
              <Inline text={words!} />
            </span>
          </p>
        );
      })}
    </div>
  );
}

function Code({ line, quiet }: { line: string; quiet: boolean }) {
  return (
    <pre className={cn("min-h-[22px] type-code whitespace-pre-wrap [overflow-wrap:anywhere]", quiet && "text-muted-foreground")}>
      <RemoteText text={line} />
    </pre>
  );
}
