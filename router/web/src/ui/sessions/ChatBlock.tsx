import { memo, useContext, useMemo, useState, type ReactNode } from "react";
import { Brain, Check, ChevronRight, CircleCheck, CircleDashed, CirclePlay, CircleStop, FileText, ListChecks, Scissors, SlidersHorizontal, TriangleAlert, type LucideIcon } from "lucide-react";
import type { AcpContentBlock, AgentKind } from "../../contract.ts";
import { baseName } from "../../files/paths.ts";
import { modeLabel, modesOf } from "../../state/agentMode.ts";
import { agentName } from "../../state/agents.ts";
import { Attachments, type Attachment } from "../../state/attach.ts";
import { LinkResolver, Markdown } from "../../render/Markdown.tsx";
import { RemoteText } from "../../render/remoteText.tsx";
import { isReady, type BlockOf, type Part, type PlanEntry } from "../../state/chatView.ts";
import { moveWords, turnEndWords } from "../../state/chatWords.ts";
import { editOutgoing, sendAgain, type Outgoing } from "../../state/outbox.ts";
import type { Passage as PassageData, Shown } from "../../state/passages.ts";
import { shownPrompt } from "../../state/prompt.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton } from "../kit.tsx";
import { machineIcon } from "../shared/machineIcon.ts";
import { Making } from "../shared/Making.tsx";
import { ElicitationCard, PermissionCard } from "./cards.tsx";
import { ContentView, PlainText, Shortened, useDisplay } from "./content.tsx";
import { useHere } from "./context.ts";
import { useFlow } from "./flow.ts";
import { Picture, PictureTile } from "./Picture.tsx";
import { StepsRow } from "./Steps.tsx";
import { YourWords } from "./YourWords.tsx";
import { cn } from "@/lib/utils";

// The conversation (state/passages.ts): your words in a bubble, the agent's as text over the whole column, and what it
// did as quiet lines between them. Every item is one element with `data-block`, so the list reads in order.

// Yours

/** A file that came with a prompt, by its name. `there`: the hub has it, so it can be opened. */
function FileChip({ path, there }: { path: string; there: boolean }) {
  const show = useDisplay();
  const link = useContext(LinkResolver)?.(path) ?? null;
  const to = there ? link : null;
  const inside = (
    <>
      <FileText aria-hidden="true" className="size-[17px] shrink-0 text-muted-foreground" strokeWidth={1.8} />
      <RemoteText className="truncate" text={baseName(show(path))} />
    </>
  );
  const look = "flex min-h-11 max-w-full items-center gap-2 rounded-2xl bg-(--bubble) px-3.5 text-[15px] leading-5";
  return to ? (
    <a href={to} title={show(path)} className={cn(look, "outline-none press focus-visible:ring-[3px] focus-visible:ring-ring/60")}>
      {inside}
    </a>
  ) : (
    <span title={show(path)} className={look}>
      {inside}
    </span>
  );
}

const NOTHING = new Attachments();

/** The photos and files of a prompt that is still on its way, while the hub does not have them all. */
function useOnTheirWay(o: Outgoing | null): Attachment[] {
  const list = useStore((o?.attachments ?? NOTHING).store, (s) => s.list);
  return o && o.content === null ? list : [];
}

/** How much of them is with the hub; null while nobody can say. */
const shareOf = (list: readonly Attachment[]): number | null => (list.every((a) => a.done !== null) ? list.reduce((n, a) => n + a.done!, 0) / list.length : null);

/** Why a prompt did not leave, and what can be done about it: the hub takes it once, however often it is sent. */
function NotSent({ o }: { o: Outgoing }) {
  const { sessionId, session } = useHere();
  return (
    <div data-slot="not-sent" role="alert" className="you-state">
      <p>
        <b className="font-semibold text-destructive">Not sent.</b> {o.problem}
      </p>
      <ActionButton className="queue-word" onClick={() => (session ? sendAgain(session, o) : undefined)}>
        Try again
      </ActionButton>
      <button type="button" className="queue-word" onClick={() => editOutgoing(sessionId, o)}>
        Edit
      </button>
    </div>
  );
}

/**
 * A message of yours. One that this page has just sent (`out`) is the same element before and after its record comes, so
 * nothing moves when it does.
 */
