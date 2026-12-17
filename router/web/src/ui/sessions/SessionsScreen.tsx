import { useMemo, useState } from "preact/hooks";
import type { SessionSummary } from "../../contract.ts";
import { sessionsApi } from "../../api/routes.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, loadSessions } from "../../state/app.ts";
import { mergeSessionsPage, sessionTitle, sortedSessions, STATE_LABEL } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton, Empty, ErrorBanner, Icon, Pill, Spinner, TopBar, useAsync } from "../kit.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { href } from "../router.ts";
import { NewSessionSheet } from "./NewSessionSheet.tsx";

function SessionRow({ s, now, spaceName }: { s: SessionSummary; now: number; spaceName: string | null }) {
  return (
    <a class="list-item" href={href(["s", s.sessionId])}>
      <span class="file-icon" aria-hidden="true">
        <Icon name={s.where === "cloud" ? "cloud" : "laptop"} size={20} />
      </span>
      <span class="main">
        <span class="title">
          <RemoteText text={sessionTitle(s)} />
        </span>
        <span class="meta">
          {relativeTime(s.lastActivityAt, now)}
          {spaceName ? (
            <>
              {" · "}
              <RemoteText text={spaceName} />
            </>
          ) : null}
          {s.cwd ? (
            <>
              {" · "}
              <RemoteText text={s.cwd} />
            </>
          ) : null}
        </span>
      </span>
      {s.pendingInputs > 0 ? <Pill kind="awaiting_permission">{s.pendingInputs} waiting</Pill> : s.state !== "idle" ? <Pill kind={s.state}>{STATE_LABEL[s.state] ?? s.state}</Pill> : null}
    </a>
  );
}

function ArchivedList({ now }: { now: number }) {
  const spaces = useSpaces();
  const res = useAsync(() => sessionsApi.list({ archived: true, limit: 200 }), []);
  if (res.loading && !res.data) return <Empty>{<Spinner />}</Empty>;
  if (res.error) return <ErrorBanner error={res.error} onRetry={res.reload} />;
  const list = sortedSessions(mergeSessionsPage({}, res.data?.sessions ?? []), { archived: true });
  if (list.length === 0) return <Empty>No archived sessions.</Empty>;
  return (
    <div class="list">
      {list.map((s) => (
        <SessionRow key={s.sessionId} s={s} now={now} spaceName={spaces.length > 1 ? (spaces.find((x) => x.spaceId === s.spaceId)?.name ?? null) : null} />
      ))}
    </div>
  );
}

export function SessionsScreen() {
  const sessions = useStore(app, (s) => s.sessions);
  const loaded = useStore(app, (s) => s.sessionsLoaded);
  const spaces = useSpaces();
  const now = useNow();
  const [archived, setArchived] = useState(false);
  const [spaceId, setSpaceId] = useState<string | null>(null);
  const [creating, setCreating] = useState(false);
  const list = useMemo(() => sortedSessions(sessions, { archived: false, spaceId }), [sessions, spaceId]);
  const waiting = list.filter((s) => s.pendingInputs > 0 || s.state === "awaiting_permission");
  const rest = list.filter((s) => !waiting.includes(s));
  const spaceName = (id: string) => (spaces.length > 1 ? (spaces.find((x) => x.spaceId === id)?.name ?? null) : null);

  return (
    <div class="screen">
      <TopBar
        title="Sessions"
        right={
          <>
            <ActionButton class="icon-btn" label="Refresh" onClick={loadSessions}>
              <Icon name="refresh" />
            </ActionButton>
            <button class="icon-btn" aria-label="New session" onClick={() => setCreating(true)}>
              <Icon name="plus" />
            </button>
          </>
        }
      />
      <div class="content">
        <div class="segmented" role="group" aria-label="Which sessions" style={{ marginBottom: "12px" }}>
          <button aria-pressed={!archived} onClick={() => setArchived(false)}>
            Active
          </button>
          <button aria-pressed={archived} onClick={() => setArchived(true)}>
            Archived
          </button>
        </div>
        {spaces.length > 1 && !archived ? (
          <div class="row-actions">
            <button class={spaceId === null ? "btn small primary" : "btn small"} onClick={() => setSpaceId(null)}>
              All spaces
            </button>
            {spaces.map((sp) => (
              <button key={sp.spaceId} class={spaceId === sp.spaceId ? "btn small primary" : "btn small"} onClick={() => setSpaceId(sp.spaceId)}>
                <RemoteText text={sp.name} />
              </button>
            ))}
          </div>
        ) : null}
        {archived ? (
          <ArchivedList now={now} />
        ) : !loaded ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : list.length === 0 ? (
          <Empty>
            No sessions yet.
            <div style={{ marginTop: "12px" }}>
              <button class="btn primary" onClick={() => setCreating(true)}>
                Start a session
              </button>
            </div>
          </Empty>
        ) : (
          <>
            {waiting.length ? (
              <>
                <div class="section-title">Needs your answer</div>
                <div class="list">
                  {waiting.map((s) => (
                    <SessionRow key={s.sessionId} s={s} now={now} spaceName={spaceName(s.spaceId)} />
                  ))}
                </div>
              </>
            ) : null}
            {rest.length ? (
              <>
                {waiting.length ? <div class="section-title">Recent</div> : null}
                <div class="list">
                  {rest.map((s) => (
                    <SessionRow key={s.sessionId} s={s} now={now} spaceName={spaceName(s.spaceId)} />
                  ))}
                </div>
              </>
            ) : null}
          </>
        )}
      </div>
      {creating ? <NewSessionSheet onClose={() => setCreating(false)} defaultSpaceId={spaceId ?? undefined} /> : null}
    </div>
  );
}
