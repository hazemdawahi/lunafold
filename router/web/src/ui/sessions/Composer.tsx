import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { ArrowUp, Square } from "lucide-react";
import type { SessionDetail, SessionSummary } from "../../contract.ts";
import { modeLabel, modesOf, shownModeId } from "../../state/agentMode.ts";
import { agentName, agentNext, FIRST_AGENT } from "../../state/agents.ts";
import { app } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { boxOf, seenWrote, send, setDraft, useDraft, useWrote } from "../../state/outbox.ts";
import { nearLimit } from "../../state/prompt.ts";
import { startsAndSends } from "../../state/powerState.ts";
import { cancelTurn } from "../../state/sessionActions.ts";
import { useStore } from "../../state/store.ts";
import { wroteWords } from "../../state/words.ts";
import { hasMouse } from "../device.ts";
import { useFocusKept } from "../focus.ts";
import { useNow, useSettled } from "../hooks.ts";
import { ActionButton, reportError } from "../kit.tsx";
import { lessMotion, motionMs, SOFT } from "../motion.ts";
import { part } from "../shell/part.tsx";
import { AttachButton, AttachChips, pasteFiles } from "./Attach.tsx";
import { ContextRing } from "./ContextRing.tsx";
import { SizeLine, useWordsHeight } from "./promptField.tsx";
import { useSuggest } from "./useSuggest.tsx";
import { cn } from "@/lib/utils";

// The prompt box (files-api.md §10.6, modes.md §7): one card at the foot of a session. What goes on and what waits stand
// in its first lines (`top`), then the photos and files, the words, and under them +, the mode, and Send. Enter sends
// where there is a keyboard of its own; on a phone it makes a new line, and the button sends.

type ModeProps = Parameters<(typeof import("./ModePicker.tsx"))["ModePicker"]>[0];
/** The mode's own word in the place of its picker, which is a download of its own. */
function ModeWaiting({ session }: ModeProps) {
  const label = modeLabel(shownModeId(session), modesOf(session));
  return label ? <span className="flex h-11 items-center px-10 type-quiet font-medium text-muted-foreground">{label}</span> : null;
}
export const ModePicker = part<typeof import("./ModePicker.tsx"), ModeProps>(() => import("./ModePicker.tsx"), (m) => m.ModePicker, ModeWaiting);

type StartProps = Parameters<(typeof import("./StartButton.tsx"))["StartButton"]>[0];
/** Only a session whose server is off needs it, and it brings the words of the server's card along. */
const StartButton = part<typeof import("./StartButton.tsx"), StartProps>(
  () => import("./StartButton.tsx"),
  (m) => m.StartButton,
  ({ words }) => (
    <button type="button" className="send-button start-button" disabled>
      {words}
    </button>
  ),
);

/**
 * The ground of the box grows and shrinks from its foot when its height changes: a movement of that one layer. What is
 * in the box is at its place at once, and the conversation goes along with its edge (ChatScroll.tsx).
 */
function useGroundMotion(): { box: React.RefObject<HTMLDivElement | null>; ground: React.RefObject<HTMLDivElement | null> } {
  const box = useRef<HTMLDivElement>(null);
  const ground = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = box.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    let was = 0;
    const sizes = new ResizeObserver(() => {
      const now = el.offsetHeight;
      const g = ground.current;
      if (g && was > 0 && now > 0 && Math.abs(now - was) >= 8 && !lessMotion()) {
        // From where the eye sees it: a movement may be on its way still.
        const seen = (g.getBoundingClientRect().height / now) * was;
        g.animate?.([{ transform: `scaleY(${seen / now})` }, { transform: "none" }], { duration: motionMs(now > seen ? "--motion-enter" : "--motion-base"), easing: SOFT });
      }
      was = now;
    });
    sizes.observe(el);
    return () => sizes.disconnect();
  }, []);
  return { box, ground };
}

/** What to send to before the session itself is there. */
const unknown = (sessionId: string): Pick<SessionSummary, "sessionId" | "state" | "spaceId" | "cwd" | "lease" | "stateSync"> => ({ sessionId, state: "idle", spaceId: "", cwd: "", lease: null, stateSync: "full" });

