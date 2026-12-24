import { useCallback, useEffect, useLayoutEffect, useState, type CSSProperties, type FocusEvent, type PointerEvent, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { Folder, Moon, PlugZap, Plus, Search, Settings } from "lucide-react";
import type { SessionSummary } from "../../contract.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { projectName, projectOf, useProjects, type ProjectView } from "../../state/projects.ts";
import { sessionTitle, sortedSessions } from "../../state/sessions.ts";
import { sessionWords } from "../../state/sessionWords.ts";
import { useStore } from "../../state/store.ts";
import { awayWords, plural, SESSION_CHIP, WORKSPACE } from "../../state/words.ts";
import { PROJECTS_SHOWN } from "../home/tree.ts";
import { goesOn } from "../home/words.ts";
import { useSpaces } from "../hooks.ts";
import { Logo } from "../kit.tsx";
import { slideFrom } from "../motion.ts";
import { useSteady } from "../projects/steady.ts";
import { href } from "../router.ts";
import { WordsChip } from "../shared/Chip.tsx";
import { Shape } from "../shared/Skeletons.tsx";
import { Wordmark } from "../shared/Wordmark.tsx";
import { TABS, useNavBadges } from "./nav.ts";
import { NavCount } from "./NavCount.tsx";
import { part } from "./part.tsx";
import { Button } from "@/components/ui/button";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarRail,
  SidebarTrigger,
} from "@/components/ui/sidebar";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// The sidebar, from 768 px: New session, the three places, and the workspace as a tree: its projects, each with the
// sessions that work, wait or need the owner; Home and a project's page have the others. While Home is open the workspace
// is the page itself, and the tree goes. Collapsed (the start under 1024 px) it is a strip of icons. It is a sibling of the
// screen in the shell (AppShell.tsx), which draws what both stand on, and a download of its own (parts/sidebar.ts): nothing
// a screen needs may live in it.

/** The same in the strip of icons: a square of 44 px in the middle of its 64. */
const IN_STRIP = "group-data-[collapsible=icon]:size-11! group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:gap-0 group-data-[collapsible=icon]:p-0! group-data-[collapsible=icon]:mx-auto";
/** One row of the sidebar: it lights up under the pointer and when it is the open one. */
const ROW = "h-auto gap-3 px-3 py-0 text-muted-foreground transition-colors duration-(--motion-fast) hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 data-[active=true]:text-foreground pointer-coarse:min-h-11";
const LINE = cn(ROW, "min-h-[34px] rounded-[10px] type-quiet [&>svg]:size-[18px]");

/** What a session's row says at its end. One that stopped with an error waits for the owner, as its row on Home says. */
const wordsOf = (s: SessionSummary, machines: readonly Machine[]) => (s.state === "error" ? SESSION_CHIP.needsYou : sessionWords(s, machines).chip);

function SessionLink({ s, machines, active }: { s: SessionSummary; machines: readonly Machine[]; active: boolean }) {
  const words = wordsOf(s, machines);
  // Working and done are the normal ones: the eye gets a word only for the others, a screen reader for each.
  const quiet = words === null || words.tone === "violet" || words.tone === "green" || s.state === "idle";
  const title = sessionTitle(s);
  return (
    <SidebarMenuItem>
      <SidebarMenuButton asChild isActive={active} className={cn(LINE, "pl-[42px] font-normal data-[active=true]:font-normal")}>
        <a data-slot="sidebar-session" href={href(["s", s.sessionId])} aria-current={active ? "page" : undefined}>
          <span data-slot="sidebar-session-title" title={escapeRemote(title)} className="min-w-0 flex-1 truncate">
            <RemoteText text={title} />
          </span>
          <WordsChip words={words} className={cn("shrink-0", quiet && "sr-only")} />
        </a>
      </SidebarMenuButton>
    </SidebarMenuItem>
  );
}

