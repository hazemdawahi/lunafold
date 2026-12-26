import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { D, MODE_NOT_CHANGED_TITLE, type AgentKind, type ElicitationRequestedData, type PermissionRequestedData, type SessionDetail, type SessionSummary } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { baseName, extOf } from "../../files/paths.ts";
import { preloadColours } from "../../render/colours.tsx";
import { LinkResolver, PictureResolver } from "../../render/Markdown.tsx";
import { RemoteText } from "../../render/remoteText.tsx";
import { agentNext } from "../../state/agents.ts";
import { app, hubAway } from "../../state/app.ts";
import type { ViewBlock } from "../../state/chatView.ts";
import { comingWords } from "../../state/coming.ts";
import { docParam, docRefOf } from "../../state/docLinks.ts";
import { machineOf, useMachines } from "../../state/machines.ts";
import { startingOn } from "../../state/moves.ts";
import { useAnswerSending } from "../../state/onWay.ts";
import { asItRuns, nowOf, planOf, sessionNow, type NowWords } from "../../state/openSession.ts";
import { arrange, boxOf, dropOutgoing, useOutgoing } from "../../state/outbox.ts";
import { goesOn, leavingPassage, passagesOf, withoutHandover, type Passage as PassageData } from "../../state/passages.ts";
import { askAgent, isTurnRunning, useAskedAgent, useStopping } from "../../state/sessionActions.ts";
import { closeSession, openSession } from "../../state/sessionDeps.ts";
import { useStore } from "../../state/store.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { beginWords, WAIT } from "../../state/words.ts";
import { workingNow, type Working } from "../../state/working.ts";
import { useFocusKept } from "../focus.ts";
import { useNow, useOffline, useSlow, useSpaces } from "../hooks.ts";
import { slideEnd } from "../motion.ts";
import { href } from "../router.ts";
import { Button } from "../kit.tsx";
import { SlowLine } from "../shared/Lines.tsx";
import { SkeletonChat } from "../shared/Skeletons.tsx";
import { part } from "../shell/part.tsx";
import { failures, ScreenBoundary } from "../shell/ScreenBoundary.tsx";
import { useDropTarget } from "./Attach.tsx";
import { BoxBanner, QUIET } from "./BoxBanner.tsx";
import { BigFilesLine, ElicitationCard, PermissionCard, preloadCards, TrustQuestion } from "./cards.tsx";
import { Passage, speaksIn } from "./ChatBlock.tsx";
import { ChatScroll, type ChatScrollControl } from "./ChatScroll.tsx";
import { Composer } from "./Composer.tsx";
import { Here, type HereValue } from "./context.ts";
import { useEarlier, useFollow } from "./earlierParts.tsx";
import { QueueRows } from "./Queue.tsx";
import { SessionHeader } from "./SessionHeader.tsx";
import { StepDetails } from "./Steps.tsx";
import { Lasted, WorkingLine } from "./WorkingLine.tsx";
import "../../look.css";
import "./session.css";

// One open session: its head with what it runs with, the conversation, and the prompt box with what goes on and what
// waits. Nothing here moves by itself: what comes stands under what was there, and the place you read at is kept
// (ChatScroll.tsx).

const FirstReply = part(() => import("./FirstReply.tsx"), (m) => m.FirstReply, () => null);
const Gone = part(() => import("./Gone.tsx"), (m) => m.Gone, () => null);
const Notices = part(() => import("../shared/Notices.tsx"), (m) => m.Notices, () => null);
const ChangeAgentSheet = part(() => import("../shell/parts/agents.ts"), (m) => m.ChangeAgentSheet, () => null);
const ChangeBanner = part(() => import("../shell/parts/agents.ts"), (m) => m.ChangeBanner, () => null);

/** The pictures an agent can show from its own files, by their name. */
const PICTURE = new Set(["avif", "bmp", "gif", "jpeg", "jpg", "png", "svg", "webp"]);

/**
 * Open requests whose `*.requested` event is outside the loaded history still need an answer. A request whose event is
 * loaded is the conversation's to show, also while its block waits for the next frame's render: a card shown here
 * meanwhile would be replaced by the conversation's own card a frame later.
 */
