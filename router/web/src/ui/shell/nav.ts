import { Folder, House, Server, type LucideIcon } from "lucide-react";
import { useNeeds } from "../../state/needs.ts";

// The three places of the app: tabs at the bottom of a phone, the first links of the sidebar on wider screens. What is
// set once is not a place: the gear opens it.

export interface NavTab {
  id: "home" | "projects" | "machines";
  label: string;
  icon: LucideIcon;
  href: string;
}

export const TABS: NavTab[] = [
  { id: "home", label: "Home", icon: House, href: "#/" },
  { id: "projects", label: "Projects", icon: Folder, href: "#/projects" },
  { id: "machines", label: "Machines", icon: Server, href: "#/machines" },
];

/** The one count of the app: how many things need the owner, on Home. */
export function useNavBadges(): Partial<Record<NavTab["id"], number>> {
  return { home: useNeeds().count };
}