/** A project, and under it the sessions that go on there. */
function ProjectBranch({ p, sessions, machines, sessionId }: { p: ProjectView; sessions: readonly SessionSummary[]; machines: readonly Machine[]; sessionId: string | null }) {
  return (
    <SidebarMenuItem className="not-first:mt-1.5">
      <SidebarMenuButton asChild className={cn(LINE, "font-semibold text-foreground [&>svg]:text-muted-foreground")}>
        <a data-slot="sidebar-project" href={p.href}>
          <Folder aria-hidden="true" strokeWidth={1.8} />
          <span className="min-w-0 flex-1 truncate">
            <RemoteText text={projectName(p)} />
          </span>
        </a>
      </SidebarMenuButton>
      {sessions.length > 0 ? (
        <SidebarMenu className="gap-0">
          {sessions.map((s) => (
            <SessionLink key={s.sessionId} s={s} machines={machines} active={s.sessionId === sessionId} />
          ))}
        </SidebarMenu>
      ) : null}
    </SidebarMenuItem>
  );
}

const Hint = part(() => import("./parts/hint.ts"), (m) => m.Hint, () => null);
const named = (el: EventTarget | null) => (el instanceof Element ? el.closest<HTMLElement>("[data-hint]") : null);

/**
 * One tooltip for the whole sidebar: it names the icon under the mouse, or the one the keyboard is on, by its
 * `data-hint`. A finger needs none, and a click has seen it.
 */
function useHint(side: "right" | "bottom") {
  const [at, setAt] = useState<HTMLElement | null>(null);
  const close = useCallback(() => setAt(null), []);
  // The sidebar folds or unfolds: the icon is elsewhere now, or has its word beside it.
  useEffect(close, [close, side]);
  return {
    hint: at ? <Hint key={at.dataset.hint} at={at} side={side} onGone={close} /> : null,
    onPointerEnter: Hint.preload,
    onPointerOver: (e: PointerEvent) => {
      const to = named(e.target);
      if (e.pointerType !== "touch" && to !== named(e.relatedTarget)) setAt(to);
    },
    onPointerLeave: close,
    onPointerDown: close,
    onFocus: (e: FocusEvent) => e.target.matches(":focus-visible") && setAt(named(e.target)),
    onBlur: close,
  };
}

/** An icon beside the logo: search, the gear. In the strip of icons they stand under each other. */
function Tool({ label, active = false, children, ...props }: { label: string; active?: boolean; children: ReactNode } & ({ href: string } | { onClick: () => void })) {
  const look = cn("size-9 rounded-full text-muted-foreground press hover:text-foreground group-data-[collapsible=icon]:size-11 pointer-coarse:size-11 [&_svg:not([class*='size-'])]:size-[18px] group-data-[collapsible=icon]:[&_svg:not([class*='size-'])]:size-5", active && "bg-accent text-foreground");
  return "href" in props ? (
    <Button asChild variant="ghost" size="icon" className={look}>
      <a href={props.href} data-hint={label} aria-label={label} aria-current={active ? "page" : undefined}>
        {children}
      </a>
    </Button>
  ) : (
    <Button variant="ghost" size="icon" data-hint={label} aria-label={label} className={look} onClick={props.onClick}>
      {children}
    </Button>
  );
}

/** The one machine that is away, if any: the home computer first. In the strip of icons its sign stands alone. */
function Away({ machines, strip }: { machines: readonly Machine[]; strip: boolean }) {
  const away = machines.find((m) => m.kind === "computer" && m.state !== "online") ?? machines.find((m) => m.state === "offline" || m.state === "failed");
  if (!away) return null;
  const Icon = away.state === "asleep" ? Moon : PlugZap;
  const words = awayWords(away.state);
  return (
    <SidebarMenuButton asChild className={cn(ROW, "min-h-10 min-w-0 flex-1 rounded-[12px] type-quiet group-data-[collapsible=icon]:flex-none [&>svg]:size-[19px]", IN_STRIP)}>
      <a data-slot="sidebar-away" data-hint={strip ? `${away.name} ${words}` : undefined} href={href(["machines", away.id])}>
        <Icon aria-hidden="true" strokeWidth={1.8} />
        <span className="min-w-0 truncate group-data-[collapsible=icon]:sr-only">
          <RemoteText text={away.name} /> {words}
        </span>
      </a>
    </SidebarMenuButton>
  );
}

/** Two projects with their sessions, on their way: a project's name and, under it, a session's title each. */
const BONES = [
  ["w-16", "w-36", "w-32"],
  ["w-20", "w-28"],
] as const;