export function Composer({
  sessionId,
  session = null,
  server = null,
  detail,
  running = false,
  last = null,
  refusal = null,
  top,
  onSent,
}: {
  sessionId: string;
  session?: SessionSummary | null;
  /** The server that the session is on, where it is on one. */
  server?: Machine | null;
  detail: SessionDetail | null;
  /** A reply is running: it can be stopped, and what is sent now waits for its end. */
  running?: boolean;
  /** The key of the last block of the conversation: a prompt that is sent now comes after it. */
  last?: string | null;
  /** The device's word when it refused a mode (ModePicker.tsx). */
  refusal?: { key: string; text: string } | null;
  /** What goes on and what waits, over the words. */
  top?: ReactNode;
  onSent?: () => void;
}) {
  const text = useDraft(sessionId);
  const { attachments } = boxOf(sessionId);
  const wrote = useWrote(sessionId);
  // Once they are seen here, the browser need not keep them.
  useEffect(() => {
    if (wrote) seenWrote(wrote.keys);
  }, [wrote]);
  const now = useNow();
  const attached = useStore(attachments.store, (s) => s.list);
  const area = useRef<HTMLTextAreaElement>(null);
  const { box, ground } = useGroundMotion();
  // While another agent comes, the box names that one, and offers no command of the one that goes.
  const agent = session ? agentNext(session) : FIRST_AGENT;
  const commands = session && agent !== session.agent ? undefined : (detail?.availableCommands ?? undefined);
  const suggest = useSuggest({ text, onText: (words) => setDraft(sessionId, words), field: area, place: session, commands });
  useWordsHeight(area, text);

  const lost = attached.some((a) => a.state === "failed");
  const empty = text.trim() === "" && attached.length === 0;
  const ready = !empty && !nearLimit(text)?.over && !lost;

  // Its server is off: the button starts that and sends, and says so. With an empty box it starts what waits there already.
  const stale = useStore(app, (s) => s.stale);
  const starts = server !== null && session !== null && !running && !stale && startsAndSends(session, server.power);
  const waits = starts && empty && session.state === "paused";
  const [starting, setStarting] = useState(false);
  const start = useRef<() => void>(null);

  const submit = () => {
    if (starting || !(ready || waits)) return;
    if (starts) return start.current?.();
    void send(session ?? detail ?? unknown(sessionId), text, { after: last, waits: running }).catch(reportError);
    onSent?.();
  };

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // A word that an input method is still making up takes its keys itself.
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    if (suggest.takes(e)) return e.preventDefault();
    if (e.key !== "Enter" || e.shiftKey || e.altKey) return;
    if (e.metaKey || e.ctrlKey || hasMouse()) {
      e.preventDefault();
      submit();
    }
  };

  // The mode has a place of its own whatever draws it: a session without one leaves it empty.
  const mode = session ? <ModePicker session={session} refusal={refusal} /> : null;
  // Stop stands in the place of Send, and beside it once there are words. While it goes from one place to the other it takes
  // no tap: the second of two quick ones on Send would end the reply.
  const stop = running ? (empty ? "over" : "aside") : undefined;
  const settled = useSettled(starts || starting ? "start" : stop);
  // Stop goes with the reply, and Send takes no press while there is nothing to send: the next thing to do is the words.
  const buttons = useFocusKept<HTMLDivElement>(() => (hasMouse() ? area.current : null));

  return (
    <div ref={box} data-slot="composer" className="box">
      <div ref={ground} aria-hidden="true" className="box-ground" />
      {top}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        {suggest.list}
        <AttachChips to={attachments} />
        {wrote ? (
          <p data-slot="wrote" role="status" className="px-[18px] pt-3 type-quiet text-muted-foreground">
            {wroteWords(wrote.at, now)}
          </p>
        ) : null}
        <textarea
          ref={area}
          rows={1}
          value={text}
          placeholder={`Message ${agentName(agent)}`}
          aria-label="Message"
          {...suggest.props}
          onChange={(e) => {
            suggest.onCaret(e.currentTarget.selectionStart);
            setDraft(sessionId, e.currentTarget.value);
          }}
          readOnly={starting}
          onPaste={(e) => (starting ? undefined : pasteFiles(attachments, e))}
          onKeyDown={onKeyDown}
        />
        <SizeLine words={text} className="px-[18px] pt-1" />
        <div className="box-foot">
          <AttachButton to={attachments} />
          <div data-slot="mode-place" className="mode-place">
            {mode}
          </div>
          <ContextRing usage={detail?.usage ?? session?.usage} />
          {/* The text keeps the focus, and a phone its keyboard: the next message can be typed at once. */}
          <div ref={buttons} tabIndex={-1} className="foot-end" data-stop={stop} onMouseDown={(e) => e.preventDefault()}>
            {stop ? (
              <ActionButton className={cn("stop-button", !settled && "pointer-events-none")} label="Stop the reply" onClick={() => cancelTurn(sessionId, detail?.currentTurn?.turnId ?? null)}>
                <Square aria-hidden="true" className="size-3.5 fill-current" strokeWidth={0} />
              </ActionButton>
            ) : null}
            {session && server && (starts || starting) ? (
              <StartButton session={session} server={server} words={waits ? "Start" : "Start and send"} off={!(ready || waits)} settled={settled} after={last} press={start} onStarting={setStarting} onSent={onSent} />
            ) : (
              <button type="submit" className="send-button" aria-label="Send" disabled={!ready}>
                <ArrowUp aria-hidden="true" className="size-5" strokeWidth={2.2} />
              </button>
            )}
          </div>
        </div>
      </form>
    </div>
  );
}
