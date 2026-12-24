import { Activity, Folder, Menu, MessagesSquare, type LucideIcon } from "lucide-react";
import { app } from "../../state/app.ts";
import { needsOwner, requestNeedsOwner } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";

// The four places of the app: tabs at the bottom of a phone, links at the foot of the sidebar on wider screens.

export interface NavTab {
  id: "sessions" | "files" | "status" | "more";
  label: string;
  icon: LucideIcon;
  href: string;
}

export const TABS: NavTab[] = [
  { id: "sessions", label: "Sessions", icon: MessagesSquare, href: "#/" },
  { id: "files", label: "Files", icon: Folder, href: "#/files" },
  { id: "status", label: "Status", icon: Activity, href: "#/status" },
  { id: "more", label: "More", icon: Menu, href: "#/more" },
];

/** Counts shown on the tabs: sessions that wait for an answer, and open guards and warnings. */
export function useNavBadges(): Partial<Record<NavTab["id"], number>> {
  const sessions = useStore(app, (s) => Object.values(s.sessions).filter((x) => !x.archived && needsOwner(x)).length + s.requests.filter(requestNeedsOwner).length);
  const status = useStore(app, (s) => (s.status?.guards.length ?? 0) + (s.status?.warnings.length ?? 0));
  return { sessions, status };
}
