import { useEffect, useMemo, useState } from "react";
import { Cloud, Gauge, Plus } from "lucide-react";
import type { DeploymentStatus, SessionSummary } from "../../contract.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app, askStored } from "../../state/app.ts";
import { hasServer, useMachines, type Machine } from "../../state/machines.ts";
import { sortedSessions } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { usePlacedWarnings, type PlacedWarning } from "../../state/warnings.ts";
import { EMPTY } from "../../state/words.ts";
import { useNow, useSettled } from "../hooks.ts";
import { href, navigate, useRoute } from "../router.ts";
import { EmptyState } from "../shared/EmptyState.tsx";
import { SlowLine } from "../shared/Lines.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { machineIcon } from "../shared/machineIcon.ts";
import { Notices } from "../shared/Notices.tsx";
import { Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow, SkeletonRack, UnderRows, WordButton } from "../shared/Rack.tsx";
import { SkeletonValue } from "../shared/Skeletons.tsx";
import { ConnectSheet } from "./ConnectSheet.tsx";
import { CONNECT_HREF, connectWords, useConnects } from "./connects.ts";
import { storedWords } from "./hub.ts";
import { limitsWords } from "./limits.ts";
import { LimitsSheet } from "./LimitsSheet.tsx";
import { countedByMachine, nowOf, workByMachine } from "./now.ts";
import { NowLine } from "./NowLine.tsx";
import { startServer, stopServer } from "./power.ts";
import { SLOW, useMachinesThere } from "./waiting.tsx";

// Machines: every computer and every server in one list, each with what it does now. Below them the hub, which keeps
// everything, and what an API key may cost a day. A row opens its page; Start and Stop are words in a server's row.

const NOTHING: readonly SessionSummary[] = [];

/** `counted` is what the line counts; `work` is the part of it that a stop would cut. */
function MachineItem({ m, counted, work, warnings, now }: { m: Machine; counted: readonly SessionSummary[]; work: readonly SessionSummary[]; warnings: readonly PlacedWarning[]; now: number }) {
  // The copy of last time is not the hub's word: what a tap would do may be long done.
  const stale = useStore(app, (s) => s.stale);
  const does = nowOf(m, counted, now);
  const name = escapeRemote(m.name);
  // The second of two quick taps on Start is not one on Stop.
  const settled = useSettled(m.can.start ? "start" : "stop", true);
  const waits = settled ? "" : "pointer-events-none";
  return (
    <RackRow
      slot="machine-row"
      data-machine={m.id}
      part={m.id}
      region={name}
      icon={machineIcon(m)}
      on={does.making && m.state === "online"}
      name={<RemoteText text={m.name} />}
      heading
      dim={does.away}
      fact={m.fact ? <RemoteText text={m.fact} /> : null}
      line={<NowLine now={does} />}
      below={warnings.length > 0 ? <Notices warnings={warnings} first /> : null}
      href={href(["machines", m.id])}
      action={
        m.can.stop ? (
          <WordButton label={`Stop ${name}`} disabled={stale} className={waits} onClick={() => settled && void stopServer(m, work)}>
            Stop
          </WordButton>
        ) : m.can.start ? (
          <WordButton tone="main" label={`Start ${name}`} disabled={stale} className={waits} onClick={() => settled && void startServer()}>
            Start
          </WordButton>
        ) : null
      }
    />
  );
}

/** The list, and below it the hub with the limits. */
function Machines({ status, onLimits }: { status: DeploymentStatus; onLimits: () => void }) {
  const stale = useStore(app, (s) => s.stale);
  const sessions = useStore(app, (s) => s.sessions);
  const machines = useMachines();
  const now = useNow();
  const warnings = usePlacedWarnings(now);
  const connects = useConnects();
  const [counted, work] = useMemo(() => {
    const all = sortedSessions(sessions);
    return [countedByMachine(all, machines), workByMachine(all, machines)];
  }, [sessions, machines]);
  const ofHub = warnings.filter((w) => w.place.at === "hub");
  return (
    <>
      {machines.length === 0 ? <EmptyState title={EMPTY.computers} hint="Start Lunafold on the computer where your folders are, and it shows up here." /> : null}
      <Rack label="Your machines">
        {machines.map((m) => (
          <MachineItem key={m.id} m={m} counted={counted.get(m.id) ?? NOTHING} work={work.get(m.id) ?? NOTHING} warnings={warnings.filter((w) => w.place.at === "machine" && w.place.id === m.id && w.place.group === "line")} now={now} />
        ))}
        {connects.length > 0 ? <RackRow slot="connect-row" part="connect" icon={Plus} empty name={connectWords(connects)} href={CONNECT_HREF} /> : null}
      </Rack>
      <UnderRows className="flex flex-col gap-4 md:gap-5">
        {machines.length === 0 || machines.some((m) => m.kind === "server") ? null : (
          <p data-slot="no-server" className={QUIET_TEXT}>
            {EMPTY.server}
          </p>
        )}
        <Rack label="Your hub and its limits" className="mt-2 md:mt-4">
          <RackRow
            slot="hub-row"
            part="hub"
            region="Your hub"
            icon={Cloud}
            name="Your hub"
            heading
            line={
              <Loaded loading={stale} skeleton={<SkeletonValue className="w-28" />}>
                <span>{storedWords(status)}</span>
              </Loaded>
            }
            // In short, as for a machine: its page has the whole of it.
            below={ofHub.length > 0 ? <Notices warnings={ofHub} first /> : null}
            href={href(["machines", "hub"])}
            action={null}
          />
          {hasServer(status.machine) ? (
            <RackRow
              slot="limits-row"
              part="limits"
              icon={Gauge}
              name="Daily limits"
              heading
              line={
                <Loaded loading={stale} skeleton={<SkeletonValue className="w-40" />}>
                  {/* A limit is never cut: where it has no room on one line, it takes two. */}
                  <span className="block text-balance">{limitsWords(status.settings)}</span>
                </Loaded>
              }
              onOpen={onLimits}
              action={null}
            />
          ) : null}
        </Rack>
      </UnderRows>
    </>
  );
}

export function MachinesScreen() {
  const status = useStore(app, (s) => s.status);
  const stale = useStore(app, (s) => s.stale);
  const there = useMachinesThere();
  const machines = useMachines();
  const connects = useConnects();
  const { query } = useRoute();
  const [limits, setLimits] = useState(false);
  useEffect(askStored, []);
  // A sheet that an address asked for goes with it: the way back does not open it again.
  const leave = () => {
    setLimits(false);
    if (query.size > 0) navigate("#/machines", true);
  };
  return (
    <Page slot="machines-screen" title="Machines" place plus={false}>
      <Loaded loading={!there} skeleton={<SkeletonRack rows={5} />} className="gap-4 md:gap-5">
        {status ? <Machines status={status} onLimits={() => setLimits(true)} /> : null}
      </Loaded>
      <SlowLine active={!there || stale} className={SLOW} />
      {status && (limits || query.has("limits")) ? <LimitsSheet onClose={leave} /> : null}
      {status && query.has("connect") && connects.length > 0 ? <ConnectSheet kinds={connects} machines={machines} onClose={leave} /> : null}
    </Page>
  );
}
