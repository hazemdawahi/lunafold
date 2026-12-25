import { useMemo, useState, type ReactNode } from "react";
import { useCommandState } from "cmdk";
import { Bot, Cloud, Fingerprint, Folder, Globe, House, KeyRound, MessageCircle, Server, Settings, type LucideIcon } from "lucide-react";
import { AGENTS_HREF, ownedAgents } from "../../state/agents.ts";
import { app } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { projectName, projectOf, useProjects } from "../../state/projects.ts";
import { sessionTitle, sortedSessions } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { EMPTY } from "../../state/words.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { useGiveFocusBack } from "../dialogFrame.ts";
import { href, navigate } from "../router.ts";
import { machineIcon } from "../shared/machineIcon.ts";
import { bestFirst, fits, rowValue, type SearchRow } from "./find.ts";
import { QUIET } from "./look.ts";
import { Command, CommandGroup, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

export { fits } from "./find.ts";

/**
 * shadcn/ui's Command in the sizes of the app's rows: a field of 56 px, rows of 44 px whose words stand on one line, a
 * small word over each group.
 */
const LOOK = cn(
  "[&_[data-slot=command-input-wrapper]]:h-14 [&_[data-slot=command-input-wrapper]]:gap-3 [&_[data-slot=command-input-wrapper]]:px-5 [&_[data-slot=command-input-wrapper]_svg]:size-5",
  "[&_[cmdk-group-heading]]:px-3 [&_[cmdk-group-heading]]:type-label [&_[cmdk-group-heading]]:font-normal",
  "[&_[cmdk-item]]:min-h-11 [&_[cmdk-item]]:gap-3 [&_[cmdk-item]]:rounded-2xl [&_[cmdk-item]]:px-3 [&_[cmdk-item]]:type-row",
  "[&_[cmdk-item]]:flex-wrap [&_[cmdk-item]]:content-center [&_[cmdk-item]]:items-baseline",
);

/** `id` is where it leads, or stands for it. */
interface Row extends SearchRow {
  to: string;
  icon: LucideIcon;
  /** Said at the right: a session's project. */
  at?: string;
}

const page = (name: string, to: string, icon: LucideIcon): Row => ({ id: to, name, to, icon });
const PAGES: readonly Row[] = [
  page("Home", "#/", House),
  page("Projects", "#/projects", Folder),
  page("Machines", "#/machines", Server),
  page("Your hub", "#/machines/hub", Cloud),
  page("Settings", "#/settings", Settings),
  page("Passkeys", "#/settings/passkeys", Fingerprint),
  page("Signed-in browsers", "#/settings/browsers", Globe),
  page("File apps", "#/settings/file-apps", KeyRound),
];

/** What the letters find. Without a row it is no list: a sentence, which a screen reader says. */
function Found({ children }: { children: ReactNode }) {
  const none = useCommandState((s) => s.filtered.count === 0);
  return (
    <>
      <p role="status" className={cn(none && [QUIET, "px-5 py-10 text-center"])}>
        {none ? EMPTY.search : null}
      </p>
      <CommandList hidden={none} className="max-h-[min(60vh,calc(var(--app-height,100dvh)-7rem))] p-2">
        {children}
      </CommandList>
    </>
  );
}

/** Search (Cmd+K, the sidebar's button): sessions, projects, machines and pages, from what the page holds already. */
export function SearchDialog({ onClose }: { onClose: () => void }) {
  const sessions = useStore(app, (s) => s.sessions);
  const adds = useStore(app, (s) => ownedAgents(s.status) !== null);
  const projects = useProjects();
  const machines = useMachines();
  const [text, setText] = useState("");
  const { frame, giveBack } = useGiveFocusBack();
  const typed = text.trim() !== "";
  const groups = useMemo(() => {
    const own: { title: string; rows: Row[] } = {
      title: "Sessions",
      rows: sortedSessions(sessions).map((s) => {
        const p = projectOf(s, projects);
        return { id: s.sessionId, name: escapeRemote(sessionTitle(s)), words: p ? [escapeRemote(p.name)] : [], to: href(["s", s.sessionId]), icon: MessageCircle, at: p ? escapeRemote(projectName(p)) : undefined };
      }),
    };
    const places = [
      { title: "Projects", rows: projects.map((p): Row => ({ id: p.id, name: escapeRemote(projectName(p)), to: p.href, icon: Folder })) },
      { title: "Machines", rows: machines.map((m): Row => ({ id: m.id, name: escapeRemote(m.name), to: href(["machines", m.id]), icon: machineIcon(m) })) },
      { title: "Go to", rows: adds ? [...PAGES, page("Agents", AGENTS_HREF, Bot)] : PAGES },
    ];
    // Before a letter is typed the sessions used last come first. A session's title is a longer text than the name of a
    // place: at the same spot in both the place is the better find.
    return typed ? [...places, own] : [own, ...places];
  }, [sessions, projects, machines, adds, typed]);
  const shown = useMemo(() => (typed ? bestFirst(groups, text) : groups), [groups, typed, text]);
  const go = (to: string) => {
    onClose();
    navigate(to);
  };
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent
        ref={frame}
        data-slot="search-dialog"
        showCloseButton={false}
        onCloseAutoFocus={giveBack}
        className="top-[max(1rem,calc(var(--app-top,0px)+env(safe-area-inset-top)))] max-w-[min(36rem,calc(100%-1.5rem))] translate-y-0 gap-0 overflow-hidden p-0 sm:max-w-[min(36rem,calc(100%-1.5rem))] md:top-[12vh]"
      >
        <DialogTitle className="sr-only">Search</DialogTitle>
        <DialogDescription className="sr-only">Finds sessions, projects, machines and pages by name.</DialogDescription>
        <Command label="Search" filter={fits} className={LOOK}>
          <CommandInput value={text} onValueChange={setText} placeholder="Search sessions, projects and machines" className="h-14 text-base md:text-[15px]" />
          <Found>
            {shown.map((g) => (
              <CommandGroup key={g.title} heading={g.title}>
                {g.rows.map((r) => (
                  <CommandItem key={r.id} value={rowValue(r)} keywords={r.words ? [...r.words] : undefined} onSelect={() => go(r.to)}>
                    <r.icon aria-hidden="true" strokeWidth={1.8} className="size-5 self-center" />
                    <span className="min-w-0 flex-1 truncate">{r.name}</span>
                    {r.at ? <span className={cn(QUIET, "max-w-[40%] shrink-0 truncate")}>{r.at}</span> : null}
                  </CommandItem>
                ))}
              </CommandGroup>
            ))}
          </Found>
        </Command>
      </DialogContent>
    </Dialog>
  );
}
