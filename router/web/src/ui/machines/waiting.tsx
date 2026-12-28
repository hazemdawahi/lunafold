import { app } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { useStore } from "../../state/store.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { Page } from "../shared/Page.tsx";
import { BONE, SkeletonRack } from "../shared/RackWaiting.tsx";
import { Waiting } from "../shared/Skeletons.tsx";
import { FACTS } from "./FactGrid.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// What stands where Machines and its pages are still on their way, in the shape of what comes. The same shapes wait for
// the code of the screens and for the hub's first word, so nothing of a screen may be imported here.

/**
 * The hub has said which machines there are, and which sessions run on them. The two come one after the other: with the
 * first alone a busy machine would be "Ready" for a moment, and what stands under its sessions would be pushed down.
 */
export const useMachinesThere = (): boolean => useStore(app, (s) => s.status !== null && s.sessionsLoaded);

/** The space between the parts of a machine's page, of the hub's and of Settings. */
export const PARTS = "gap-8 md:gap-9";

/**
 * For the SlowLine of these pages. It comes after 2 seconds, so it stands under what waits, where it moves nothing: not
 * when it comes, and not when it goes.
 */
export const SLOW = "justify-start text-left";

const Bar = ({ className }: { className?: string }) => <Skeleton className={cn(BONE, "h-3", className)} />;

/** The large mark with a line and a half beside it. */
function HeadComing({ bar = false }: { bar?: boolean }) {
  return (
    <div className={cn("flex items-center gap-4", bar ? "h-14" : "h-15")}>
      <Skeleton className="size-14 shrink-0 rounded-full bg-(--bone)" />
      <div className="flex min-w-0 flex-1 flex-col gap-3">
        <Bar className="h-3.5 w-40" />
        <Bar className={bar ? "h-1.5 w-full" : "w-56"} />
      </div>
    </div>
  );
}

/** A small word over each value. `wide`: the first one is long, as the hub's address is. */
function FactsComing({ wide = false }: { wide?: boolean }) {
  return (
    <div className={FACTS}>
      {(wide ? ["w-56", "w-24", "w-10"] : ["w-20", "w-14", "w-24", "w-16"]).map((w, i) => (
        <div key={w} className={cn("flex h-[39px] flex-col justify-between py-1 md:h-[38px]", wide && i === 0 && "col-span-2")}>
          <Bar className="h-2.5 w-14" />
          <Bar className={w} />
        </div>
      ))}
    </div>
  );
}

/** The small word over a part of a page. */
const TitleComing = ({ className }: { className?: string }) => (
  <div className="flex h-6 items-center">
    <Bar className={className} />
  </div>
);

/** Two numbers of the owner's: a name and its box, and under them what it means, which takes two lines on a phone. */
function Numbers() {
  return (
    <div className="flex flex-col gap-6">
      {["w-32", "w-28"].map((w, i) => (
        <div key={w} className="grid grid-cols-[minmax(0,1fr)_9.5rem] items-center gap-x-4 gap-y-1">
          <Bar className={w} />
          <Skeleton className="h-12 rounded-2xl bg-(--bone) md:h-11" />
          <div className="col-span-2">
            <div className="flex h-5 items-center">
              <Bar className="w-[28rem]" />
            </div>
            {i === 0 ? (
              <div className="flex h-5 items-center md:hidden">
                <Bar className="w-24" />
              </div>
            ) : null}
          </div>
        </div>
      ))}
    </div>
  );
}

export function MachineComing() {
  return (
    <Waiting className={cn("flex flex-col", PARTS)}>
      <HeadComing />
      <FactsComing />
    </Waiting>
  );
}

/** The hub: what it holds, what it is, its folder, its numbers. */
export function HubComing() {
  return (
    <Waiting className={cn("flex flex-col", PARTS)}>
      <HeadComing bar />
      <FactsComing wide />
      <div className="flex flex-col gap-1.5">
        <TitleComing className="w-20" />
        <div className="-my-1 flex h-[76px] items-center gap-4">
          <Skeleton className="size-11 shrink-0 rounded-full bg-(--bone)" />
          <div className="flex min-w-0 flex-1 flex-col gap-2.5 @2xl/page:grid @2xl/page:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)] @2xl/page:items-center @2xl/page:gap-x-4">
            <Bar className="h-3.5 w-20" />
            <Bar className="w-32" />
          </div>
        </div>
      </div>
      <div className="flex flex-col gap-4">
        <TitleComing className="w-24" />
        <Numbers />
      </div>
    </Waiting>
  );
}

/** `place`: one of the three places of the page with sessions of our own, with the gear in its top bar and no way back. */
export function MachinesWaiting({ place = false }: { place?: boolean }) {
  return (
    <Page slot="screen-waiting" title="Machines" {...(place ? { place, plus: false } : { backHref: "#/" })}>
      <SkeletonRack rows={5} />
    </Page>
  );
}

/** The page of one machine; its name is there when the row that was tapped had it. */
export function MachineWaiting({ id }: { id: string }) {
  const name = useMachines().find((m) => m.id === id)?.name;
  return (
    <Page slot="screen-waiting" title={name ? <RemoteText text={name} /> : "Machine"} backHref="#/machines">
      <MachineComing />
    </Page>
  );
}

export function HubWaiting() {
  return (
    <Page slot="screen-waiting" title="Your hub" backHref="#/machines">
      <HubComing />
    </Page>
  );
}
