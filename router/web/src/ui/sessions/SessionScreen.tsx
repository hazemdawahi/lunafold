import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Cloud, Ellipsis, Laptop } from "lucide-react";
import { MODE_NOT_CHANGED_TITLE, type ElicitationRequestedData, type PermissionRequestedData, type SessionDetail, type SessionSummary, type TrustCard } from "../../contract.ts";
import { sessionsApi } from "../../api/routes.ts";
import { LinkResolver } from "../../render/Markdown.tsx";
import { RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import type { ViewBlock } from "../../state/chatView.ts";
import { docParam, docRefOf } from "../../state/docLinks.ts";
import { openSession } from "../../state/sessionDeps.ts";
import { canRetry, errorText, movesAtTurnEnd, newKeyCommand, pausedText, sessionTitle } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { trustText, trustTitle } from "../../state/trustCard.ts";
import { workingNow } from "../../state/working.ts";
import { useSpaces } from "../hooks.ts";
import { ActionButton, Spinner } from "../kit.tsx";
import { href } from "../router.ts";
import { HEADER_ICON, ScreenHeader } from "../shell/ScreenHeader.tsx";
import { ChatBlock } from "./ChatBlock.tsx";
import { Composer, QueueList } from "./Composer.tsx";
import { ElicitationCard } from "./ElicitationCard.tsx";
import { ModePicker } from "./ModePicker.tsx";
import { PermissionCard } from "./PermissionCard.tsx";
import { cancelTurn, isTurnRunning, retrySession, SessionMenu, switchNow, switchToLaptop } from "./SessionActions.tsx";
import { SessionChip } from "./SessionChip.tsx";
import { TrustButton } from "./TrustButton.tsx";
import { WorkingLine } from "./WorkingLine.tsx";
import { Button, buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// One open session: its header with the mode, the messages, the working line and the prompt box.

const BANNER_TONE = {
  warn: "border-amber-600/35 bg-amber-500/10 dark:border-brand-gold/35 dark:bg-brand-gold/[0.07]",
  error: "border-destructive/40 bg-destructive/10",
  info: "border-brand-violet/30 bg-brand-violet/[0.07] dark:border-brand-lilac/30 dark:bg-brand-violet/[0.12]",
};
const BANNER_BUTTON = cn(buttonVariants({ variant: "outline", size: "sm" }), "min-h-9 rounded-full bg-background/60");

function Banner({ tone, role, children, actions }: { tone: keyof typeof BANNER_TONE; role?: "status" | "alert"; children: ReactNode; actions?: ReactNode }) {
  return (
    <div data-slot="session-banner" role={role} className={cn("flex flex-col gap-2.5 rounded-2xl border px-3.5 py-3 text-sm leading-relaxed sm:flex-row sm:items-center sm:justify-between", BANNER_TONE[tone])}>
      <div className="min-w-0">{children}</div>
      {actions ? <div className="flex shrink-0 flex-wrap gap-2">{actions}</div> : null}
    </div>
  );
}

/**
 * D-348: the prompt waits for the owner to trust the folder. It stands at the end of the chat, as a question of the agent
 * does. After the tap, or when another screen was first, the router sends the session again.
 */
function TrustQuestion({ sessionId, card }: { sessionId: string; card: TrustCard }) {
  const spaces = useSpaces();
  return (
    <Banner
      tone="warn"
      role="status"
      actions={<TrustButton size="sm" className="min-h-9 rounded-full" card={card} trust={(listedAt) => sessionsApi.trustSession(sessionId, listedAt)} reload={() => undefined} />}
    >
      <strong className="font-semibold">
        <RemoteText text={trustTitle(card, spaces)} />
      </strong>{" "}
      <RemoteText text={trustText(card)} />
    </Banner>
  );
}

function StateBanner({ s }: { s: SessionSummary }) {
  const status = useStore(app, (st) => st.status);
  const machineStopped = status?.machine.state === "stopped";
  const toLaptop =
    s.canSwitchToLaptop === true ? (
      <ActionButton className={BANNER_BUTTON} onClick={() => switchToLaptop(s)}>
        Switch to laptop
      </ActionButton>
    ) : null;
  if (s.state === "paused") {
    return (
      <Banner
        tone="warn"
        role="status"
        actions={
          canRetry(s) ? (
            <ActionButton className={BANNER_BUTTON} onClick={() => retrySession(s.sessionId)}>
              Retry
            </ActionButton>
          ) : (
            toLaptop
          )
        }
      >
        <strong className="font-semibold">Paused.</strong> {pausedText(s.pausedReason, newKeyCommand(s, status))}
      </Banner>
    );
  }
  if (s.state === "error") {
    return (
      <Banner
        tone="error"
        role="alert"
        actions={
          <ActionButton className={BANNER_BUTTON} onClick={() => retrySession(s.sessionId)}>
            Retry
          </ActionButton>
        }
      >
        <strong className="font-semibold">Stopped by an error.</strong> {errorText(s.errorReason, s.errorMessage)}
      </Banner>
    );
  }
  // A move waiting for the reply to end (stream.md §7.1): the session reads as handoff while its lease is revoked.
  if (s.switchAtTurnEnd === true) {
    return (
      <Banner
        tone="info"
        role="status"
        actions={
          <ActionButton className={BANNER_BUTTON} onClick={() => switchNow(s)}>
            Stop and switch now
          </ActionButton>
        }
      >
        Moving to your laptop when this reply ends.
      </Banner>
    );
  }
  if (movesAtTurnEnd(s)) return <Banner tone="info">Moving to the cloud machine when this reply ends.</Banner>;
  if (s.state === "handoff") {
    // While the lease is revoked, `where` still names the side the session leaves (handoff.md §2); else it starts there.
    if (s.lease?.status === "revoking") return <Banner tone="info">Moving the session to {s.where === "cloud" ? "your laptop" : "the cloud machine"}…</Banner>;
    return <Banner tone="info">Starting on {s.where === "cloud" ? "the cloud machine" : "your laptop"}…</Banner>;
  }
  // modes.md §4.1 (D-129): the session stays on the cloud machine until the owner switches it.
  if (toLaptop && (s.state === "idle" || isTurnRunning(s))) {
    return (
      <Banner tone="info" role="status" actions={toLaptop}>
        <strong className="font-semibold">{isTurnRunning(s) ? "Working on the cloud machine." : "On the cloud machine."}</strong> It stays there until you switch it to your laptop.
        {machineStopped ? " The cloud machine is stopped; your next prompt starts it." : null}
      </Banner>
    );
  }
  return null;
}

/**
 * Open requests whose `*.requested` event is outside the loaded history still need an answer. A request whose event is
 * loaded is the chat's to show, also while its block waits for the next frame's render: a card shown here meanwhile
 * would be replaced by the chat's own card a frame later.
 */
function PendingInputs({ detail, blocks, loaded, session }: { detail: SessionDetail; blocks: ViewBlock[]; loaded: Set<string>; session: SessionSummary }) {
  const shown = new Set<string>(loaded);
  for (const b of blocks) {
    if (b.kind === "permission" || b.kind === "elicitation") shown.add(b.requested.requestId);
  }
  const perms = (detail.permissions ?? []).filter((p) => !shown.has(p.requestId));
  const elics = (detail.elicitations ?? []).filter((p) => !shown.has(p.requestId));
  if (perms.length === 0 && elics.length === 0) return null;
  return (
    <>
      {perms.map((p) => {
        const requested: PermissionRequestedData = { requestId: p.requestId, toolCall: p.toolCall, options: p.options, source: "acp" };
        return <PermissionCard key={p.requestId} sessionId={detail.sessionId} session={session} requested={requested} resolved={null} />;
      })}
      {elics.map((e) => {
        const requested: ElicitationRequestedData = { requestId: e.requestId, message: e.message, requestedSchema: e.requestedSchema, toolCallId: e.toolCallId };
        return <ElicitationCard key={e.requestId} sessionId={detail.sessionId} requested={requested} resolved={null} />;
      })}
    </>
  );
}

function Hint({ children }: { children: ReactNode }) {
  return <div className="px-4 py-12 text-center text-[15px] text-muted-foreground">{children}</div>;
}

export function SessionScreen({ sessionId }: { sessionId: string }) {
  const controller = useMemo(() => openSession(sessionId), [sessionId]);
  useEffect(() => () => controller.stop(), [controller]);
  const view = useStore(controller.store, (s) => s);
  const summary = useStore(app, (s) => s.sessions[sessionId] ?? null);
  const session: SessionSummary | null = view.detail ?? summary;
  const trust = view.detail?.trust;
  const spaces = useSpaces();
  const [menu, setMenu] = useState(false);
  const working = workingNow(session, view.blocks, view.activity, view.terminalLines);
  // The device's word when it refused a mode change (files-api.md §10.9): the picker points to it.
  const refusal = useMemo(() => {
    for (let i = view.blocks.length - 1; i >= 0; i--) {
      const b = view.blocks[i]!;
      if (b.kind === "notice" && b.title === MODE_NOT_CHANGED_TITLE) return { key: b.key, text: b.description };
    }
    return null;
  }, [view.blocks]);

  // A file the agent names opens beside the chat (state/docLinks.ts): relative paths start at the session's folder.
  const spaceId = session?.spaceId ?? null;
  const cwd = session?.cwd ?? "";
  const openFile = useMemo(() => {
    const base = spaceId ? { spaceId, dir: cwd } : null;
    return (target: string) => {
      const ref = docRefOf(target, base, spaces);
      return ref ? href(["s", sessionId], { doc: docParam(ref) }) : null;
    };
  }, [spaceId, cwd, spaces, sessionId]);

  const scroller = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const anchor = useRef<{ height: number; top: number } | null>(null);

  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    if (anchor.current) {
      el.scrollTop = anchor.current.top + (el.scrollHeight - anchor.current.height);
      anchor.current = null;
    } else if (stick.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [view.blocks, view.detail?.permissions?.length, view.detail?.elicitations?.length, trust?.listedAt, working?.kind]);

  // The room for the messages changes without a new message too: the keyboard opens, the prompt box grows, a file
  // opens beside the chat. A chat that showed its newest message keeps showing it.
  useEffect(() => {
    const el = scroller.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const keep = new ResizeObserver(() => {
      if (stick.current && !anchor.current) el.scrollTop = el.scrollHeight;
    });
    keep.observe(el);
    if (el.firstElementChild) keep.observe(el.firstElementChild);
    return () => keep.disconnect();
  }, []);

  const loadOlder = async () => {
    const el = scroller.current;
    if (el) anchor.current = { height: el.scrollHeight, top: el.scrollTop };
    await controller.loadOlder();
  };

  if (view.phase === "not_found") {
    return (
      <div className="flex min-h-0 min-w-0 flex-1 flex-col bg-background text-foreground">
        <ScreenHeader backHref="#/" title="Session" />
        <Hint>This session does not exist anymore.</Hint>
      </div>
    );
  }

  const title = session ? sessionTitle(session) : "Session";
  const Where = session?.where === "cloud" ? Cloud : Laptop;
  return (
    <div data-slot="session-screen" className="flex min-h-0 min-w-0 flex-1 flex-col bg-background text-foreground">
      <ScreenHeader
        backHref="#/"
        title={<RemoteText text={title} />}
        sub={
          session ? (
            <>
              <SessionChip s={session} showIdle />
              {session.where === "cloud" || session.where === "laptop" ? (
                <span className="flex min-w-0 items-center gap-1">
                  <Where aria-hidden="true" className="size-3.5 shrink-0" />
                  <span className="truncate">{session.where === "cloud" ? "cloud machine" : "your laptop"}</span>
                </span>
              ) : null}
            </>
          ) : null
        }
      >
        {session ? <ModePicker session={view.detail ?? session} refusal={refusal} /> : null}
        {session ? (
          <Button variant="ghost" size="icon-lg" className={cn(HEADER_ICON, "shrink-0")} aria-label="Session actions" onClick={() => setMenu(true)}>
            <Ellipsis className="size-5" />
          </Button>
        ) : null}
      </ScreenHeader>
      <div
        ref={scroller}
        data-slot="chat-scroll"
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain"
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        <div className="mx-auto flex w-full max-w-3xl flex-col gap-3 px-3 pt-4 pb-2 pr-[calc(env(safe-area-inset-right)+0.75rem)] pl-[calc(env(safe-area-inset-left)+0.75rem)] md:px-6">
          {view.older === "more" && view.blocks.length > 0 ? (
            <div className="text-center">
              <Button variant="outline" size="sm" className="rounded-full" onClick={() => void loadOlder()}>
                Load earlier messages
              </Button>
            </div>
          ) : view.older === "loading" ? (
            <div className="text-center">
              <Spinner />
            </div>
          ) : view.older === "purged" ? (
            <div className="px-2 text-center text-xs text-muted-foreground">Older messages were removed after the retention period.</div>
          ) : null}
          {view.error ? (
            <div role="alert" className="flex flex-col gap-2.5 rounded-2xl border border-destructive/40 bg-destructive/10 px-3.5 py-3 text-sm sm:flex-row sm:items-center sm:justify-between">
              <div className="min-w-0">{view.error}</div>
              <Button variant="outline" size="sm" className="min-h-9 shrink-0 rounded-full bg-background/60" onClick={() => controller.clearError()}>
                Dismiss
              </Button>
            </div>
          ) : null}
          {session && !trust ? <StateBanner s={session} /> : null}
          {view.phase === "loading" ? (
            <Hint>
              <Spinner />
            </Hint>
          ) : view.blocks.length === 0 && view.phase === "ready" ? (
            <Hint>No messages yet. Send the first prompt below.</Hint>
          ) : null}
          <LinkResolver.Provider value={openFile}>
            {/* The messages are this element's children in order; in the layout they are rows of the column above. */}
            <div data-slot="chat" className="contents">
              {view.blocks.map((b) => (
                <ChatBlock key={b.key} b={b} sessionId={sessionId} session={session} />
              ))}
              {/* Until the newest page is in, the page cannot tell which open requests it holds. */}
              {view.detail && session && view.phase !== "loading" ? (
                <PendingInputs detail={view.detail} blocks={view.blocks} loaded={controller.loadedRequestIds()} session={session} />
              ) : null}
            </div>
          </LinkResolver.Provider>
          {trust ? <TrustQuestion sessionId={sessionId} card={trust} /> : null}
          <WorkingLine working={working} runner={session?.runnerDeviceId ?? null} />
        </div>
      </div>
      <div className="shrink-0 pt-1 pb-[calc(env(safe-area-inset-bottom)+0.75rem)]">
        <div className="mx-auto w-full max-w-3xl px-3 pr-[calc(env(safe-area-inset-right)+0.75rem)] pl-[calc(env(safe-area-inset-left)+0.75rem)] md:px-6">
          {view.detail ? <QueueList sessionId={sessionId} queue={view.detail.queue ?? []} /> : null}
          <Composer sessionId={sessionId} detail={view.detail} onStop={session && isTurnRunning(session) ? () => cancelTurn(sessionId) : null} />
        </div>
      </div>
      {menu && session ? <SessionMenu s={session} onClose={() => setMenu(false)} /> : null}
    </div>
  );
}
