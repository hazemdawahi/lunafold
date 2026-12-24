import type { ProjectView } from "../../state/projects.ts";
import { onTheWay, warmFolder } from "../files/warm.ts";
import { href } from "../router.ts";
import "../../look.css";
import { TAB, TABS } from "./look.ts";
import { cn } from "@/lib/utils";

/**
 * The two sides of a project, as links: its sessions, and its files. While the hub has not said which project it is (`p`
 * null) they stand there already and lead nowhere yet, as they do in the stand-in for the whole page (waiting.tsx).
 */
export function ProjectTabs({ p, active, className }: { p: ProjectView | null; active: "sessions" | "files"; className?: string }) {
  const tabs = [
    { id: "sessions", label: "Sessions", href: p?.href },
    { id: "files", label: "Files", href: p ? href(["files", p.spaceId], { path: p.root || undefined }) : undefined },
  ];
  return (
    // Beside an open file there is less room for them.
    <nav aria-label="Project" data-slot="project-tabs" className={cn(TABS, className)}>
      {tabs.map((t) => {
        const current = t.id === active ? "page" : undefined;
        return t.href ? (
          <a
            key={t.id}
            href={t.href}
            aria-current={current}
            className={cn(TAB, "outline-none press hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50")}
            {...(p && t.id === "files" && !current ? onTheWay(() => warmFolder(p.spaceId, p.root)) : {})}
          >
            {t.label}
          </a>
        ) : (
          <span key={t.id} aria-current={current} className={TAB}>
            {t.label}
          </span>
        );
      })}
    </nav>
  );
}