function PendingInputs({ detail, blocks, loaded }: { detail: SessionDetail; blocks: readonly ViewBlock[]; loaded: Set<string> }) {
  const shown = new Set<string>(loaded);
  for (const b of blocks) {
    if (b.kind === "permission" || b.kind === "elicitation") shown.add(b.requested.requestId);
  }
  const perms = (detail.permissions ?? []).filter((p) => !shown.has(p.requestId));
  const elics = (detail.elicitations ?? []).filter((p) => !shown.has(p.requestId));
  return (
    <>
      {perms.map((p) => {
        const requested: PermissionRequestedData = { requestId: p.requestId, toolCall: p.toolCall, options: p.options, source: "acp" };
        return (
          <div key={p.requestId} className="py-2">
            <PermissionCard requested={requested} resolved={null} />
          </div>
        );
      })}
      {elics.map((e) => {
        const requested: ElicitationRequestedData = { requestId: e.requestId, message: e.message, requestedSchema: e.requestedSchema, toolCallId: e.toolCallId };
        return (
          <div key={e.requestId} className="py-2">
            <ElicitationCard requested={requested} resolved={null} />
          </div>
        );
      })}
    </>
  );
}

/** The first line of the box: what the agent does, where a command runs, and for how long. */
function StateLine({ working, agent, words, now, plan, on }: { working: Working | null; agent?: AgentKind; words: string | null; now: NowWords; plan: string | null; on: string | null }) {
  const quiet = !working && !words;
  return (
    <div className="box-state" data-quiet={quiet || undefined}>
      <WorkingLine working={words ? null : working} agent={agent} words={words} step={now.step} on={on} />
      {!words && now.command && on ? (
        <span className="state-place">
          <RemoteText text={on} />
        </span>
      ) : null}
      {/* The last one, as it comes later and grows: nothing beside it moves. */}
      {!words && now.since !== null ? <Lasted since={now.since} /> : null}
      {!quiet && plan ? (
        <span className="state-steps" title="Steps of the plan that are done">
          {plan}
        </span>
      ) : null}
    </div>
  );
}

/** What the hub has to say about this session (state/warnings.ts), over the words of the box. Few sessions have any. */
function SessionNotes({ sessionId }: { sessionId: string }) {
  const own = usePlacedWarnings(useNow()).filter((w) => w.place.at === "session" && w.place.id === sessionId && w.place.part === "screen");
  return own.length > 0 ? (
    <div className="box-note">
      <Notices warnings={own} />
    </div>
  ) : null;
}

/** The messages did not come: why, and the one tap that asks for them again. */
function NotLoaded({ why, onAgain }: { why: string | null; onAgain: () => void }) {
  return (
    <div data-slot="not-loaded" role="alert" className="flex flex-col items-center px-6 py-16 text-center">
      <p className="type-title">This session could not be loaded.</p>
      {why ? <p className="mt-1.5 type-quiet text-pretty text-muted-foreground">{why}</p> : null}
      <Button variant="outline" className="mt-5" onClick={onAgain}>
        Try again
      </Button>
    </div>
  );
}

/** A session that was opened and not used yet, in a terminal for example. */
function NoMessages() {
  return (
    <div data-slot="no-messages" className="flex flex-col items-center px-6 py-16 text-center">
      <p className="type-title">No messages yet.</p>
      <p className="mt-1.5 type-quiet text-muted-foreground">Send the first one below.</p>
    </div>
  );
}

/** Which passages are new: the ones that came after the last one of before. A page of older ones is not. */
function useNew(passages: readonly PassageData[], ready: boolean): ReadonlySet<string> {
  const { current: s } = useRef<{ last: string | null; ready: boolean; fresh: Set<string> }>({ last: null, ready: false, fresh: new Set() });
  const end = passages[passages.length - 1]?.key ?? null;
  if (ready && s.ready && end !== s.last) {
    const from = passages.findIndex((p) => p.key === s.last);
    // The first message of an empty session is new too.
    if (from >= 0 || s.last === null) for (const p of passages.slice(from + 1)) s.fresh.add(p.key);
  }
  useLayoutEffect(() => {
    s.last = end;
    s.ready = ready;
  });
  return s.fresh;
}

/** What stands over the first message: the way to older ones, or why there are none; and what went wrong. */
function Older({ older, show, onLoad, problem, onDismiss }: { older: "more" | "loading" | "start" | "purged"; show: boolean; onLoad: () => void; problem: string | null; onDismiss: () => void }) {
  // The keyboard goes on in the conversation when the button goes with the last page.
  const part = useFocusKept<HTMLDivElement>((el) => el.closest<HTMLElement>('[data-slot="chat-scroll"]'));
  const loading = older === "loading";
  return (
    <div ref={part}>
      {show && (older === "more" || loading) ? (
        <div className="grid h-14 place-items-center">
          <button type="button" className="more-button" aria-busy={loading || undefined} aria-disabled={loading || undefined} onClick={loading ? undefined : onLoad}>
            {loading ? "Loading earlier messages…" : "Load earlier messages"}
          </button>
        </div>
      ) : older === "purged" ? (
        <p className="px-2 pt-2 pb-4 text-center type-label text-muted-foreground">Older messages were removed after the retention period.</p>
      ) : null}
      {problem ? (
        <div role="alert" className="mb-3 flex items-center justify-between gap-3 type-quiet">
          <p className="min-w-0 [overflow-wrap:anywhere] text-destructive">{problem}</p>
          <button type="button" className="queue-word -mr-3" onClick={onDismiss}>
            Dismiss
          </button>
        </div>
      ) : null}
    </div>
  );
}

