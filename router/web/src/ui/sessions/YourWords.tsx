import { useState } from "react";
import { Escaped } from "../../render/remoteText.tsx";

const LONG_LINES = 14;
const LONG_CHARS = 1100;

/**
 * The words of a prompt, in a session and on New session before the session is there: the same bubble at the same place.
 * A pasted page shows its beginning.
 */
export function YourWords({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const lines = text.split("\n");
  const long = !open && (lines.length > LONG_LINES + 3 || text.length > LONG_CHARS + 300);
  const shown = long ? `${lines.slice(0, LONG_LINES).join("\n").slice(0, LONG_CHARS).trimEnd()} …` : text;
  return (
    <div className="you-words">
      <Escaped text={shown} />
      {long ? (
        <button type="button" data-grows className="mt-1.5 block rounded-md text-[13px] leading-5 font-semibold text-brand-text underline-offset-[3px] outline-none hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/60" onClick={() => setOpen(true)}>
          Show all of it
        </button>
      ) : null}
    </div>
  );
}