/** The tree with bars instead of names, each as high as its row. */
function TreeWaiting() {
  return (
    <Shape>
      {BONES.map(([project, ...sessions]) => (
        <div key={project} className="not-first:mt-1.5">
          <span className="flex h-[34px] items-center gap-3 px-3">
            <Folder className="size-[18px] shrink-0 text-muted-foreground opacity-50" strokeWidth={1.8} />
            <Skeleton className={cn("h-3", project)} />
          </span>
          {sessions.map((title) => (
            <span key={title} className="flex h-[34px] items-center pl-[42px]">
              <Skeleton className={cn("h-3 opacity-70", title)} />
            </span>
          ))}
        </div>
      ))}
    </Shape>
  );
}

export interface AppSidebarProps {
  /** The place to mark, and the open session. */
  tab: string | null;
  sessionId: string | null;
  /** The start: a strip of icons (under 1024 px) or open. The owner can change it (the button, Ctrl+B). */
  collapsed: boolean;
  /** A document lies over the page: the sidebar shows but cannot be used. */
  inert?: boolean;
  /** Home itself is open: the workspace is the page, and so is what the count counts. */
  home?: boolean;
  /** New session is open: the page has its own violet button. */
  starting?: boolean;
  /** Opens New session, and search: the shell keeps both, as they must outlive the sidebar. */
  onNewSession: () => void;
  onSearch: () => void;
}