function You({ blocks, truncated = false, out = null }: { blocks: AcpContentBlock[]; truncated?: boolean; out?: Outgoing | null }) {
  const show = useDisplay();
  const { sessionId } = useHere();
  const { text, files, pictures, others } = useMemo(() => shownPrompt(blocks), [blocks]);
  const going = useOnTheirWay(out);
  // On their way they stand as they will stand: what the page has of them takes the place of what the hub will have.
  const shots = going.length > 0 ? going.filter((a) => a.kind === "photo").map((a) => ({ sessionId, mimeType: "", here: a.preview })) : pictures.map((p) => ({ sessionId, uri: p.uri, data: p.data, mimeType: p.mimeType }));
  const names = going.length > 0 ? going.filter((a) => a.kind === "file").map((a) => a.name) : files;
  const share = shareOf(going);
  return (
    <>
      <div data-slot="msg-user" aria-busy={out?.state === "sending" || undefined} className="you">
        {shots.length === 1 ? (
          <Picture source={shots[0]!} alt="Your picture" />
        ) : shots.length > 1 ? (
          <div className="you-files">
            {shots.map((s, i) => (
              <PictureTile key={i} source={s} alt={`Your picture ${i + 1}`} />
            ))}
          </div>
        ) : null}
        {names.length > 0 ? (
          <div className="you-files">
            {names.map((f) => (
              <FileChip key={f} path={f} there={going.length === 0} />
            ))}
          </div>
        ) : null}
        {others.map((b, i) => (
          <ContentView key={i} block={b} />
        ))}
        {text ? <YourWords text={show(text)} /> : null}
        {truncated ? <Shortened>Shortened.</Shortened> : null}
        {going.length > 0 && out?.state === "sending" ? <Making {...(share === null ? {} : { done: share })} label="Sending what goes along" className="you-going" /> : null}
      </div>
      {out?.state === "failed" ? <NotSent o={out} /> : null}
    </>
  );
}

// The agent's

/** The words of a message. While they are written they are let out evenly (flow.ts), and drawn by the piece that grows. */
function Words({ text, live }: { text: string; live: boolean }) {
  const show = useDisplay();
  const shown = useFlow(text, live);
  return <Markdown source={show(shown)} live={live || shown.length < text.length} />;
}

/** What the agent thought before it spoke: one line that opens. */
function Thought({ parts, live }: { parts: readonly Part[]; live: boolean }) {
  const [opened, setOpened] = useState(false);
  return (
    <details data-slot="thought" className="steps" onToggle={(e) => e.currentTarget.open && setOpened(true)}>
      <summary>
        <Brain aria-hidden="true" strokeWidth={1.8} />
        <span className="step-words" data-running={live || undefined}>
          {live ? "Thinking" : "Thought about it"}
        </span>
        <ChevronRight aria-hidden="true" className="chevron" />
      </summary>
      {opened ? (
        <div className="said pb-2 text-muted-foreground">
          {parts.map((p, i) => (
            <ContentView key={i} block={p.block} live={live} />
          ))}
        </div>
      ) : null}
    </details>
  );
}

function Said({ b }: { b: BlockOf<"assistant"> }) {
  const thoughts = b.parts.filter((p) => p.thought);
  const words = b.parts.filter((p) => !p.thought);
  // Text in several records is one text: its pieces are read together, as the agent wrote them.
  const texts = words.every((p) => p.block.type === "text");
  // What was written while the page showed it keeps its line breaks when it has ended (session.css).
  const [written, setWritten] = useState(b.live);
  if (b.live && !written) setWritten(true);
  return (
    <div data-slot="msg-assistant" data-live={b.live ? "true" : undefined} data-written={written || undefined} className="said lf-prose">
      {thoughts.length > 0 ? <Thought parts={thoughts} live={b.live && words.length === 0} /> : null}
      {texts && words.length > 0 ? (
        <Words text={words.map((p) => (p.block as { text: string }).text).join("\n\n")} live={b.live} />
      ) : (
        words.map((p, i) => <ContentView key={i} block={p.block} live={b.live && i === words.length - 1} />)
      )}
      {b.truncated ? <Shortened /> : null}
    </div>
  );
}

// Its plan

