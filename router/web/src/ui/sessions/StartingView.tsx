import { useLayoutEffect, useRef } from "react";
import { ArrowUp, ChevronLeft, FileText, Plus, X } from "lucide-react";
import { D, type AgentKind, type SessionRequest, type TrustCard } from "../../contract.ts";
import { BYPASS } from "../../state/agentMode.ts";
import { agentName } from "../../state/agents.ts";
import type { Attachment } from "../../state/attach.ts";
import { STARTING } from "../../state/firstWords.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { agentAndModel } from "../../state/models.ts";
import { useProjects } from "../../state/projects.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { canStartOn, placeName, type Place, type StartWith } from "../../state/start.ts";
import type { Starting } from "../../state/starting.ts";
import { trustTitle, valuesOf } from "../../state/trustCard.ts";
import { WAIT, type Words } from "../../state/words.ts";
import { startWaitsWords } from "../../state/startWords.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useSlow, useSpaces } from "../hooks.ts";
import { ActionButton } from "../kit.tsx";
import { lessMotion, motionMs, SOFT } from "../motion.ts";
import { ASK } from "../shared/Ask.tsx";
import { AnswerButton, Answers, AskWords } from "../shared/Answers.tsx";
import { Bar, BarField } from "../shared/Bar.tsx";
import { OfflineLine, Sentence } from "../shared/Lines.tsx";
import { Making } from "../shared/Making.tsx";
import { useLayout } from "../shell/layout.ts";
import { HEADER_ICON } from "../shell/ScreenHeader.tsx";
import { ModeWords } from "./modeLook.tsx";
import { TrustAsk } from "./ValuesLine.tsx";
import { YourWords } from "./YourWords.tsx";
import "./session.css";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// From the tap on Start to the session's own page. This is that page before there is a session: the same head, the
// owner's words at their place, the same prompt box (session.css), so nothing moves when the page itself comes. What the
// start waits for is the first line of the box, where the session says later what it does. Before the first word there
// can be one question: whether he trusts a folder's own commands.

/** What holds the start up, in the hub's reason; null while it goes on. */
function heldWords(request: SessionRequest | null, { machine, agent }: StartWith): Words | null {
  return request?.state === "pending" && request.pausedReason ? startWaitsWords(request.pausedReason, machine, agent) : null;
}

/** What a start that goes on waits for, in one line. */
function waitWords(request: SessionRequest | null, on: Machine | null, along: readonly Attachment[], slow: boolean): string {
  if (!request) {
    const [one] = along.filter((a) => a.state === "working");
    if (one) return `Sending your ${one.kind === "photo" ? "photo" : "file"}${along.length > 1 ? "s" : ""}…`;
    if (slow) return WAIT.hub;
  }
  return on?.state === "off" || on?.state === "starting" ? WAIT.starting(on.name) : WAIT.newSession(on?.name ?? null);
}

/** What was typed goes up to where a session has it. */
function useFlight(from: number | null) {
  const el = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const you = el.current;
    if (!you || from === null || typeof you.animate !== "function" || lessMotion()) return;
    const by = Math.max(-40, Math.min(220, from - you.getBoundingClientRect().top));
    you.animate([{ opacity: 0.2, translate: `0 ${by}px` }, { opacity: 1, translate: "0 0" }], { duration: motionMs("--motion-sheet-in"), easing: SOFT });
    // Once, when it shows.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return el;
}

/** A quiet word in the box, 44 px high to a finger. */
const WORD = "relative shrink-0 rounded-full px-3 type-quiet font-semibold text-muted-foreground outline-none press after:absolute after:-inset-y-3 after:inset-x-0 hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/60 disabled:opacity-50";

