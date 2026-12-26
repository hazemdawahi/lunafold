import type { ComponentProps } from "react";
import { part } from "../shell/part.tsx";
import { Shape } from "../shared/Skeletons.tsx";
import { cn } from "@/lib/utils";

// What asks the owner in a session: a permission, a question, the trust of a folder. Most sessions ask nothing while you
// look at them, so these are one download of their own, which starts when a session is known to wait for an answer.

const load = () => import("./openCards.ts");

type Permission = ComponentProps<(typeof import("./openCards.ts"))["PermissionCard"]>;
type Question = ComponentProps<(typeof import("./openCards.ts"))["ElicitationCard"]>;
type Trust = ComponentProps<(typeof import("./openCards.ts"))["TrustQuestion"]>;

/** The place of a card that is on its way, as high as most of its kind are; one line for what has been answered. */
const coming = (height: string) =>
  function Coming(props: object) {
    return (props as { resolved?: unknown }).resolved ? <div aria-hidden="true" className="h-5" /> : <Shape className={cn("rounded-(--radius-panel) bg-(--ask) opacity-70", height)} />;
  };

export const PermissionCard = part<typeof import("./openCards.ts"), Permission>(load, (m) => m.PermissionCard, coming("h-[334px] @2xl/page:h-[234px]"));
export const ElicitationCard = part<typeof import("./openCards.ts"), Question>(load, (m) => m.ElicitationCard, coming("h-[446px] @2xl/page:h-[289px]"));
export const TrustQuestion = part<typeof import("./openCards.ts"), Trust>(load, (m) => m.TrustQuestion, coming("h-[200px] @2xl/page:h-[176px]"));

/** The line under the head while the server waits for big files. It asks nothing, and most sessions never have one. */
export const BigFilesLine = part(() => import("./BigFilesLine.tsx"), (m) => m.BigFilesLine, () => null);

export function preloadCards(): void {
  PermissionCard.preload();
  ElicitationCard.preload();
  TrustQuestion.preload();
  BigFilesLine.preload();
}