function Entry({ e }: { e: PlanEntry }) {
  const show = useDisplay();
  const [done, now] = [e.status === "completed", e.status === "in_progress"];
  return (
    <li className={cn("flex items-start gap-3", done && "text-muted-foreground")}>
      <span aria-hidden="true" className="grid h-(--type-row-line) w-5 shrink-0 place-items-center">
        {done ? <Check className="size-[17px]" strokeWidth={2.2} /> : now ? <span className="size-2.5 rounded-full bg-(--gold)" /> : <CircleDashed className="size-[17px] text-muted-foreground" strokeWidth={1.8} />}
      </span>
      <span className={cn("min-w-0 [overflow-wrap:anywhere]", now && "font-semibold")}>
        <RemoteText text={show(e.content)} />
        <span className="sr-only">{done ? ", done" : now ? ", in progress" : ""}</span>
      </span>
    </li>
  );
}

function Plan({ entries, working }: { entries: readonly PlanEntry[]; working: boolean }) {
  const done = entries.filter((e) => e.status === "completed").length;
  const all = entries.length;
  // One that was done before the page showed it is one line. One that ends under your eyes stays as it is.
  const [folded] = useState(all > 0 && done === all);
  const list = (
    <ol className="flex flex-col gap-2.5 type-row">
      {entries.map((e, i) => (
        <Entry key={i} e={e} />
      ))}
    </ol>
  );
  if (all === 0) return null;
  if (folded && done === all) {
    return (
      <details data-slot="plan" className="steps">
        <summary>
          <ListChecks aria-hidden="true" strokeWidth={1.8} />
          <span className="step-words">
            Plan, {all} of {all} done
          </span>
          <ChevronRight aria-hidden="true" className="chevron" />
        </summary>
        <div className="pt-1 pb-3 pl-7">{list}</div>
      </details>
    );
  }
  return (
    <section data-slot="plan" aria-label="Plan" className="rounded-[1.625rem] bg-card p-5 pt-4 shadow-(--edge)">
      <p className="flex items-baseline justify-between gap-3">
        <span className="type-title">Plan</span>
        <span className="type-quiet text-muted-foreground tabular-nums">
          {done} of {all}
        </span>
      </p>
      <Making done={all === 0 ? 0 : done / all} className={cn("mt-2.5 mb-4", !working && "opacity-60")} />
      {list}
    </section>
  );
}

// Between them

function Line({ slot = "chat-note", icon: Icon, children }: { slot?: string; icon: LucideIcon; children: ReactNode }) {
  return (
    <div data-slot={slot} className="line">
      <Icon aria-hidden="true" strokeWidth={1.8} />
      <p className="min-w-0 [overflow-wrap:anywhere]">{children}</p>
    </div>
  );
}

/** Where the session is from here on: the machine's sign, and its name in bold. */
function Move({ data }: { data: BlockOf<"handoff">["data"] }) {
  const { machines } = useHere();
  const { before, name } = moveWords(data, machines);
  const to = machines.find((m) => m.id === data.to.deviceId);
  return (
    <Line icon={machineIcon(to ?? { kind: data.to.where === "cloud" ? "server" : "computer", name })}>
      {before}{" "}
      <b>
        <RemoteText text={name} />
      </b>
    </Line>
  );
}

/** What Lunafold itself wrote to the agent, or the agent to itself: a line that opens to its words. */
function Note({ slot, icon: Icon, title, children }: { slot: string; icon: LucideIcon; title: string; children: ReactNode }) {
  return (
    <details data-slot={slot} className="steps">
      <summary>
        <Icon aria-hidden="true" strokeWidth={1.8} />
        <span className="step-words">{title}</span>
        <ChevronRight aria-hidden="true" className="chevron" />
      </summary>
      <div data-slot={`${slot}-body`} className="steps-body">
        {children}
      </div>
    </details>
  );
}

const SEVERE = new Set(["warning", "error"]);
/** The keys of what a server says when it gets a project ready there: done has a tick, and what is not whole yet an open one. */
const READY = "notice:ready:";