/** The photos and files that go along, as the session's own page shows them. */
function Along({ list }: { list: readonly Attachment[] }) {
  const photos = list.filter((a) => a.kind === "photo");
  const files = list.filter((a) => a.kind === "file");
  return (
    <>
      {photos.length === 1 ? (
        <div className="picture flex justify-end">{photos[0]!.preview ? <img src={photos[0]!.preview} alt={photos[0]!.name} className="h-fit max-h-(--picture) max-w-full rounded-2xl" /> : null}</div>
      ) : photos.length > 1 ? (
        <div className="you-files">
          {photos.map((a) => (
            <span key={a.id} className="picture-tile">
              {a.preview ? <img src={a.preview} alt={a.name} /> : null}
            </span>
          ))}
        </div>
      ) : null}
      {files.length > 0 ? (
        <div className="you-files">
          {files.map((a) => (
            <span key={a.id} className="flex min-h-11 max-w-full items-center gap-2 rounded-2xl bg-(--bubble) px-3.5 text-[15px] leading-5">
              <FileText aria-hidden="true" className="size-[17px] shrink-0 text-muted-foreground" strokeWidth={1.8} />
              <RemoteText className="truncate" text={a.name} />
            </span>
          ))}
        </div>
      ) : null}
    </>
  );
}

