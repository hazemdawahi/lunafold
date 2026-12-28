import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { useHubRoom } from "../../state/hubRoom.ts";
import { app, whenSignedOut } from "../../state/app.ts";
import type { JobView } from "../../state/jobs.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { useNeeds } from "../../state/needs.ts";
import { useListed } from "../../state/projects.ts";
import { createStore, useStore } from "../../state/store.ts";
import { WORKSPACE } from "../../state/words.ts";
import { useFocusKept } from "../focus.ts";
import { Leaves, useGlide, useSlide } from "../home/motion.tsx";
import { NeedsPanel } from "../home/needs.tsx";
import { AsksRoom } from "../home/skeletons.tsx";
import { useKeptScroll, useNow, useOffline, useSlow } from "../hooks.ts";
import { useShownJobs } from "../jobs/shown.ts";
import { Logo } from "../kit.tsx";
import { useProjectsLoaded } from "../projects/known.ts";
import { currentRoute, screenKey } from "../router.ts";
import { MoonLine } from "../shared/Ground.tsx";
import { OfflineLine } from "../shared/Lines.tsx";
import { Gear, SCREEN } from "../shared/Page.tsx";
import { Wordmark } from "../shared/Wordmark.tsx";
import { usePageName } from "../shell/pageName.ts";
import { part } from "../shell/part.tsx";
import { COLUMN_WIDTH } from "../shell/ScreenHeader.tsx";
import { useWorkspaceLine } from "./line.ts";
import { Machines } from "./Machines.tsx";
import { PrivateRows, Projects } from "./Projects.tsx";
import { JobList, JobsRoom, RunningNow } from "./RunningNow.tsx";
import { StateLine } from "./StateLine.tsx";
import { useValuesFor, ValuesAsk } from "./ValuesAsk.tsx";
import { cn } from "@/lib/utils";

// The first screen of the page without sessions of our own (`app.ourSessions` is false), "My workspace": whether all is up
// to date, what needs the owner's yes, what runs, his projects and his machines. One column on a phone; from 768 px the
// projects and the machines stand beside each other. What a quiet day does not show is a download of its own.
//
// The lists stand still while the hub answers (D-1065): what stands over them comes when all of it is here, and until then
// it has the room of last time. Without a copy of last time everything under the title comes in one go.

const StorageCard = part(() => import("../shell/parts/storage.ts"), (m) => m.StorageCard, () => null);

/** The focus was in something that has gone: it goes on at the top of the screen. */
const title = () => document.querySelector<HTMLElement>('[data-slot="workspace-screen"] h1');
const toTitle = () => title()?.focus({ preventScroll: true });

/** Whether the downloads of what shows have ended; each begins as soon as it is known that it shows. */
function useBrought(parts: ReadonlyArray<{ preload(): Promise<void> } | false>): boolean {
  const shows = parts.map(Boolean).join();
  const [brought, setBrought] = useState("");
  useEffect(() => {
    let live = true;
    void Promise.all(parts.map((p) => p && p.preload())).then(() => live && setBrought(shows));
    return () => void (live = false);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `shows` stands for the parts
  }, [shows]);
  return brought === shows || !parts.some(Boolean);
}

/** All that waits for him under one heading: a card goes when it is answered, and nothing stands here on a day without one. */
function Asks({ count, children }: { count: number; children: ReactNode }) {
  const { list, node } = useGlide<HTMLDivElement>();
  useFocusKept(title, node);
  return (
    // A card whose download is still on its way takes no room yet.
    <Leaves show={count > 0} onFocus={toTitle} className="not-has-[>section>div>:not(:empty)]:hidden">
      <section data-slot="workspace-asks" aria-labelledby="workspace-needs">
        <h2 id="workspace-needs" className="sr-only">
          Needs you · {count}
        </h2>
        <div ref={list} className="relative flex flex-col gap-3.5 md:gap-4">
          {children}
        </div>
      </section>
    </Leaves>
  );
}

/** The screen was whole once: from then on each thing stands as soon as it is there, and downloads for later may begin (WorkspaceShell.tsx). */
export const wasWhole = createStore({ yes: false });
whenSignedOut(() => wasWhole.set({ yes: false }));

/** Keeps how much room the sentence and the cards have over the lists, for the next start (state/remember.ts). */
function useRoomKept(column: RefObject<HTMLElement | null>, whole: boolean): void {
  useEffect(() => {
    const el = column.current;
    if (!whole || !el || typeof ResizeObserver !== "function") return;
    const height = (slot: string) => el.querySelector<HTMLElement>(`:not([data-leaving]) > [data-slot="${slot}"]`)?.offsetHeight ?? 0;
    const watch = new ResizeObserver(() => app.set({ lastAbove: { width: window.innerWidth, line: height("workspace-state"), asks: height("workspace-asks") } }));
    watch.observe(el);
    return () => watch.disconnect();
  }, [column, whole]);
}

