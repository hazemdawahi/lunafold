import { useId, type RefObject } from "react";
import type { AgentKind } from "../../contract.ts";
import { agentHref, agentName, FIRST_AGENT } from "../../state/agents.ts";
import { app } from "../../state/app.ts";
import type { Attachments } from "../../state/attach.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { canTake } from "../../state/moves.ts";
import { nearLimit } from "../../state/prompt.ts";
import { useProjects } from "../../state/projects.ts";
import { canStartOn, installsFirst, pickNext, placeName, standingOf, standingWords, useStartWith, type Place, type Standing, type StartWith } from "../../state/start.ts";
import { useStore } from "../../state/store.ts";
import { ASK_TO_BUILD, awayWords, EMPTY, WAIT } from "../../state/words.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { hasMouse } from "../device.ts";
import { useSpaces } from "../hooks.ts";
import { Button } from "../kit.tsx";
import { Bar, BarField } from "../shared/Bar.tsx";
import { StartFields } from "../shared/Choices.tsx";
import { MoonLine } from "../shared/Ground.tsx";
import { Sentence, SlowLine } from "../shared/Lines.tsx";
import { machineIcon } from "../shared/machineIcon.ts";
import { AttachButton, AttachChips, pasteFiles } from "./Attach.tsx";
import { ProjectList } from "./FolderPicker.tsx";
import { FOOT, FORM, HINT, LINE, PAGE, UNDER, UNDER_LINE, WORDS } from "./NewSessionWaiting.tsx";
import { SizeLine, useWordsHeight } from "./promptField.tsx";
import { StartMode, type StartModeState } from "./StartMode.tsx";
import { useSuggest } from "./useSuggest.tsx";
import { cn } from "@/lib/utils";

// The form of New session: the question in big words, and under it one panel. What the session runs with stands over the
// text, so that it is seen before the text is sent; the permission mode stands under it, quieter. Everything has a value
// already, so a session starts with one tap. Its shapes are the ones of its stand-in (NewSessionWaiting.tsx).

/** A line in the panel, at the edge of the words. */
const NOTE = "px-3.5 type-quiet text-pretty text-muted-foreground";
/** The one thing to do about it, in its line. */
const LINK = "relative rounded-sm font-semibold whitespace-nowrap text-foreground underline decoration-current/40 underline-offset-[3px] outline-none after:absolute after:-inset-x-2 after:-inset-y-3 hover:decoration-current focus-visible:ring-[3px] focus-visible:ring-ring/60";

/** "Studio MacBook is asleep.", or why the agent cannot work on one that is there. */
const awayLine = (m: Machine, agent: AgentKind): string => (canStartOn(m, agent).why ? standingWords(agent, m, `on ${m.name}`) : `${m.name} ${awayWords(m.state)}.`);

/** The one thing that helps an agent that cannot start on a machine that is there: on its own page. */
const HELPS: Partial<Record<Standing, string>> = { sign_in: "Sign in", failed: "See why" };

/**
 * What the owner should know about the machine before he starts, in one line. When the one he used last is away nothing
 * is picked for him: the machines that are there stand here, one tap each.
 */
function MachineNote({ at, start }: { at: Place; start: StartWith }) {
  const machines = useMachines();
  const projects = useProjects();
  if (machines.length === 0) return <p className={cn(NOTE, "pt-3")}>{EMPTY.computers}</p>;
  if (!start.machine) {
    const there = machines.filter((m) => canStartOn(m, start.agent).can);
    const away = start.away ? awayLine(start.away, start.agent) : "";
    const lacks = start.away && canStartOn(start.away, start.agent).why !== null ? standingOf(start.agent, start.away) : null;
    const helps = lacks && start.agent !== FIRST_AGENT ? HELPS[lacks] : undefined;
    // An agent that is not ready where it is wanted is no reason to wake another machine.
    const next = there.length > 0 ? "Pick where this one runs." : lacks && start.agent !== FIRST_AGENT ? "" : "No other machine is on. Wake one, and the session can start.";
    return (
      <div data-slot="machine-note" className="flex flex-col gap-2.5 pt-3.5">
        <p className={NOTE}>
          <Sentence text={[away, next].filter(Boolean).join(" ")} />
          {helps ? (
            <>
              {" "}
              <a href={agentHref(start.agent)} className={LINK}>
                {helps}
              </a>
            </>
          ) : null}
        </p>
        {there.length > 0 ? (
          <div role="group" aria-label="Machines that are on" className="flex flex-wrap gap-2 px-3">
            {there.map((m) => {
              const Icon = machineIcon(m);
              return (
                <Button key={m.id} variant="secondary" className="min-h-11 max-w-full px-4 shadow-[inset_0_0_0_1px_var(--border)] has-[>svg]:px-4 md:min-h-10" onClick={() => pickNext(at, projects, { deviceId: m.id })}>
                  <Icon aria-hidden="true" className="size-[18px] opacity-75" strokeWidth={1.8} />
                  <span className="min-w-0 truncate">
                    <RemoteText text={m.name} />
                  </span>
                </Button>
              );
            })}
          </div>
        ) : null}
      </div>
    );
  }
  const { state, name } = start.machine;
  if (state === "online") return null;
  // What it lacks comes once it is on.
  const gets = installsFirst(start.agent, start.machine) ? agentName(start.agent) : null;
  const waits = !canTake(start.machine) ? "The session waits for it." : gets ? `It starts first and installs ${gets}, which takes a few minutes.` : "It starts first, which takes a minute.";
  const comes = gets ? `It installs ${gets}, then the session begins.` : "The session begins when it is ready.";
  return (
    <p data-slot="machine-note" className={cn(NOTE, "pt-3")}>
      <Sentence text={state === "starting" ? `${name} is starting. ${comes}` : `${awayLine(start.machine, start.agent)} ${waits}`} />
    </p>
  );
}