/** A conversation of so many parts takes a slow phone longer to draw than the slide to it has time for. */
const LONG_FROM = 60;

/** What to draw of a session. A long conversation that comes while the screen still slides in waits until it stands. */
function useDrawn(controller: ReturnType<typeof openSession>) {
  const now = useStore(controller.store, (s) => s);
  const [sliding, setSliding] = useState(() => (now.phase === "loading" && slideEnd() ? now : null));
  useEffect(() => {
    if (sliding) void (slideEnd() ?? Promise.resolve()).then(() => setSliding(null));
  }, [sliding]);
  return sliding && now.blocks.length > LONG_FROM ? sliding : now;
}

export function SessionScreen({ sessionId }: { sessionId: string }) {
  const controller = useMemo(() => openSession(sessionId), [sessionId]);
  const view = useDrawn(controller);
  // A screen that goes because something could not be drawn lets go of what it holds: the next one loads the session anew.
  useEffect(() => {
    const before = failures.count;
    return () => closeSession(controller, failures.count !== before);
  }, [controller]);
  const summary = useStore(app, (s) => s.sessions[sessionId] ?? null);
  const { detail, blocks, phase } = view;
  const session: SessionSummary | null = useMemo(() => sessionNow(detail, summary), [detail, summary]);
  const machines = useMachines();
  const spaces = useSpaces();
  const here = useMemo<HereValue>(() => ({ sessionId, session, machines }), [sessionId, session, machines]);
  const ready = phase !== "loading";
  const goes = useMemo(() => asItRuns(session), [session]);
  const last = blocks[blocks.length - 1];
  // A server gets the project ready before the agent has the message. A reply that goes on there after a move waits as well,
  // and the hub calls that one a move still: it can be stopped too (contracts/environment.md §10.1).
  const making = last?.kind === "notice" && last.making && goes !== null && (isTurnRunning(goes) || goes.state === "handoff") ? last.title : null;
  const running = goes !== null && (isTurnRunning(goes) || making !== null);
  // Until its agent has that message no reply runs that "Send now" could end: it would throw the message away.
  const waits = blocks.some((b) => b.kind === "user" && b.waited === "here");
  const working = workingNow(goes, blocks, view.activity, view.terminalLines);

  // Where every prompt stands: in the conversation, or over the box.
  const out = useOutgoing(sessionId);
  const { shownAs, attachments } = boxOf(sessionId);
  // What goes on with another agent has a line of its own (ChangeBanner.tsx), and what is sent now waits for that one.
  const changing = session?.agentChange !== undefined && session.agentChange.state !== "failed";
  const starts = session !== null && !changing && startingOn(session, machines) !== null;
  const placed = arrange(out, blocks, detail, shownAs, starts);
  useEffect(() => {
    for (const o of placed.done) dropOutgoing(sessionId, o.key);
  });
  // The hub has it, and it is neither in the queue nor in the conversation. One that has just left the queue is there a
  // moment later: after a longer one another device took it out.
  const lost = placed.queue.flatMap((r) => (!r.item && r.own?.state === "sent" ? [r.key] : [])).join(" ");
  useEffect(() => {
    if (!lost) return;
    const t = setTimeout(() => {
      if (!hubAway()) for (const key of lost.split(" ")) dropOutgoing(sessionId, key);
    }, D.webSentLostAfterMs);
    return () => clearTimeout(t);
  }, [lost, sessionId]);

  // What stopped the session stands over the box, beside the button that helps: the conversation does not say it again. Nor
  // does it say that a project gets ready when nobody waits for it any more.
  const told = last?.kind === "error" ? session?.state === "error" && last.data.error?.message === session.errorMessage : last?.kind === "notice" && last.making === true && !running;
  const asking = useMemo(
    () => new Set([...(detail?.permissions ?? []).map((p) => p.toolCall?.toolCallId ?? ""), ...(detail?.elicitations ?? []).map((q) => q.toolCallId ?? "")]),
    [detail?.permissions, detail?.elicitations],
  );
  const saidBefore = useRef<PassageData[]>([]);
  const back = placed.back.join(" ");
  const said = useMemo(() => {
    const keys = new Map<string, string>();
    for (const b of blocks) if (b.kind === "user" && b.promptId && shownAs.has(b.promptId)) keys.set(b.key, shownAs.get(b.promptId)!);
    const waits = back.split(" ");
    const own = (told ? blocks.slice(0, -1) : blocks).filter((b) => !waits.includes(b.key));
    return (saidBefore.current = passagesOf(withoutHandover(own), saidBefore.current, { asking, keys }));
    // `arrange` has noted the names of the prompts that have just got their record.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [blocks, told, back, asking, shownAs, placed.done.length]);
  const passages = placed.chat.length > 0 ? [...said, ...placed.chat.map(leavingPassage)] : said;
  const fresh = useNew(passages, ready);

  // The whole conversation is one page: over the first message here stands what the agent before this one had.
  const before = useEarlier(session?.continues ?? null, machines);
  const goesOnHere = useMemo(() => (session?.continues ? goesOn(sessionId, session.agent) : null), [sessionId, session?.continues, session?.agent]);
  // Its own first message is here: older ones are the earlier agent's.
  const began = goesOnHere !== null && ready && view.older === "start";
  const older = began ? before.older : view.older;
  const loadOlder = (calm?: () => Promise<void>) => void (began ? before.load(calm) : controller.loadOlder(calm));
  useFollow(sessionId, detail);

  const asked = useAskedAgent(sessionId);
  useEffect(() => () => askAgent(sessionId, null), [sessionId]);

  // The device's word when it refused a mode change (files-api.md §10.9): the picker points to it.
  const refusal = useMemo(() => {
    const b = blocks.findLast((x) => x.kind === "notice" && x.title === MODE_NOT_CHANGED_TITLE);
    return b?.kind === "notice" ? { key: b.key, text: b.description } : null;
  }, [blocks]);

  // A file the agent names opens beside the conversation (state/docLinks.ts): relative paths start at the session's folder.
  const spaceId = session?.spaceId ?? null;
  const cwd = session?.cwd ?? "";
  const [openFile, showPicture] = useMemo(() => {
    const base = spaceId ? { spaceId, dir: cwd } : null;
    return [
      (target: string) => {
        const ref = docRefOf(target, base, spaces);
        return ref ? href(["s", sessionId], { doc: docParam(ref) }) : null;
      },
      (target: string) => {
        const ref = docRefOf(target, base, spaces);
        return ref && PICTURE.has(extOf(baseName(ref.path))) ? filesApi.fileUrl(ref.ns, ref.path, { inline: true }) : null;
      },
    ] as const;
  }, [spaceId, cwd, spaces, sessionId]);

  // A session that waits for an answer needs its card with its messages; the rest comes once the screen rests.
  const asks = session !== null && (session.pendingInputs > 0 || session.pausedReason === "trust_needed");
  useEffect(() => {
    if (asks) preloadCards();
  }, [asks]);
  useEffect(() => {
    if (!ready) return;
    const t = setTimeout(() => {
      preloadColours();
      preloadCards();
      StepDetails.preload();
      FirstReply.preload();
    }, 300);
    return () => clearTimeout(t);
  }, [ready]);

  const control = useRef<ChatScrollControl | null>(null);
  const screen = useRef<HTMLDivElement>(null);
  const over = useDropTarget(attachments, screen);

  const on = session ? machineOf(session, machines) : null;
  // A prompt is out and nothing has begun yet: after a moment the box says what is being waited for.
  const slow = useSlow(starts || (!running && session?.state === "idle" && placed.chat.some((o) => o.state !== "failed")));
  const unsent = placed.chat.some((o) => o.state === "sending" && o.content !== null);
  const turn = detail?.currentTurn?.turnId ?? null;
  const stopping = useStopping(sessionId, turn) && running;
  const answered = useAnswerSending(sessionId, session?.pendingInputs) !== null;
  // The line under the top bar says already that the hub is away.
  const offline = useOffline();
  // The owner has just picked the mode, and the agent starts again in it: said at once (contracts/modes.md §6.1).
  const elsewhere = stopping
    ? "Stopping…"
    : answered
      ? WAIT.answer
      : (making ?? (starts && session?.wantedAgentModeId ? WAIT.mode : slow ? (unsent ? (offline ? null : WAIT.hub) : (starts && comingWords(on, sessionId)) || beginWords(on)) : null));

  if (phase === "not_found") return <Gone />;

  const trust = detail?.trust;
  const unloaded = phase === "failed" && blocks.length === 0;
  return (
    <div ref={screen} data-slot="session-screen" data-session={sessionId} className="session">
      <SessionHeader session={session} detail={detail} machines={machines} />
      {/* The conversation does not need it: where it cannot be downloaded, nothing stands there. */}
      <ScreenBoundary resetKey={sessionId} fallback={null}>
        {session && on?.kind === "server" ? <BigFilesLine s={session} server={on} machines={machines} /> : null}
      </ScreenBoundary>
      <Here.Provider value={here}>
        <LinkResolver.Provider value={openFile}>
          <PictureResolver.Provider value={showPicture}>
            <ChatScroll
              ready={ready}
              live={running || (last?.kind === "assistant" && last.live)}
              waits={goes?.state === "awaiting_permission"}
              label="Conversation"
              control={control}
              onOlder={older === "more" ? () => loadOlder(control.current?.calm) : null}
              fill={began && before.fills}
              before={
                <Older
                  older={older}
                  show={blocks.length > 0}
                  onLoad={() => loadOlder()}
                  problem={ready && !unloaded ? (view.error ?? (began ? before.error : null)) : null}
                  onDismiss={() => {
                    controller.clearError();
                    before.clearError();
                  }}
                />
              }
              passages={[
                ...(began ? [...before.passages, <Passage key={goesOnHere.key} p={goesOnHere} who={null} working={false} comes={false} />] : []),
                ...passages.map((p, i) => (
                  <Passage key={p.key} p={p} who={speaksIn(passages, i, session?.agent)} working={running && i === said.length - 1} comes={fresh.has(p.key)} />
                )),
              ]}
              after={
                <>
                  {!ready && blocks.length === 0 ? (
                    <div className="py-2">
                      <SkeletonChat />
                      <SlowLine active className="pt-6" />
                    </div>
                  ) : null}
                  {unloaded ? <NotLoaded why={view.error} onAgain={() => void controller.again()} /> : null}
                  {ready && !unloaded && blocks.length === 0 && placed.chat.length === 0 && !trust && goesOnHere === null ? <NoMessages /> : null}
                  {/* Until the newest page is in, the page cannot tell which open requests it holds. */}
                  {detail && ready ? <PendingInputs detail={detail} blocks={blocks} loaded={controller.loadedRequestIds()} /> : null}
                  {trust ? (
                    <div className="py-2">
                      <TrustQuestion sessionId={sessionId} card={trust} agent={session ? agentNext(session) : undefined} />
                    </div>
                  ) : null}
                  {ready && session?.state === "idle" && !running && blocks.some((b) => b.kind === "assistant" && !b.live) ? <FirstReply /> : null}
                </>
              }
            />
          </PictureResolver.Provider>
        </LinkResolver.Provider>
      </Here.Provider>
      {/* What stands in the box, so how high it is, comes with the session: one that is new to this browser shows it then. */}
      <div className="dock" data-unknown={(!session && !ready) || undefined}>
        <Composer
          sessionId={sessionId}
          session={session}
          server={on?.kind === "server" ? on : null}
          detail={detail}
          running={running}
          last={last?.key ?? null}
          refusal={refusal}
          onSent={() => requestAnimationFrame(() => control.current?.toEnd())}
          top={
            <>
              <StateLine working={working} agent={session?.agent} words={elsewhere} now={nowOf(working, blocks, detail)} plan={running ? planOf(blocks) : null} on={on?.name ?? null} />
              {/* At once with the box, from what the list knows. The trust of a folder has a card, which comes with the messages. */}
              {session?.agentChange ? <ChangeBanner s={session} machines={machines} look={QUIET} /> : null}
              {session && !changing && !trust && (ready || session.pausedReason !== "trust_needed") ? <BoxBanner s={session} machines={machines} /> : null}
              {session?.attached && !session.attached.wrapped && !running ? (
                <p className="box-note">
                  Open in a terminal on <RemoteText text={on?.name ?? "your computer"} />. What you send waits until that terminal closes.
                </p>
              ) : null}
              <SessionNotes sessionId={sessionId} />
              {/* While its server stops, nothing would go now: cutting the reply sends none of them. */}
              <QueueRows sessionId={sessionId} rows={placed.queue} running={running && !waits && on?.state !== "stopping"} turn={turn} />
            </>
          }
        />
      </div>
      {asked && session ? <ChangeAgentSheet s={session} agent={asked} machines={machines} onClose={() => askAgent(sessionId, null)} /> : null}
      {over ? (
        <div className="drop">
          <span>Drop it to send it along</span>
        </div>
      ) : null}
    </div>
  );
}
