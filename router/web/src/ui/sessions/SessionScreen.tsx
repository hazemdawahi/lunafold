import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import type { ElicitationRequestedData, PermissionRequestedData, SessionDetail, SessionSummary } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import type { ViewBlock } from "../../state/chatView.ts";
import { openSession } from "../../state/sessionDeps.ts";
import { canRetry, errorText, pausedText, sessionTitle, STATE_LABEL } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton, Icon, Pill, Spinner, TopBar } from "../kit.tsx";
import { ChatBlock } from "./ChatBlock.tsx";
import { Composer, QueueList } from "./Composer.tsx";
import { ElicitationCard } from "./ElicitationCard.tsx";
import { PermissionCard } from "./PermissionCard.tsx";
import { cancelTurn, isTurnRunning, retrySession, SessionMenu, switchNow, switchToLaptop } from "./SessionActions.tsx";

function StateBanner({ s }: { s: SessionSummary }) {
  const machineStopped = useStore(app, (st) => st.status?.machine.state === "stopped");
  if (s.state === "paused") {
    return (
      <div class="banner" role="status">
        <strong>Paused.</strong> {pausedText(s.pausedReason)}
        {canRetry(s) ? (
          <div class="actions">
            <ActionButton class="btn small" onClick={() => retrySession(s.sessionId)}>
              Retry
            </ActionButton>
          </div>
        ) : null}
      </div>
    );
  }
  if (s.state === "error") {
    return (
      <div class="banner error" role="alert">
        <strong>Stopped by an error.</strong> {errorText(s.errorReason, s.errorMessage)}
        <div class="actions">
          <ActionButton class="btn small" onClick={() => retrySession(s.sessionId)}>
            Retry
          </ActionButton>
        </div>
      </div>
    );
  }
  // A move waiting for the reply to end (stream.md §7.1): the session reads as handoff while its lease is revoked.
  if (s.switchAtTurnEnd === true) {
    return (
      <div class="banner info" role="status">
        Moving to your laptop when this reply ends.
        <div class="actions">
          <ActionButton class="btn small" onClick={() => switchNow(s)}>
            Stop and switch now
          </ActionButton>
        </div>
      </div>
    );
  }
  if (s.state === "handoff") {
    // While the lease is revoked, `where` still names the side the session leaves (handoff.md §2).
    const to = s.lease?.status === "revoking" ? (s.where === "cloud" ? "laptop" : s.where === "laptop" ? "cloud" : s.where) : s.where;
    return <div class="banner info">Moving the session{to === "cloud" ? " to the cloud machine" : to === "laptop" ? " to your laptop" : ""}…</div>;
  }
  // modes.md §4.1 (D-129): the session stays on the cloud machine until the owner switches it.
  if (s.canSwitchToLaptop === true && (s.state === "idle" || isTurnRunning(s))) {
    return (
      <div class="banner info" role="status">
        <strong>{isTurnRunning(s) ? "Working on the cloud machine." : "On the cloud machine."}</strong> It stays there until you switch it to your laptop.
        {machineStopped ? " The cloud machine is stopped; your next prompt starts it." : null}
        <div class="actions">
          <ActionButton class="btn small" onClick={() => switchToLaptop(s)}>
            Switch to laptop
          </ActionButton>
        </div>
      </div>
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

export function SessionScreen({ sessionId }: { sessionId: string }) {
  const controller = useMemo(() => openSession(sessionId), [sessionId]);
  useEffect(() => () => controller.stop(), [controller]);
  const view = useStore(controller.store, (s) => s);
  const summary = useStore(app, (s) => s.sessions[sessionId] ?? null);
  const session: SessionSummary | null = view.detail ?? summary;
  const [menu, setMenu] = useState(false);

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
  }, [view.blocks, view.detail?.permissions?.length, view.detail?.elicitations?.length]);

  const loadOlder = async () => {
    const el = scroller.current;
    if (el) anchor.current = { height: el.scrollHeight, top: el.scrollTop };
    await controller.loadOlder();
  };

  if (view.phase === "not_found") {
    return (
      <div class="screen">
        <TopBar backHref="#/" title="Session" />
        <div class="content">
          <div class="empty">This session does not exist anymore.</div>
        </div>
      </div>
    );
  }

  const title = session ? sessionTitle(session) : "Session";
  return (
    <div class="screen">
      <TopBar
        backHref="#/"
        title={<RemoteText text={title} />}
        sub={
          session ? (
            <>
              <Pill kind={session.state}>{STATE_LABEL[session.state] ?? session.state}</Pill> {session.where === "cloud" ? "cloud" : session.where === "laptop" ? "laptop" : ""}
            </>
          ) : null
        }
        right={
          <>
            {session && isTurnRunning(session) ? (
              <ActionButton class="icon-btn" label="Stop the reply" onClick={() => cancelTurn(sessionId)}>
                <Icon name="stop" />
              </ActionButton>
            ) : null}
            {session ? (
              <button class="icon-btn" aria-label="Session actions" onClick={() => setMenu(true)}>
                <Icon name="more" />
              </button>
            ) : null}
          </>
        }
      />
      <div
        class="content"
        ref={scroller}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        {view.older === "more" && view.blocks.length > 0 ? (
          <div style={{ textAlign: "center", marginBottom: "10px" }}>
            <button class="btn small" onClick={() => void loadOlder()}>
              Load earlier messages
            </button>
          </div>
        ) : view.older === "loading" ? (
          <div style={{ textAlign: "center" }}>
            <Spinner />
          </div>
        ) : view.older === "purged" ? (
          <div class="notice-line">Older messages were removed after the retention period.</div>
        ) : null}
        {view.error ? (
          <div class="banner error" role="alert">
            {view.error}
            <div class="actions">
              <button class="btn small" onClick={() => controller.clearError()}>
                Dismiss
              </button>
            </div>
          </div>
        ) : null}
        {session ? <StateBanner s={session} /> : null}
        {view.phase === "loading" ? (
          <div class="empty">
            <Spinner />
          </div>
        ) : view.blocks.length === 0 && view.phase === "ready" ? (
          <div class="empty">No messages yet. Send the first prompt below.</div>
        ) : null}
        <div class="chat">
          {view.blocks.map((b) => (
            <ChatBlock key={b.key} b={b} sessionId={sessionId} session={session} />
          ))}
          {/* Until the newest page is in, the page cannot tell which open requests it holds. */}
          {view.detail && session && view.phase !== "loading" ? (
            <PendingInputs detail={view.detail} blocks={view.blocks} loaded={controller.loadedRequestIds()} session={session} />
          ) : null}
        </div>
      </div>
      {view.detail ? <QueueList sessionId={sessionId} queue={view.detail.queue ?? []} /> : null}
      <Composer sessionId={sessionId} detail={view.detail} />
      {menu && session ? <SessionMenu s={session} onClose={() => setMenu(false)} /> : null}
    </div>
  );
}