export function ChatBlock({ b, working = false }: { b: Shown; working?: boolean }) {
  const show = useDisplay();
  const { session } = useHere();
  switch (b.kind) {
    case "user":
      if (b.source === "continuation") {
        // Lunafold's continuation prompt (handoff.md §11) is no message of yours.
        return (
          <Note slot="sys-note" icon={CirclePlay} title="Lunafold asked the agent to continue">
            {b.blocks.map((c, i) => (c.type === "text" ? <PlainText key={i} text={c.text} /> : <ContentView key={i} block={c} />))}
            {b.truncated ? <Shortened /> : null}
          </Note>
        );
      }
      return <You blocks={b.blocks} truncated={b.truncated} />;
    case "leaving":
      return <You blocks={b.blocks} out={b.o} />;
    case "assistant":
      return <Said b={b} />;
    case "steps":
      return <StepsRow item={b} working={working} />;
    case "plan":
      return <Plan entries={b.entries} working={working} />;
    case "permission":
      return <PermissionCard requested={b.requested} resolved={b.resolved} />;
    case "elicitation":
      return <ElicitationCard requested={b.requested} resolved={b.resolved} />;
    case "turn_start":
      return <Line icon={CirclePlay}>Going on</Line>;
    case "turn_end": {
      const words = turnEndWords(b.data, session?.wantedAgentModeId, session?.agent);
      return words ? (
        <Line icon={b.data.error ? TriangleAlert : CircleStop}>
          <RemoteText text={words} />
        </Line>
      ) : null;
    }
    case "handoff":
      return <Move data={b.data} />;
    case "goes_on":
      return (
        <Line slot="goes-on" icon={CirclePlay}>
          <b>
            <RemoteText text={agentName(b.agent)} />
          </b>{" "}
          goes on from here.
        </Line>
      );
    case "error":
      // While it stops the session the prompt box says it, as an alert (BoxBanner.tsx).
      return (
        <Line slot="chat-alert" icon={TriangleAlert}>
          <span className="text-destructive">
            <RemoteText text={show(b.data.error?.message || b.data.error?.code || "Something went wrong.")} />
          </span>
        </Line>
      );
    case "notice":
      return (
        <Line slot="chat-notice" icon={SEVERE.has(b.severity) ? TriangleAlert : !b.key.startsWith(READY) ? CircleStop : isReady(b) ? CircleCheck : CircleDashed}>
          <b>
            <RemoteText text={show(b.title)} />
            {b.making ? ":" : null}
          </b>{" "}
          <RemoteText text={show(b.description)} />
        </Line>
      );
    case "compaction":
      return b.summary ? (
        <Note slot="compaction" icon={Scissors} title="The conversation was shortened to go on">
          <PlainText text={b.summary} />
        </Note>
      ) : (
        <Line slot="compaction" icon={Scissors}>
          The conversation was shortened to go on
        </Line>
      );
    case "info":
      return (
        <Line icon={SlidersHorizontal}>
          <RemoteText text={`Mode: ${modeLabel(b.mode, session ? modesOf(session) : undefined)}`} />
        </Line>
      );
    default:
      return null;
  }
}

/** Whose a passage is. A prompt of Lunafold's own is nobody's: its line says who wrote it. So is the line where another agent goes on. */
const speaker = ([first]: readonly Shown[]): "you" | "agent" | null => (first?.kind === "goes_on" ? null : first?.kind === "leaving" ? "you" : first?.kind !== "user" ? "agent" : first.source === "continuation" ? null : "you");

/** Who speaks from this passage on, as the box and the side say it to the eye; null while it is who spoke before. */
export function speaksIn(passages: readonly PassageData[], i: number, agent: AgentKind | null | undefined): string | null {
  const who = speaker(passages[i]!.items);
  if (who === null || (i > 0 && speaker(passages[i - 1]!.items) === who)) return null;
  return who === "you" ? "You" : agentName(agent);
}

/**
 * One passage: drawn again only when something in it changed. `who` speaks from here on. `working`: its turn still goes
 * on. `comes`: it is new.
 */
export const Passage = memo(function Passage({ p, who, working, comes }: { p: PassageData; who: string | null; working: boolean; comes: boolean }) {
  return (
    <div data-slot="passage" data-key={p.key} data-rest={p.whole ? undefined : ""} className={cn("passage", comes && "comes")}>
      {who ? <p className="sr-only">{who}:</p> : null}
      {p.items.map((b, i) => (
        // The first item is the passage's message: it is the same one when its key changes with its record.
        <div key={i === 0 ? "first" : b.key} data-block={b.key} data-kind={b.kind} className="item">
          <ChatBlock b={b} working={working} />
        </div>
      ))}
    </div>
  );
});
