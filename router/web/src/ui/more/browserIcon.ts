import { Globe, Laptop, Smartphone, Tablet, type LucideIcon } from "lucide-react";
import { deviceKind } from "./userAgent.ts";

const ICONS: Record<NonNullable<ReturnType<typeof deviceKind>>, LucideIcon> = { phone: Smartphone, tablet: Tablet, computer: Laptop };

/** The sign of the device a browser runs on; a globe where it does not say. */
export function browserIcon(userAgent: string | null | undefined): LucideIcon {
  const kind = deviceKind(userAgent);
  return kind ? ICONS[kind] : Globe;
}