export function AppSidebar({ tab, sessionId, collapsed, inert = false, home = false, starting = false, onNewSession, onSearch }: AppSidebarProps) {
  const sessions = useStore(app, (s) => s.sessions);
  const loaded = useStore(app, (s) => s.sessionsLoaded);
  const spaces = useSpaces();
  const projects = useProjects();
  const machines = useMachines();
  const badges = useNavBadges();
  const [open, setOpen] = useState(!collapsed);
  // Before the new width is painted, as the rest of the shell.
  useLayoutEffect(() => setOpen(!collapsed), [collapsed]);
  // It folds and unfolds at once, and the page beside it glides to its new place: its column stands in the middle of the
  // room that is left. A window that gets narrower lays everything out anew, and nothing glides.
  const fold = useCallback((next: boolean) => {
    const page = document.querySelector('[data-slot="app-main"] [data-slot="screen"]');
    const middle = () => {
      const r = page?.getBoundingClientRect();
      return r ? r.x + r.width / 2 : 0;
    };
    const before = middle();
    flushSync(() => setOpen(next));
    slideFrom(page, 0, before - middle());
  }, []);

  // One group for each linked folder: the projects where something goes on, with their sessions, and the last used ones.
  // The open session is in the list whatever its state, so that the way back to it is where it was. Each row keeps its
  // place while one looks (projects/steady.ts): a session at work moves nothing under the pointer.
  const keep = useSteady();
  const byProject = new Map<string, SessionSummary[]>();
  for (const s of keep(
    sortedSessions(sessions).filter((x) => goesOn(x) || x.sessionId === sessionId),
    (x) => x.sessionId,
  )) {
    const p = projectOf(s, projects);
    if (p) byProject.set(p.id, [...(byProject.get(p.id) ?? []), s]);
  }
  const groups = [...new Set([...spaces.map((s) => s.spaceId), ...projects.map((p) => p.spaceId)])].map((spaceId) => {
    const all = keep(
      projects.filter((p) => p.spaceId === spaceId && (p.root !== "" || byProject.has(p.id))),
      (p) => p.id,
    );
    const [busy, others] = [all.filter((p) => byProject.has(p.id)), all.filter((p) => !byProject.has(p.id))];
    const shown = new Set([...busy, ...others.slice(0, Math.max(0, PROJECTS_SHOWN - busy.length))]);
    return { id: spaceId, name: spaces.find((s) => s.spaceId === spaceId)?.name ?? "", rows: all.filter((p) => shown.has(p)).map((p) => ({ p, sessions: byProject.get(p.id) ?? [] })), more: all.length - shown.size };
  });
  const more = groups.reduce((n, g) => n + g.more, 0);
  const { hint, ...hints } = useHint(open ? "bottom" : "right");
  // A session, New session, and Home and Projects on the first day have a violet button of their own: this one steps back.
  const quiet = starting || sessionId !== null || ((tab === "home" || tab === "projects") && loaded && Object.keys(sessions).length === 0);

  return (
    // The wrapper is as wide as the sidebar's place in the row; the sidebar itself is fixed to the window's edge.
    <SidebarProvider
      open={open}
      onOpenChange={fold}
      inert={inert}
      {...hints}
      className="relative h-dvh min-h-0 w-auto shrink-0"
      style={{ "--sidebar-width": "calc(18rem + env(safe-area-inset-left, 0px))", "--sidebar-width-icon": "calc(4rem + env(safe-area-inset-left, 0px))" } as CSSProperties}
    >
      <Sidebar collapsible="icon" className="group/side">
        <SidebarHeader className="gap-0 px-3.5 pt-[18px] pb-0 pl-[calc(env(safe-area-inset-left)+0.875rem)] group-data-[collapsible=icon]:px-0 group-data-[collapsible=icon]:pt-4 group-data-[collapsible=icon]:pl-[calc(env(safe-area-inset-left)+1px)]">
          <div className="mb-[18px] flex h-9 items-center pl-1 group-data-[collapsible=icon]:mb-3.5 group-data-[collapsible=icon]:h-auto group-data-[collapsible=icon]:flex-col group-data-[collapsible=icon]:gap-1 group-data-[collapsible=icon]:pl-0">
            <a href="#/" aria-label="Lunafold: Home" className="mr-auto flex min-w-0 items-center gap-[9px] rounded-lg outline-none group-data-[collapsible=icon]:mr-0 group-data-[collapsible=icon]:mb-1 focus-visible:ring-[3px] focus-visible:ring-ring/50 group-data-[collapsible=icon]:[&>svg:first-child]:size-[30px]">
              <Logo size={28} />
              <Wordmark className="h-[19px] w-[100px] shrink-0 group-data-[collapsible=icon]:hidden" />
            </a>
            <Tool label="Search" onClick={onSearch}>
              <Search aria-hidden="true" strokeWidth={1.8} />
            </Tool>
            <Tool label="Settings" href="#/settings" active={tab === "settings"}>
              <Settings aria-hidden="true" strokeWidth={1.8} />
            </Tool>
          </div>
          <Button
            aria-label="New session"
            data-hint={open ? undefined : "New session"}
            variant={quiet ? "secondary" : "default"}
            onClick={onNewSession}
            className={cn("h-11 gap-2 rounded-full type-row font-semibold press group-data-[collapsible=icon]:mx-auto group-data-[collapsible=icon]:size-11 group-data-[collapsible=icon]:p-0", quiet && "shadow-[inset_0_0_0_1px_var(--border)]")}
          >
            <Plus aria-hidden="true" className="size-5" strokeWidth={1.8} />
            <span className="group-data-[collapsible=icon]:hidden">New session</span>
          </Button>
          <nav aria-label="Main" className="mt-[18px] group-data-[collapsible=icon]:mt-3.5">
            <SidebarMenu className="gap-0.5">
              {TABS.map((t) => {
                const n = badges[t.id] ?? 0;
                return (
                  <SidebarMenuItem key={t.id} className="group-data-[collapsible=icon]:mx-auto">
                    <SidebarMenuButton asChild isActive={tab === t.id} className={cn(ROW, "min-h-10 rounded-[12px] type-row font-medium data-[active=true]:font-medium [&>svg]:size-[19px]", IN_STRIP)}>
                      <a href={t.href} data-hint={open ? undefined : t.label} aria-label={n > 0 ? `${t.label}, ${n} ${n === 1 ? "needs" : "need"} you` : undefined} aria-current={tab === t.id ? "page" : undefined}>
                        <t.icon aria-hidden="true" strokeWidth={1.8} />
                        <span className="group-data-[collapsible=icon]:sr-only">{t.label}</span>
                      </a>
                    </SidebarMenuButton>
                    {n > 0 ? (
                      <NavCount n={n} shown={!home} className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 group-data-[collapsible=icon]:top-0 group-data-[collapsible=icon]:-right-1 group-data-[collapsible=icon]:translate-y-0" />
                    ) : null}
                  </SidebarMenuItem>
                );
              })}
            </SidebarMenu>
          </nav>
        </SidebarHeader>
        {/* Only the tree scrolls, and fades out at its end. */}
        <SidebarContent
          data-home={home || undefined}
          className="mt-6 gap-0 overflow-hidden px-3.5 pl-[calc(env(safe-area-inset-left)+0.875rem)] transition-[opacity,visibility] duration-(--motion-base) group-data-[collapsible=icon]:invisible group-data-[collapsible=icon]:opacity-0 group-data-[collapsible=icon]:transition-none data-home:invisible data-home:opacity-0"
        >
          <SidebarGroup role="navigation" aria-label={WORKSPACE} data-slot={loaded ? "sidebar-workspace" : "sidebar-waiting"} aria-busy={!loaded || undefined} className="min-h-0 flex-1 p-0">
            <SidebarGroupLabel className="h-auto px-3 pb-1.5 type-label font-semibold text-muted-foreground">{WORKSPACE}</SidebarGroupLabel>
            {!loaded ? (
              <SidebarGroupContent>
                <span className="sr-only">Loading</span>
                <TreeWaiting />
              </SidebarGroupContent>
            ) : (
              <SidebarGroupContent className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overscroll-contain pb-6 [scrollbar-width:none] mask-b-from-[calc(100%-28px)]">
                {groups.map((g) => (
                  <div key={g.id} data-slot="sidebar-folder">
                    {/* One linked folder is the workspace; the names are for an owner who has more of them. */}
                    {groups.length > 1 ? (
                      <p data-slot="sidebar-folder-name" className="truncate px-3 py-1 type-label text-muted-foreground">
                        {g.name ? <RemoteText text={g.name} /> : "Other projects"}
                      </p>
                    ) : null}
                    <SidebarMenu className="gap-0">
                      {g.rows.length === 0 ? (
                        <li data-slot="sidebar-none" className="px-3 py-1.5 type-quiet text-muted-foreground">
                          No projects yet
                        </li>
                      ) : (
                        g.rows.map((r) => <ProjectBranch key={r.p.id} p={r.p} sessions={r.sessions} machines={machines} sessionId={sessionId} />)
                      )}
                    </SidebarMenu>
                  </div>
                ))}
                {more > 0 ? (
                  <a data-slot="sidebar-more" href="#/projects" className={cn(LINE, "flex shrink-0 items-center pl-[42px] outline-none hover:bg-accent")}>
                    {plural(more, "more project")}
                  </a>
                ) : null}
              </SidebarGroupContent>
            )}
          </SidebarGroup>
        </SidebarContent>
        {/* The button that folds the sidebar shows while the pointer or the keyboard is in the sidebar; a finger has no
            pointer to find it with, so there it is always in view. */}
        <SidebarFooter className="mt-auto flex-row items-center gap-1 px-3.5 pt-2 pb-[max(12px,env(safe-area-inset-bottom))] pl-[calc(env(safe-area-inset-left)+0.875rem)] group-data-[collapsible=icon]:flex-col-reverse group-data-[collapsible=icon]:px-0 group-data-[collapsible=icon]:pl-[calc(env(safe-area-inset-left)+1px)] [@media(height<=560px)]:hidden">
          <Away machines={machines} strip={!open} />
          <SidebarTrigger
            aria-label="Collapse or expand the sidebar"
            aria-expanded={open}
            className="ml-auto size-9 shrink-0 rounded-full text-muted-foreground [&_svg]:stroke-[1.8] [&_svg:not([class*='size-'])]:size-[18px] transition-opacity duration-(--motion-fast) group-data-[collapsible=icon]:mx-auto group-data-[collapsible=icon]:size-11 hover:text-foreground focus-visible:opacity-100 pointer-fine:opacity-0 pointer-fine:group-focus-within/side:opacity-100 pointer-fine:group-hover/side:opacity-100"
          />
        </SidebarFooter>
        {/* The edge itself folds it too, for a mouse: the button above is the one that has a name. */}
        <SidebarRail aria-hidden="true" title={open ? "Collapse the sidebar" : "Expand the sidebar"} />
      </Sidebar>
      {hint}
    </SidebarProvider>
  );
}
