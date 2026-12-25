import type { SessionSummary } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { movingTo, moveTo, startingOn, startsWith } from "../../state/moves.ts";
import { retrySession } from "../../state/sessionActions.ts";
import { movesAtTurnEnd } from "../../state/sessions.ts";
import { sessionWords } from "../../state/sessionWords.ts";
import { machineOf, type Machine } from "../../state/machines.ts";
import { isOff, startHelp, turnsOn } from "../../state/powerState.ts";
import { awayWords } from "../../state/words.ts";
import { ActionButton, buttonClass } from "../kit.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { cn } from "@/lib/utils";

const PILL = "h-auto min-h-10 shrink-0 rounded-full px-4 text-[15px] md:min-h-9 md:text-sm";
export const QUIET = cn(buttonClass({ variant: "secondary", size: "default" }), PILL);
const MAIN = cn(buttonClass({ variant: "default", size: "default" }), PILL);

/**
 * Why a session does not go on right now, as the first lines of the prompt box, with the one button that helps
 * (state/sessionWords.ts has the words). It says what happens, and no question comes before it. A session that is simply
 * done says nothing, unless its server is off: one line says so, and whether the next message starts it. One whose machine
 * starts its agent for the next prompt goes on: the box's first line says that (SessionScreen.tsx).
 */
export function BoxBanner({ s, machines }: { s: SessionSummary; machines: readonly Machine[] }) {
  const note = (slot: string, on: Machine, text: string) => (
    <p data-slot={slot} className="box-note">
      <RemoteText text={on.name} /> {text}
    </p>
  );
  const off = startsWith(s, machines);
  if (off) return note("starts-with-it", off, "is off. Your next message starts it.");
  const at = machineOf(s, machines);
  const p = s.attached === null ? at?.power : null;
  const stops = p?.state === "stopping";
  // Beside a reply that still runs there too: what is sent now waits for the next start.
  if (at && p && (isOff(p) || !turnsOn(p)) && (s.state === "idle" || (stops && s.state === "running"))) {
    const help = startHelp(p);
    // Its button says what a tap does (Composer.tsx).
    return note("server-off", at, `${awayWords(at.state)}.${stops || help ? " What you send waits." : ""}${help ? ` ${help}` : ""}`);
  }
  if (s.state !== "paused" && s.state !== "error" && s.state !== "handoff" && !movesAtTurnEnd(s)) return null;
  if (startingOn(s, machines)) return null;
  const { line, help, detail, button } = sessionWords(s, machines);
  const to = button?.to ?? movingTo(s, machines);
  const failed = s.state === "error";
  const more = [help, detail].filter(Boolean).join(" ");
  return (
    <div data-slot="session-banner" data-tone={failed ? "red" : "quiet"} role={failed ? "alert" : "status"} className="box-banner">
      <p className="min-w-0 flex-[1_1_14rem] [overflow-wrap:anywhere]">
        <Sentence text={line} className="font-semibold text-foreground" />
        {more ? (
          <>
            {" "}
            <Sentence text={more} />
          </>
        ) : null}
      </p>
      {button?.does === "retry" ? (
        <ActionButton className={QUIET} onClick={() => retrySession(s.sessionId)}>
          Retry
        </ActionButton>
      ) : button?.does === "change_limit" ? (
        <a href="#/machines?limits=1" className={QUIET}>
          {button.label}
        </a>
      ) : button && to ? (
        <ActionButton className={button.does === "continue_on" ? MAIN : QUIET} onClick={() => moveTo(s, to, "now")}>
          <RemoteText className="truncate" text={button.label} />
        </ActionButton>
      ) : null}
    </div>
  );
}