export function StartingView({
  now,
  going = false,
  place,
  text,
  along,
  mode,
  modeName,
  start,
  from,
  onLeave,
  onCancel,
  onStartOn,
  onTrust,
  onRead,
}: {
  now: Exclude<Starting, { step: "form" }>;
  /** It was taken back, or failed: the form comes, and this is on its way out. */
  going?: boolean;
  place: Place;
  /** What the session begins with; nothing for one without a first message. */
  text: string;
  along: readonly Attachment[];
  /** Null for an agent without modes. */
  mode: string | null;
  modeName: string | null;
  start: StartWith;
  /** Where the text stood in the form, so that it comes from there. */
  from: number | null;
  onLeave: () => void;
  onCancel: () => Promise<unknown>;
  onStartOn: (deviceId: string) => Promise<unknown>;
  onTrust: (listedAt: number) => Promise<unknown>;
  onRead: () => Promise<unknown>;
}) {
  const projects = useProjects();
  const machines = useMachines();
  const phone = useLayout() === "phone";
  const you = useFlight(from);
  const request = "request" in now ? now.request : null;
  const slow = useSlow(now.step === "waiting" && request === null);
  const held = now.step === "waiting" ? heldWords(request, start) : null;
  // A start that a machine holds up can go to another one with one tap.
  const others = held ? machines.filter((m) => m.id !== start.machine?.id && canStartOn(m, start.agent).can) : [];
  // Once the session is there, there is nothing to take back.
  const cancels = now.step === "waiting";
  const late = useSlow(request?.state === "starting", D.agentSlowMs);
  const agent = agentName(start.agent);
  return (
    <div data-slot="starting" inert={going} className={cn("absolute inset-0 flex flex-col", going && "lf-start-goes")}>
      <div className="session">
        <header className="session-head">
          <button type="button" data-slot="back-link" aria-label="Close" onClick={onLeave} className="outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60">
            <ChevronLeft aria-hidden="true" className="size-5" strokeWidth={1.8} />
          </button>
          <div className="session-name">
            {/* The title that its page has until the agent gives it one: its first words (state/firstWords.ts). */}
            <h1 tabIndex={-1}>{place.cwd || text ? <RemoteText text={sessionTitle({ title: null, cwd: place.cwd, sessionId: STARTING })} /> : "New session"}</h1>
            <p>
              <RemoteText text={placeName(place, projects)} />
            </p>
          </div>
          {/* Where it is wide the session's menu stands here later. */}
          <span className="hidden @min-[40rem]/session:contents">
            <Button variant="ghost" size="icon-lg" aria-label="Close" onClick={onLeave} className={cn(HEADER_ICON, "session-menu text-muted-foreground press")}>
              <X aria-hidden="true" strokeWidth={1.8} />
            </Button>
          </span>
          <div className="session-bar-place">
            <Bar label="What the session starts with" fit>
              <BarField label="Agent" value={phone ? agentAndModel({ agent, label: start.model ?? agent, known: start.model !== null }) : agent} />
              <BarField label="Machine" value={start.machine?.name ?? null} />
              {phone ? null : <BarField label="Model" value={start.model ?? "Default"} />}
            </Bar>
          </div>
        </header>
        <OfflineLine />
        <div className="chat-room">
          <div className="chat-scroll">
            <div className="chat-column">
              {text || along.length > 0 ? (
                <div className="passage">
                  <div className="item">
                    <div ref={you} data-slot="start-message" className="you">
                      <Along list={along} />
                      {text ? <YourWords text={text} /> : null}
                    </div>
                  </div>
                </div>
              ) : null}
              {now.step === "trust" ? (
                <div className="py-2">
                  <Trust card={now.card} agent={start.agent} onTrust={onTrust} onRead={onRead} onNot={onCancel} />
                </div>
              ) : null}
            </div>
          </div>
        </div>
        <div className="dock comes">
          <div data-slot="start-box" className="box">
            <div aria-hidden="true" className="box-ground" />
            {held ? (
              <div role="status" data-slot="start-wait" data-held className="box-banner">
                <div className="min-w-0 flex-[1_1_14rem] [overflow-wrap:anywhere]">
                  <Sentence text={held.line} className="font-semibold text-foreground" />
                  {held.help ? (
                    <>
                      {" "}
                      <Sentence text={held.help} />
                    </>
                  ) : null}
                </div>
                <div className="flex max-w-full flex-wrap items-center gap-x-1 gap-y-2.5">
                  {/* One other machine is the thing to press; of several none is before the others. */}
                  {others.map((m) => (
                    <AnswerButton key={m.id} look={others.length === 1 ? "main" : undefined} onClick={() => onStartOn(m.id)}>
                      <span className="min-w-0 truncate">
                        Start on <RemoteText text={m.name} />
                      </span>
                    </AnswerButton>
                  ))}
                  <ActionButton className={WORD} onClick={onCancel}>
                    Cancel
                  </ActionButton>
                </div>
              </div>
            ) : now.step === "waiting" || now.step === "created" ? (
              <div className="box-state">
                <div role="status" data-slot="start-wait" className="state-line flex-1">
                  <RemoteText className="state-words" text={late ? `${agent} has not started yet.` : waitWords(request, start.machine, along, slow)} />
                  <span aria-hidden="true" className="state-gold absolute">
                    <Making />
                  </span>
                </div>
                {cancels ? (
                  <ActionButton className={cn(WORD, "-mr-3")} onClick={onCancel}>
                    Cancel
                  </ActionButton>
                ) : null}
              </div>
            ) : null}
            {now.step === "waiting" && now.problem ? (
              <p role="alert" className="px-[18px] pt-2.5 type-quiet text-destructive">
                {now.problem}
              </p>
            ) : null}
            {/* The box itself, not in use yet: the session's own takes its place. */}
            <div inert aria-hidden="true" className="opacity-55">
              <textarea rows={1} disabled placeholder={`Message ${agent}`} />
              <div className="box-foot">
                <span className="foot-button">
                  <Plus className="size-[22px]" strokeWidth={1.8} />
                </span>
                <div className="mode-place">
                  {mode ? (
                    <span data-slot="mode-label" data-tone={mode === BYPASS ? "gold" : undefined}>
                      <ModeWords mode={mode}>{modeName}</ModeWords>
                    </span>
                  ) : null}
                </div>
                <div className="foot-end">
                  <button type="button" disabled className="send-button">
                    <ArrowUp className="size-5" strokeWidth={2.2} />
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

/** Whether the owner trusts what a folder's own files can run (D-344): by name and count, and one tap with his unlock. */
function Trust({ card, agent, onTrust, onRead, onNot }: { card: TrustCard; agent: AgentKind; onTrust: (listedAt: number) => Promise<unknown>; onRead: () => Promise<unknown>; onNot: () => Promise<unknown> }) {
  const spaces = useSpaces();
  const machines = useMachines();
  const title = trustTitle(card, spaces, agent, machines);
  return (
    <section data-slot="trust-card" aria-label={title} className={cn(ASK, "comes rounded-(--radius-panel) p-5 shadow-[shadow:var(--edge)]")}>
      <TrustAsk card={card} agent={agent} trust={onTrust} reload={onRead}>
        {({ words, answers }) => (
          <>
            <AskWords quiet={valuesOf(card) ? null : "Before it starts"} title={<RemoteText text={title} />}>
              {words}
            </AskWords>
            <Answers className="mt-4">
              {answers}
              <AnswerButton onClick={onNot}>Not now</AnswerButton>
            </Answers>
          </>
        )}
      </TrustAsk>
    </section>
  );
}
