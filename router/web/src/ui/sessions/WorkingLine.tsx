import { useRef } from "react";
import type { AgentKind } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { workingText, type Working } from "../../state/working.ts";
import { Making } from "../shared/Making.tsx";
import { useNow } from "../hooks.ts";
import { useDisplay } from "./content.tsx";

/**
 * What the agent is doing now (state/working.ts), as the first line of the prompt box, with the gold line under it: the
 * line divides what goes on from your words. It is a status region, so a screen reader says it when it changes, and says
 * the end of it too, which the eye sees by itself. `words` stands for something else that goes on: a machine that is
 * being waited for, a reply that is being stopped. `on` is the name of the machine the session is on.
 */
export function WorkingLine({
  working,
  agent,
  words,
  step,
  on,
}: {
  working: Working | null;
  agent?: AgentKind | null;
  words?: string | null;
  /** The running step in words, where they say more than its title. */
  step?: string | null;
  on?: string | null;
}) {
  const show = useDisplay();
  const shown = working || words;
  const waits = working?.kind === "waiting" || working?.kind === "waiting_in_terminal";
  const began = useRef(false);
  if (shown) began.current = true;
  return (
    <div data-slot="working-line" data-kind={words ? "elsewhere" : working?.kind} role="status" className="state-line">
      {words ? (
        <RemoteText className="state-words" text={words} />
      ) : working ? (
        <span className="state-words">
          {working.kind === "tool" ? (
            <>
              {/* To the eye the gold line says that it runs. */}
              <span className="sr-only">{workingText("tool", agent)}: </span>
              <RemoteText text={show(step ?? working.title)} />
            </>
          ) : working.kind === "waiting_in_terminal" ? (
            // Only that terminal takes the answer (push.md §4), so its machine's name is what there is to read.
            <>
              {workingText(working.kind, agent)} <RemoteText text={on ?? "your computer"} />.
            </>
          ) : (
            workingText(working.kind, agent)
          )}
        </span>
      ) : began.current ? (
        <span className="sr-only">The reply has ended.</span>
      ) : null}
      {/* Gold is what goes on right now. While the agent waits for you nothing does: the line only divides. */}
      {shown ? <span aria-hidden="true" className="state-gold absolute">{waits ? <span className="making" /> : <Making />}</span> : null}
    </div>
  );
}

const two = (n: number): string => String(n).padStart(2, "0");

/** "8 s", "4 min", "1 h 05 min": how long it has gone on. */
export function lastedWords(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 60) return `${s} s`;
  const min = Math.floor(s / 60);
  return min < 60 ? `${min} min` : `${Math.floor(min / 60)} h ${two(min % 60)} min`;
}

/** What ends sooner than this needs no number: the words of quick steps change without one beside them. */
const FROM_MS = 3000;

/** Outside the status region: a screen reader does not count the seconds with it. */
export function Lasted({ since }: { since: number }) {
  const lasted = useNow(1000) - since;
  return lasted < FROM_MS ? null : <span className="state-time appear">{lastedWords(lasted)}</span>;
}
