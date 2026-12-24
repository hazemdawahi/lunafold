import { useMemo, type ReactNode } from "react";
import { app, openNewSession } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { useNeeds } from "../../state/needs.ts";
import { offersToRing, push } from "../../state/push.ts";
import { sortedSessions } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { EMPTY, WORKSPACE } from "../../state/words.ts";
import { useNow } from "../hooks.ts";
import { Button } from "../kit.tsx";
import { Sentence, SlowLine } from "../shared/Lines.tsx";
import { part } from "../shell/part.tsx";
import { Leaves, useGlide, useSlide } from "./motion.tsx";
import { NeedsPanel, useWordsOf } from "./needs.tsx";
import { MoonFrame } from "./MoonFrame.tsx";
import { SkeletonAsk } from "./skeletons.tsx";
import { MachineLines, ProjectTree, SkeletonTree } from "./Tree.tsx";
import { FIRST_SESSION } from "./words.ts";

// Home, "My workspace": the one panel that asks, then the projects with what goes on in each and what was done last,
// then the machines. One column at every width, under the big line with the moon. Beside these it shows one card at a
// time at most, and none before the first reply.

const PhoneCard = part(() => import("../shell/parts/notifications.ts"), (m) => m.PhoneCard, () => null);

/** So many cards, then the way to all of them. */
const NEEDS_SHOWN = 3;

/** The focus was in something that has gone: it goes on at the top of the screen. */
const toTitle = () => document.querySelector<HTMLElement>('[data-slot="home-screen"] h1')?.focus({ preventScroll: true });

/** The cards under the big line. A wait that takes long says so between the two, where nothing has to make room for it. */
function Cards({ waiting, children }: { waiting: boolean; children: ReactNode }) {
  return (
    <div data-slot="home-cards" className="relative mt-[26px] md:mt-11">
      <div className="absolute bottom-full left-1 pb-1 md:left-0 md:pb-3">
        <SlowLine active={waiting} className="justify-start text-left" />
      </div>
      {children}
    </div>
  );
}

export function HomeScreen() {
  const sessions = useStore(app, (s) => s.sessions);
  const loaded = useStore(app, (s) => s.sessionsLoaded && s.status !== null);
  const { needs, count, loading } = useNeeds();
  const machines = useMachines();
  const now = useNow();
  const offers = useStore(push, offersToRing);
  const all = useMemo(() => sortedSessions(sessions), [sessions]);
  const rest = useSlide<HTMLDivElement>();
  const { list } = useGlide<HTMLDivElement>();
  useWordsOf(loading ? [] : needs);

  if (!loaded) {
    return (
      <MoonFrame slot="home-screen" line={WORKSPACE} plus>
        <Cards waiting>
          <SkeletonTree />
        </Cards>
      </MoonFrame>
    );
  }
  if (all.length === 0 && count === 0) {
    return (
      <MoonFrame slot="home-screen" line={EMPTY.sessions}>
        <div data-slot="home-first" className="relative z-[1] mt-[18px] flex flex-col items-start gap-7 pl-1 md:mt-[22px] md:pl-0">
          <p className="max-w-[min(22em,calc(100%-118px))] type-read text-pretty md:max-w-[32em] [&_code]:bg-transparent [&_code]:p-0">
            <Sentence text={FIRST_SESSION} />
          </p>
          <Button onClick={() => openNewSession()}>New session</Button>
        </div>
        <div className="mt-10">
          <MachineLines machines={machines} />
        </div>
      </MoonFrame>
    );
  }
  return (
    <MoonFrame slot="home-screen" line={WORKSPACE} plus>
      <Cards waiting={loading}>
        <Leaves show={count > 0} onFocus={toTitle}>
          <section data-slot="home-needs" aria-labelledby="home-needs-title" className="pb-3.5 md:pb-4">
            <h2 id="home-needs-title" className="sr-only">
              Needs you · {count}
            </h2>
            {/* What asks is not in the copy of last time: only how many there were. */}
            {loading || needs.length === 0 ? <SkeletonAsk count={count} max={NEEDS_SHOWN} /> : <NeedsPanel needs={needs} count={count} max={NEEDS_SHOWN} machines={machines} now={now} />}
          </section>
        </Leaves>
        <div ref={rest} data-slot="home-rest" className="relative z-[1]">
          <div ref={list} className="relative flex flex-col gap-3.5 md:gap-4">
            {/* One card at a time beside what is always here, and none before the first reply: where more of them have
                something to say, the first one shows. */}
            <div data-part="card" className="empty:hidden *:not-first:hidden">
              {offers && all.some((s) => s.state === "idle") ? <PhoneCard /> : null}
            </div>
            <ProjectTree machines={machines} />
            <MachineLines machines={machines} />
          </div>
        </div>
      </Cards>
    </MoonFrame>
  );
}
