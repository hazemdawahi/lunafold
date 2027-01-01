import type { ComponentProps, ReactNode } from "react";
import { Page } from "../shared/Page.tsx";
import { BONE, QUIET_TEXT, SkeletonRack } from "../shared/RackWaiting.tsx";
import { Shape, Waiting } from "../shared/Skeletons.tsx";
import { PARTS } from "../machines/waiting.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// What stands where Settings and its pages are still on their way, in the shape of what comes: for their code, and on
// the pages for the hub's answer. Nothing of a screen may be imported here.

/** The small word over a part of a page. */
const Title = () => (
  <div className="flex h-6 items-center">
    <Skeleton className={cn(BONE, "h-3 w-24")} />
  </div>
);

/** A sentence that takes two lines on a phone, and one from 768 px. */
const Sentence = () => (
  <div className={QUIET_TEXT}>
    {["w-full max-w-[26rem]", "w-40 md:hidden"].map((w) => (
      <div key={w} className={cn("flex h-(--type-quiet-line) items-center", w)}>
        <Skeleton className={cn(BONE, "h-3 w-full")} />
      </div>
    ))}
  </div>
);

/** Rows on their way, under the title over them. */
const TitledRows = (rows: Pick<ComponentProps<typeof SkeletonRack>, "rows" | "plain" | "dated">) => (
  <div className="flex flex-col gap-1.5">
    <Shape>
      <Title />
    </Shape>
    <SkeletonRack {...rows} className="-my-1" />
  </div>
);

const BOX = "rounded-2xl bg-(--bone)";

/** With sessions of our own, over the rest of Settings: what a new one starts with, and its mode. */
export function OurSettingsWaiting() {
  return (
    <SettingsWaiting>
      <Waiting className="flex flex-col gap-3">
        <Title />
        <Skeleton className={cn(BOX, "h-14")} />
        <Sentence />
        <Skeleton className={cn(BOX, "mt-2 h-14")} />
        <Sentence />
      </Waiting>
    </SettingsWaiting>
  );
}

/** Settings: its three pages, under what one side of the page has over them. */
export function SettingsWaiting({ children }: { children?: ReactNode }) {
  return (
    <Page slot="screen-waiting" title="Settings" backHref="#/" className={PARTS}>
      {children}
      <TitledRows rows={3} plain />
    </Page>
  );
}

/** What the passkeys are, over their list: there from the first moment. */
export function PasskeysLead() {
  return <p className="type-row text-muted-foreground">You sign in with these: your face, your fingerprint or your screen lock. There is no password.</p>;
}

/** What a file app asks for, and the button that makes a password for one. */
function FileAppsComing({ children }: { children?: ReactNode }) {
  return (
    <Waiting className="flex flex-col gap-3">
      <Title />
      <Sentence />
      <div className="flex flex-col gap-2.5 @2xl/page:grid @2xl/page:grid-cols-2">
        <Skeleton className={cn(BOX, "h-[60px]")} />
        <Skeleton className={cn(BOX, "h-[60px]")} />
      </div>
      <Skeleton className="h-12 rounded-full bg-(--bone) sm:w-48 md:h-11" />
      {children}
    </Waiting>
  );
}

/**
 * A page of Settings: the passkeys, the browsers, the file apps, the agents and one of them. The code of File apps gives the
 * room of its last line (`children`): its list stands under that.
 */
export function SettingsListWaiting({ title, back = "#/settings", children }: { title: string; back?: string; children?: ReactNode }) {
  return (
    <Page slot="screen-waiting" title={title} backHref={back} className={PARTS}>
      {title === "Passkeys" ? <PasskeysLead /> : null}
      {title === "File apps" ? <FileAppsComing>{children}</FileAppsComing> : <SkeletonRack rows={2} dated />}
      {children ? <TitledRows rows={2} dated /> : null}
    </Page>
  );
}
