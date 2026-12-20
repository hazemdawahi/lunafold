import { useEffect, useMemo, useState, type CSSProperties } from "react";
import { Cloud, Folder, Laptop, Plus } from "lucide-react";
import type { SessionSummary } from "../../contract.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { sessionTitle, sortedSessions } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { useNow, useSpaces } from "../hooks.ts";
import { Logo } from "../kit.tsx";
import { href } from "../router.ts";
import { COMPACT_CHIP, SessionChip } from "../sessions/SessionChip.tsx";
import { TABS, useNavBadges } from "./nav.ts";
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
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarRail,
  SidebarTrigger,
} from "@/components/ui/sidebar";

// The sidebar, from 768 px: workspaces with their sessions, then the app's other places. Collapsed (the start under
// 1024 px) it is a strip of icons; the sessions are then on the Sessions screen. It is a sibling of the screen in the
// shell (AppShell.tsx) and a download of its own (parts/sidebar.ts): nothing a screen needs may live in it.

function SessionLink({ s, now, active }: { s: SessionSummary; now: number; active: boolean }) {
  const Where = s.where === "cloud" ? Cloud : Laptop;
  return (
    <SidebarMenuItem>
      <SidebarMenuButton asChild isActive={active} className="h-auto min-h-12 gap-2.5 py-1.5">
        <a data-slot="sidebar-session" href={href(["s", s.sessionId])} aria-current={active ? "page" : undefined}>
          <Where aria-hidden="true" className="text-sidebar-foreground/60" />
          {/* The title has the row's whole width; the state is a small chip on the line under it, after the time. That
              line is as high as the chip in every row, so a row without one is no lower than the others. */}
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="truncate leading-5 font-medium">
              <RemoteText text={sessionTitle(s)} />
            </span>
            <span className="flex min-h-[18px] min-w-0 items-center gap-1.5">
              {/* `now` ticks every 30 s: a session active since the last tick was active just now, not "in a moment". */}
              <span className="truncate text-xs leading-4 text-sidebar-foreground/70">{relativeTime(s.lastActivityAt, Math.max(now, s.lastActivityAt))}</span>
              <SessionChip s={s} countWaiting className={COMPACT_CHIP} />
            </span>
          </span>
        </a>
      </SidebarMenuButton>
    </SidebarMenuItem>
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
  /** Opens the New session sheet, which the shell keeps: it must outlive the sidebar. */
  onNewSession: () => void;
}

export function AppSidebar({ tab, sessionId, collapsed, inert = false, onNewSession }: AppSidebarProps) {
  const sessions = useStore(app, (s) => s.sessions);
  const loaded = useStore(app, (s) => s.sessionsLoaded);
  const spaces = useSpaces();
  const now = useNow();
  const badges = useNavBadges();
  const [open, setOpen] = useState(!collapsed);
  useEffect(() => setOpen(!collapsed), [collapsed]);

  // One group per workspace; sessions of a workspace the status does not list (yet) come last.
  const groups = useMemo(() => {
    const all = sortedSessions(sessions, { archived: false });
    const known = new Set(spaces.map((sp) => sp.spaceId));
    const out = spaces.map((sp) => ({ id: sp.spaceId, name: sp.name, sessions: all.filter((s) => s.spaceId === sp.spaceId) }));
    const other = all.filter((s) => !known.has(s.spaceId));
    if (other.length > 0 || spaces.length === 0) out.push({ id: "", name: "Sessions", sessions: other });
    return out;
  }, [sessions, spaces]);

  return (
    // The wrapper is as wide as the sidebar's place in the row; the sidebar itself is fixed to the window's edge.
    <SidebarProvider open={open} onOpenChange={setOpen} inert={inert} className="h-dvh min-h-0 w-auto shrink-0" style={{ "--sidebar-width": "18.5rem" } as CSSProperties}>
      <Sidebar collapsible="icon">
        <SidebarHeader className="gap-3 p-3 group-data-[collapsible=icon]:px-2">
          <div className="flex items-center gap-2 group-data-[collapsible=icon]:flex-col">
            <a href="#/" aria-label="Lunafold: all sessions" className="flex min-w-0 items-center gap-2.5 rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring">
              <Logo size={30} />
              <span className="truncate text-[19px] leading-none font-bold tracking-tight group-data-[collapsible=icon]:hidden">
                Luna<span className="text-brand-violet dark:text-brand-lilac">fold</span>
              </span>
            </a>
            <SidebarTrigger aria-label="Collapse or expand the sidebar" className="ml-auto size-8 text-sidebar-foreground/70 group-data-[collapsible=icon]:ml-0" />
          </div>
          <Button
            aria-label="New session"
            onClick={onNewSession}
            className="h-10 justify-start gap-2 rounded-xl px-3 shadow-[0_10px_28px_-12px_rgb(107_75_216/0.75)] group-data-[collapsible=icon]:size-8 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:rounded-lg group-data-[collapsible=icon]:px-0"
          >
            <Plus className="size-4" />
            <span className="group-data-[collapsible=icon]:hidden">New session</span>
          </Button>
        </SidebarHeader>
        <SidebarContent className="group-data-[collapsible=icon]:invisible">
          {groups.map((g) => (
            <SidebarGroup key={g.id} className="py-1">
              <SidebarGroupLabel className="gap-2 tracking-[0.08em] uppercase">
                <Folder aria-hidden="true" />
                <RemoteText className="truncate" text={g.name} />
              </SidebarGroupLabel>
              <SidebarGroupContent>
                <SidebarMenu>
                  {g.sessions.length === 0 ? (
                    <li className="px-2 py-1.5 text-[13px] text-sidebar-foreground/70">{loaded ? "No sessions yet" : "Loading…"}</li>
                  ) : (
                    g.sessions.map((s) => <SessionLink key={s.sessionId} s={s} now={now} active={s.sessionId === sessionId} />)
                  )}
                </SidebarMenu>
              </SidebarGroupContent>
            </SidebarGroup>
          ))}
        </SidebarContent>
        <SidebarFooter className="border-t border-sidebar-border">
          <nav aria-label="Main">
            <SidebarMenu>
              {TABS.map((t) => {
                const n = badges[t.id] ?? 0;
                return (
                  <SidebarMenuItem key={t.id}>
                    <SidebarMenuButton asChild isActive={tab === t.id} tooltip={t.label}>
                      <a href={t.href} aria-current={tab === t.id ? "page" : undefined} className="relative">
                        <t.icon aria-hidden="true" />
                        <span>
                          {t.label}
                          {n > 0 ? <span className="sr-only"> ({n})</span> : null}
                        </span>
                        {/* Collapsed to icons there is no room for the count: a dot says there is one. */}
                        {n > 0 ? <span aria-hidden="true" className="absolute top-1 right-1 hidden size-2 rounded-full bg-destructive group-data-[collapsible=icon]:block dark:bg-[#e5486a]" /> : null}
                      </a>
                    </SidebarMenuButton>
                    {n > 0 ? (
                      <SidebarMenuBadge
                        aria-hidden="true"
                        className="rounded-full bg-destructive px-1.5 text-[11px] font-semibold text-white peer-hover/menu-button:text-white peer-data-[active=true]/menu-button:text-white dark:bg-[#c4314b]"
                      >
                        {n}
                      </SidebarMenuBadge>
                    ) : null}
                  </SidebarMenuItem>
                );
              })}
            </SidebarMenu>
          </nav>
        </SidebarFooter>
        <SidebarRail />
      </Sidebar>
    </SidebarProvider>
  );
}