const NO_MACHINES: readonly Machine[] = [];
const NO_JOBS: readonly JobView[] = [];

export function Dashboard() {
  const [address] = useState(() => screenKey(currentRoute()));
  const scroller = useKeptScroll(address);
  const status = useStore(app, (s) => s.status);
  const fresh = useStore(app, (s) => s.status !== null && !s.stale);
  const machines = useMachines();
  const projects = useListed();
  const known = useProjectsLoaded();
  const { jobs } = useShownJobs();
  const now = useNow();
  usePageName(WORKSPACE);

  const { needs, count, copiesKnown } = useNeeds();
  const values = useValuesFor(known ? jobs : NO_JOBS, machines, projects);
  const room = useHubRoom().show === "ask";
  // What needed him last time most often does again: its cards are here when the answer is.
  const brought = useBrought([count > 0 && NeedsPanel, (values.cards.length > 0 || !values.whole) && ValuesAsk, room && StorageCard, jobs.length > 0 && JobList]);
  // What makes the card of a computer that asks to join is a download too (state/joins.ts).
  const joining = status?.joins?.some((j) => j.state === "asks") && !needs.some((n) => n.kind === "join");
  // The sentence is known only with the hub's status of this connection.
  const whole = useWorkspaceLine(machines).known && known && copiesKnown && !joining && values.whole && brought;

  // Until all of it is here nothing new stands over the lists. A hub that is slow or away holds back nothing that is known.
  const late = useSlow(fresh);
  const away = useOffline();
  const [stands, setStands] = useState(wasWhole.get().yes);
  if (!stands && (whole || late || (away && status !== null))) setStands(true);
  useEffect(() => void (stands && wasWhole.set({ yes: true })), [stands]);
  const [first] = useState(status === null);
  const shapes = first && !stands;
  const [above] = useState(() => {
    const { lastAbove } = app.get();
    return lastAbove?.width === window.innerWidth ? lastAbove : null;
  });
  const [hadJobs] = useState(() => app.get().lastJobs);
  const column = useRef<HTMLDivElement>(null);
  useRoomKept(column, whole && stands);

  const under = useSlide<HTMLDivElement>();
  const { list } = useGlide<HTMLDivElement>();
  return (
    <div data-slot="workspace-screen" className={cn(SCREEN, "[--column:1040px]")}>
      <header data-slot="screen-header" className="relative z-[2] shrink-0 pt-[env(safe-area-inset-top)]">
        <div className={cn(COLUMN_WIDTH, "flex items-center justify-between pt-2 pb-1.5 md:pt-[19px]")}>
          <span role="img" aria-label="Lunafold" className="flex items-center gap-[9px]">
            <Logo size={28} />
            <Wordmark className="h-[19px] w-[100px]" />
          </span>
          <Gear wide />
        </div>
      </header>
      <OfflineLine />
      <div ref={scroller} data-slot="page-scroll" className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        {/* The moon's light goes past the edge of a phone, and nothing scrolls sideways for it. */}
        <div className="overflow-x-clip">
          <div ref={column} className={cn(COLUMN_WIDTH, "pt-3.5 pb-10 md:pt-12 md:pb-[60px]")}>
            <MoonLine>{WORKSPACE}</MoonLine>
            <div style={{ minHeight: stands ? undefined : above?.line }}>
              <StateLine machines={stands || !status ? machines : NO_MACHINES} />
            </div>
            {/* The shapes of a first visit make place for all of it at once: nothing slides then. */}
            <div key={shapes ? "shapes" : "here"} ref={under} className={cn("relative mt-6 md:mt-12", first && !shapes && "appear")}>
              <div ref={list} className="relative flex flex-col gap-[18px] md:gap-8">
                {stands ? (
                  <>
                    <Asks count={needs.length + values.cards.length + (room ? 1 : 0)}>
                      {needs.length > 0 ? (
                        <div data-part="needs">
                          <NeedsPanel needs={needs} count={needs.length} machines={machines} now={now} />
                        </div>
                      ) : null}
                      {values.cards.length > 0 ? <ValuesAsk news={values} machines={machines} /> : null}
                      {room ? (
                        <div data-part="room" className="empty:hidden">
                          <StorageCard />
                        </div>
                      ) : null}
                    </Asks>
                    <RunningNow jobs={jobs} />
                  </>
                ) : (
                  <>
                    {above?.asks ? <AsksRoom height={above.asks} /> : null}
                    {hadJobs > 0 ? <JobsRoom count={hadJobs} /> : null}
                  </>
                )}
                <div data-part="lists" className="relative z-[1] grid gap-[18px] md:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)] md:gap-6">
                  <Projects projects={projects} machines={machines} loading={shapes || !known} last={<PrivateRows machines={machines} />} />
                  <Machines machines={machines} projects={projects} loading={shapes || status === null} />
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