export function StartForm({
  place,
  text,
  modes,
  files,
  problem,
  field,
  onPlace,
  onText,
  onStart,
}: {
  place: Place | null;
  text: string;
  modes: StartModeState;
  files: Attachments;
  /** Why it did not start, in one line. */
  problem: string | null;
  field: RefObject<HTMLTextAreaElement | null>;
  onPlace: (p: Place) => void;
  onText: (text: string) => void;
  onStart: () => void;
}) {
  const id = useId();
  const spaces = useSpaces();
  const projects = useProjects();
  const known = useStore(app, (s) => s.status !== null);
  const start = useStartWith(place);
  const lost = useStore(files.store, (s) => s.list.some((a) => a.state === "failed"));
  const nowhere = known && spaces.length === 0;
  const ready = place !== null && start.machine !== null && !lost && !nearLimit(text)?.over;
  const suggest = useSuggest({ text, onText, field, place, atLine: true });
  // From three lines up to a good part of what is in view (look.css `lf-words`).
  useWordsHeight(field, text);

  return (
    <div className={PAGE}>
      <MoonLine id={id} className={LINE}>
        {ASK_TO_BUILD}
      </MoonLine>
      <form
        data-slot="new-session-form"
        className={cn(FORM, "has-[textarea:focus-visible]:shadow-[inset_0_0_0_1.5px_color-mix(in_srgb,var(--ring)_55%,transparent),var(--lift)]")}
        onSubmit={(e) => {
          e.preventDefault();
          if (ready) onStart();
        }}
      >
        <Bar label="What the session starts with" square>
          <BarField label="Project" value={place ? placeName(place, projects) : null} none="No folder yet" waiting={!known} slot="choose-project">
            {place ? <ProjectList place={place} onPick={onPlace} /> : null}
          </BarField>
          <StartFields at={place} />
        </Bar>
        {nowhere ? (
          <p data-slot="no-folder" className={cn(NOTE, "pt-3")}>
            No folder is linked yet. Setting Lunafold up on your computer links the one with your projects.
          </p>
        ) : place && known ? (
          <MachineNote at={place} start={start} />
        ) : null}
        <div className="-mx-1">
          <AttachChips to={files} />
        </div>
        <div className="lf-words-place">
          <textarea
            ref={field}
            rows={3}
            value={text}
            aria-labelledby={id}
            placeholder={HINT}
            className={WORDS}
            {...suggest.props}
            onChange={(e) => {
              suggest.onCaret(e.currentTarget.selectionStart);
              onText(e.currentTarget.value);
            }}
            onPaste={(e) => pasteFiles(files, e)}
            onKeyDown={(e) => {
              // A word that an input method is still making up takes its keys itself.
              if (e.nativeEvent.isComposing || e.keyCode === 229) return;
              if (suggest.takes(e)) return e.preventDefault();
              if (e.key !== "Enter" || e.shiftKey || e.altKey) return;
              const meant = e.metaKey || e.ctrlKey;
              if (!meant && !hasMouse()) return;
              e.preventDefault();
              // One without a first message starts with its button, never by a slip of the finger.
              if (ready && (meant || text.trim() || files.list.length > 0)) onStart();
            }}
          />
          {suggest.list}
        </div>
        <SizeLine words={text} className="px-3.5 pb-2" />
        {problem ? (
          <p role="alert" data-slot="start-problem" className="px-3.5 pb-2.5 type-quiet text-destructive [overflow-wrap:anywhere]">
            <Sentence text={problem} />
          </p>
        ) : null}
        <div className={FOOT}>
          <AttachButton to={files} />
          <StartMode of={modes} />
          <Button type="submit" disabled={!ready} className="ml-auto shrink-0">
            Start
          </Button>
        </div>
        {/* Under the panel and out of its way: what is typed meanwhile stays where it is. */}
        <div className={UNDER}>
          <SlowLine active={!known} wait={WAIT.hub} className={UNDER_LINE} />
        </div>
      </form>
    </div>
  );
}
