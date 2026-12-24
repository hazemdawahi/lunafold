import { useMemo, useState, type ReactNode } from "react";
import { ChevronRight, CircleCheck, CircleDashed, Cloud, Laptop, Plus, RefreshCw } from "lucide-react";
import type { SessionRequest, SessionSummary } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, loadSessions } from "../../state/app.ts";
import { mergeSessionsPage, needsOwner, requestNeedsOwner, sessionTitle, sortedSessions, STATE_LABEL } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton, Spinner, useAsync } from "../kit.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { PhoneCard } from "../notifications/Notifications.tsx";
import { href } from "../router.ts";
import { HEADER_ICON, ScreenHeader } from "../shell/ScreenHeader.tsx";
import { NewSessionSheet } from "./NewSessionSheet.tsx";
import { Chip, COMPACT_CHIP, SessionChip } from "./SessionChip.tsx";
import { whereText } from "./where.ts";
import { Button, buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// The Sessions screen (files-api.md §10.1): what needs an answer first, then the rest by last activity.
//
// On a phone it is the way to a session: a list of cards. Beside the sidebar, which lists the sessions too, it is the
// overview the sidebar has no room for: what waits for an answer, and for every session where it runs, its folder,
// when it was last active and its state, in lines of one table that use the width. It is also the only place for the
// archived sessions and the choice of one workspace, and the only list while the sidebar is a strip of icons.
//
// One tree for every width. The table is a matter of how wide the list itself is (a container query, classes with
// `@2xl:` and `@4xl:`), not the window: with the sidebar open a laptop's list is narrower than a tablet's.

const FOCUS = "outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50";

/** A list of sessions: cards under each other, and from 42rem of width the lines of one table. */
const LIST = "flex flex-col gap-2 @2xl:gap-0 @2xl:overflow-hidden @2xl:rounded-2xl @2xl:border @2xl:bg-card @2xl:shadow-xs dark:@2xl:shadow-none";
const ROW = [
  "flex min-h-16 items-center gap-3 rounded-2xl border bg-card px-3.5 py-3 shadow-xs transition-colors hover:bg-accent/60 active:bg-accent dark:shadow-none",
  // A table line: the session, where it runs, its state, and a mark that the line opens.
  "@2xl:grid @2xl:min-h-[3.75rem] @2xl:grid-cols-[minmax(0,1fr)_12.5rem_6.5rem_1rem] @2xl:gap-4 @2xl:rounded-none @2xl:border-0 @2xl:border-b @2xl:bg-transparent @2xl:px-4 @2xl:py-2.5 @2xl:shadow-none @2xl:last:border-b-0",
  // The table clips what stands out of it, so the ring is drawn inside the line.
  "@2xl:focus-visible:ring-inset",
  // With more room the last activity has a column of its own, and the room is shared so that no column stands far
  // from the session it belongs to.
  "@4xl:grid-cols-[minmax(0,1.6fr)_minmax(11rem,1fr)_8rem_6.5rem_1rem]",
  FOCUS,
].join(" ");
const CELL = "truncate text-sm leading-5 text-muted-foreground";
/** The tile at the start of a line. */
const MARK = "grid size-10 shrink-0 place-items-center rounded-xl border border-brand-violet/25 bg-brand-violet/10 text-brand-violet-deep dark:border-brand-lilac/30 dark:bg-brand-violet/15 dark:text-[#c3b4ff]";

function SessionRow({ s, now, spaceName }: { s: SessionSummary; now: number; spaceName: string | null }) {
  const Where = s.where === "cloud" ? Cloud : Laptop;
  // `now` ticks every 30 s: a session active since the last tick was active just now, not "in a moment".
  const active = relativeTime(s.lastActivityAt, Math.max(now, s.lastActivityAt));
  return (
    <a data-slot="session-row" href={href(["s", s.sessionId])} className={ROW}>
      <span className="flex min-w-0 flex-1 items-center gap-3">
        <span aria-hidden="true" className={MARK}>
          {s.where === "none" ? (
            // On no machine. In the table, beside the words that say so, the mark names no machine either. The card
            // has no words for it and keeps the laptop, as the sidebar does.
            <>
              <Laptop className="size-5 @2xl:hidden" />
              <CircleDashed className="hidden size-5 @2xl:block" />
            </>
          ) : (
            <Where className="size-5" />
          )}
        </span>
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[15px] leading-5 font-semibold">
            <RemoteText text={sessionTitle(s)} />
          </span>
          {/* Under the title: in a card its state, which there leaves the title the card's width (the table has a
              column for it); when it was last active (until that has its column), the workspace and the folder. */}
          <span className={cn("mt-0.5 flex min-w-0 items-center gap-1.5", !spaceName && !s.cwd && "@4xl:hidden")}>
            <SessionChip s={s} countWaiting className={cn(COMPACT_CHIP, "shrink-0 @2xl:hidden")} />
            <span className="block min-w-0 truncate text-[13px] leading-5 text-muted-foreground">
              <span className="@4xl:hidden">{active}</span>
              {spaceName ? (
                <>
                  <span className="@4xl:hidden">{" · "}</span>
                  <RemoteText text={spaceName} />
                </>
              ) : null}
              {s.cwd ? (
                <>
                  <span className={spaceName ? undefined : "@4xl:hidden"}>{" · "}</span>
                  <RemoteText text={s.cwd} />
                </>
              ) : null}
            </span>
          </span>
        </span>
      </span>
      <span data-slot="session-where" className={cn(CELL, "hidden @2xl:block")}>
        {whereText(s)}
      </span>
      <span data-slot="session-active" className={cn(CELL, "hidden @4xl:block")}>
        {active}
      </span>
      {/* The state's column of the table; a card shows the state under its title. */}
      <span className="hidden @2xl:flex @2xl:justify-end">
        <SessionChip s={s} countWaiting />
      </span>
      <ChevronRight aria-hidden="true" className="hidden size-4 text-muted-foreground @2xl:block" />
    </a>
  );
}

/**
 * A new session that waits (files-api.md §10.3), for the owner, as for a folder's trust or a sign-in, or for its device,
 * or that could not start: the line opens the question, or what is wrong.
 */
function RequestRow({ r, now, spaceName }: { r: SessionRequest; now: number; spaceName: string | null }) {
  const place = r.cwd || spaceName;
  const asked = relativeTime(r.updatedAt, Math.max(now, r.updatedAt));
  const [tone, state] =
    r.state === "failed" ? (["red", STATE_LABEL.error] as const) : requestNeedsOwner(r) ? (["gold", STATE_LABEL.awaiting_permission] as const) : (["muted", STATE_LABEL.paused] as const);
  return (
    <button type="button" data-slot="request-row" className={cn(ROW, "w-full text-left")} onClick={() => app.set({ openRequest: r })}>
      <span className="flex min-w-0 flex-1 items-center gap-3">
        <span aria-hidden="true" className={MARK}>
          <Plus className="size-5" />
        </span>
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[15px] leading-5 font-semibold">
            New session
            {place ? (
              <>
                {" in "}
                <RemoteText text={place} />
              </>
            ) : null}
          </span>
          <span className="mt-0.5 flex min-w-0 items-center gap-1.5">
            <Chip tone={tone} className={cn(COMPACT_CHIP, "shrink-0 @2xl:hidden")}>
              {state}
            </Chip>
            <span className="block min-w-0 truncate text-[13px] leading-5 text-muted-foreground @4xl:hidden">{asked}</span>
          </span>
        </span>
      </span>
      <span className={cn(CELL, "hidden @2xl:block")} />
      <span className={cn(CELL, "hidden @4xl:block")}>{asked}</span>
      <span className="hidden @2xl:flex @2xl:justify-end">
        <Chip tone={tone}>{state}</Chip>
      </span>
      <ChevronRight aria-hidden="true" className="hidden size-4 text-muted-foreground @2xl:block" />
    </button>
  );
}

function Hint({ children }: { children: ReactNode }) {
  return <div className="px-4 py-12 text-center text-[15px] text-muted-foreground">{children}</div>;
}

function SectionTitle({ gold = false, className, children }: { gold?: boolean; className?: string; children: ReactNode }) {
  return <h2 className={cn("px-1 text-xs font-semibold tracking-[0.12em] uppercase", gold ? "text-amber-700 dark:text-brand-gold" : "text-muted-foreground", className)}>{children}</h2>;
}

function ArchivedList({ now }: { now: number }) {
  const spaces = useSpaces();
  const res = useAsync(() => sessionsApi.list({ archived: true, limit: 200 }), []);
  if (res.loading && !res.data) {
    return (
      <Hint>
        <Spinner />
      </Hint>
    );
  }
  if (res.error) {
    return (
      <div role="alert" className="rounded-2xl border border-destructive/40 bg-destructive/10 px-4 py-3 text-sm">
        {describeError(res.error)}
        <div className="mt-2">
          <Button variant="outline" size="sm" onClick={res.reload}>
            Try again
          </Button>
        </div>
      </div>
    );
  }
  const list = sortedSessions(mergeSessionsPage({}, res.data?.sessions ?? []), { archived: true });
  if (list.length === 0) return <Hint>No archived sessions.</Hint>;
  return (
    <div data-slot="session-list" className={LIST}>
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
  const requests = useStore(app, (s) => s.requests).filter((r) => spaceId === null || r.spaceId === spaceId);
  const asked = requests.filter(requestNeedsOwner);
  const waiting = list.filter((s) => needsOwner(s) || s.state === "awaiting_permission");
  const rest = list.filter((s) => !waiting.includes(s));
  const spaceName = (id: string) => (spaces.length > 1 ? (spaces.find((x) => x.spaceId === id)?.name ?? null) : null);
  const requestRow = (r: SessionRequest) => <RequestRow key={r.requestId} r={r} now={now} spaceName={spaces.find((x) => x.spaceId === r.spaceId)?.name ?? null} />;
  const pick = "min-h-9 rounded-full border px-3.5 text-sm font-medium transition-colors aria-pressed:border-transparent aria-pressed:bg-primary aria-pressed:text-primary-foreground";

  return (
    <div data-slot="sessions-screen" className="flex min-h-0 min-w-0 flex-1 flex-col bg-background text-foreground">
      <ScreenHeader title="Sessions">
        <ActionButton className={cn(buttonVariants({ variant: "ghost", size: "icon-lg" }), HEADER_ICON)} label="Refresh" onClick={loadSessions}>
          <RefreshCw className="size-[18px]" />
        </ActionButton>
        {/* From 768 px the sidebar beside this screen has the New session button, open or as a strip of icons. */}
        <Button size="icon-lg" className={cn(HEADER_ICON, "rounded-full md:hidden")} aria-label="New session" onClick={() => setCreating(true)}>
          <Plus className="size-5" />
        </Button>
      </ScreenHeader>
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div data-slot="sessions-content" className="@container mx-auto flex w-full max-w-2xl flex-col gap-4 px-3 pt-4 pb-8 pl-[calc(env(safe-area-inset-left)+0.75rem)] md:max-w-6xl md:px-6 md:pt-5">
          <PhoneCard />
          <div className="flex flex-col gap-4 @2xl:flex-row @2xl:flex-wrap @2xl:items-center @2xl:gap-x-4 @2xl:gap-y-3">
            <div role="group" aria-label="Which sessions" className="grid grid-cols-2 gap-1 rounded-2xl bg-muted p-1 @2xl:w-64 @2xl:shrink-0">
              {[false, true].map((a) => (
                <button
                  key={String(a)}
                  type="button"
                  aria-pressed={archived === a}
                  onClick={() => setArchived(a)}
                  className={cn("min-h-10 rounded-xl text-sm font-semibold text-muted-foreground transition-colors aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-sm @2xl:min-h-9", FOCUS)}
                >
                  {a ? "Archived" : "Active"}
                </button>
              ))}
            </div>
            {spaces.length > 1 && !archived ? (
              <div role="group" aria-label="Workspace" className="flex flex-wrap gap-2">
                <button type="button" aria-pressed={spaceId === null} className={cn(pick, FOCUS)} onClick={() => setSpaceId(null)}>
                  All spaces
                </button>
                {spaces.map((sp) => (
                  <button key={sp.spaceId} type="button" aria-pressed={spaceId === sp.spaceId} className={cn(pick, FOCUS)} onClick={() => setSpaceId(sp.spaceId)}>
                    <RemoteText text={sp.name} />
                  </button>
                ))}
              </div>
            ) : null}
          </div>
          {archived ? (
            <ArchivedList now={now} />
          ) : !loaded ? (
            <Hint>
              <Spinner />
            </Hint>
          ) : list.length + requests.length === 0 ? (
            <Hint>
              No sessions yet.
              <div className="mt-4">
                <Button onClick={() => setCreating(true)}>Start a session</Button>
              </div>
            </Hint>
          ) : (
            <>
              {waiting.length + asked.length ? (
                <section data-slot="sessions-waiting" className="flex flex-col gap-2">
                  <SectionTitle gold>Needs your answer</SectionTitle>
                  <div data-slot="session-list" className={cn(LIST, "@2xl:border-amber-600/35 dark:@2xl:border-brand-gold/35")}>
                    {asked.map(requestRow)}
                    {waiting.map((s) => (
                      <SessionRow key={s.sessionId} s={s} now={now} spaceName={spaceName(s.spaceId)} />
                    ))}
                  </div>
                </section>
              ) : (
                // The overview says so when nothing waits. A phone's list starts with its sessions.
                <section data-slot="sessions-waiting" className="hidden flex-col gap-2 @2xl:flex">
                  <SectionTitle>Needs your answer</SectionTitle>
                  <p className="flex items-center gap-2.5 rounded-2xl border border-dashed border-foreground/20 px-4 py-3.5 text-sm text-muted-foreground">
                    <CircleCheck aria-hidden="true" className="size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
                    No session is waiting for you.
                  </p>
                </section>
              )}
              {rest.length + requests.length > asked.length ? (
                <section data-slot="sessions-recent" className="flex flex-col gap-2">
                  <SectionTitle className={waiting.length + asked.length ? undefined : "hidden @2xl:block"}>Recent</SectionTitle>
                  <div data-slot="session-list" className={LIST}>
                    {requests.filter((r) => !requestNeedsOwner(r)).map(requestRow)}
                    {rest.map((s) => (
                      <SessionRow key={s.sessionId} s={s} now={now} spaceName={spaceName(s.spaceId)} />
                    ))}
                  </div>
                </section>
              ) : null}
            </>
          )}
        </div>
      </div>
      {creating ? <NewSessionSheet onClose={() => setCreating(false)} defaultSpaceId={spaceId ?? undefined} /> : null}
    </div>
  );
}
