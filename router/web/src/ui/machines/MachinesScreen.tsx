import { useEffect, useMemo, useRef, useState, type ComponentType } from "react";
import { Cloud, Plus } from "lucide-react";
import type { DeploymentStatus, ServerAdd, SessionSummary } from "../../contract.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { addOf, getsReady, useAdds } from "../../state/adds.ts";
import { app, askStored } from "../../state/app.ts";
import { useHasList } from "../../state/list.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { useProjects } from "../../state/projects.ts";
import { sortedSessions } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { syncAlert } from "../../state/syncAlert.ts";
import { isFileWarning } from "../../state/syncWords.ts";
import { usePlacedWarnings, type PlacedWarning } from "../../state/warnings.ts";
import { EMPTY, NO_PROJECT_ON } from "../../state/words.ts";
import { useNow, useSettled } from "../hooks.ts";
import { useEmptyServer } from "../projects/known.ts";
import { href, navigate, useRoute } from "../router.ts";
import { EmptyState } from "../shared/EmptyState.tsx";
import { SlowLine } from "../shared/Lines.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { machineIcon } from "../shared/machineIcon.ts";
import { Notices } from "../shared/Notices.tsx";
import { Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow, SkeletonRack, UnderRows, WordButton } from "../shared/Rack.tsx";
import { SkeletonValue } from "../shared/Skeletons.tsx";
import { ConnectByCommand } from "./ConnectByCommand.tsx";
import { ConnectSheet } from "./ConnectSheet.tsx";
import { CONNECT_HREF, connectWords, offersLine, useConnects } from "./connects.ts";
import { storedWords } from "./hub.ts";
import { addNow, countedByMachine, nowOf, powerNow, workByMachine, type Now } from "./now.ts";
import { NowLine } from "./NowLine.tsx";
import { PowerChange } from "./PowerChange.tsx";
import { startServer, stopServer, usePower } from "./power.ts";
import { useQuestions } from "./questions.ts";
import { StopSheet } from "./StopSheet.tsx";
import { SLOW, useMachinesThere } from "./waiting.tsx";

// Machines: every computer and every server in one list, each with what it does now. Below them the hub, which keeps
// everything. A row opens its page; Start and Stop are words in a server's row. The page with sessions of our own adds
// what they may cost a day (OurMachines.tsx).

/** What the list has with sessions of our own. */
export interface ListParts {
  /** Said while there is no server. */
  NoServer: ComponentType;
  LimitsRow: ComponentType<{ status: DeploymentStatus; onOpen: () => void }>;
  LimitsSheet: ComponentType<{ onClose: () => void }>;
}

const NOTHING: readonly SessionSummary[] = [];

/** A new server that is not there yet, in the shape of the others' rows. */
const comingServer = (a: ServerAdd): Machine => ({ id: a.addId, kind: "server", name: a.name ?? "", fact: null, state: "offline", since: null, startsNew: false, can: { start: false, stop: false }, sessions: 0, device: null, server: null, power: null });

/**
 * `line` is what it does, as far as its power has nothing else to say. `work` is the part of what its line counts that a
 * stop would cut. `opens` is where the row leads: its own page, the sheet for a server that asks or whose add stopped, and
 * nowhere for one that only gets ready.
 */
function MachineItem({ m, line, part, opens, work, warnings, empty = false, now }: { m: Machine; line: Now; part: string; opens: string | undefined; work: readonly SessionSummary[]; warnings: readonly PlacedWarning[]; empty?: boolean; now: number }) {
  // The copy of last time is not the hub's word: what a tap would do may be long done.
  const stale = useStore(app, (s) => s.stale);
  const name = escapeRemote(m.name);
  const control = usePower(m, now);
  const does = powerNow(line, m, control?.card.line);
  const files = syncAlert(m, now);
  // In a row only Stop and Start: what else there is to tap while it goes on or off is on its page.
  const main = control?.card.button;
  const own = main && (main.words === "Stop" || main.words === "Start") ? main : null;
  // The second of two quick taps on Start is not one on Stop.
  const settled = useSettled(own?.action ?? (m.can.start ? "start" : "stop"), true);
  const waits = settled ? "" : "pointer-events-none";
  return (
    <RackRow
      slot="machine-row"
      data-machine={m.id}
      part={part}
      region={name}
      icon={machineIcon(m)}
      on={does.making && m.state === "online"}
      name={<RemoteText text={m.name} />}
      heading
      dim={does.away}
      fact={m.fact ? <RemoteText text={m.fact} /> : null}
      line={
        <>
          <NowLine now={does} />
          <PowerChange m={m} />
          {control?.sheet ? <StopSheet sheet={control.sheet} onYes={control.press} onClose={control.close} /> : null}
        </>
      }
      below={
        warnings.length > 0 || files || empty ? (
          <>
            {warnings.length > 0 || files ? <Notices warnings={warnings} lead={files} first /> : null}
            {empty ? (
              <p data-slot="no-projects" className={QUIET_TEXT}>
                {NO_PROJECT_ON}
              </p>
            ) : null}
          </>
        ) : null
      }
      href={opens}
      action={
        control ? (
          own ? (
            <WordButton tone={own.action === "start" ? "main" : "quiet"} label={`${own.words} ${name}`} disabled={stale || control.busy} className={waits} onClick={() => settled && control.press(own)}>
              {own.words}
            </WordButton>
          ) : null
        ) : m.can.stop ? (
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

/** The list, and below it the hub. */
function Machines({ status, ours, onLimits }: { status: DeploymentStatus; ours?: ListParts; onLimits: () => void }) {
  const stale = useStore(app, (s) => s.stale);
  const sessions = useStore(app, (s) => s.sessions);
  const machines = useMachines();
  const empty = useEmptyServer(useProjects());
  const now = useNow();
  const warnings = usePlacedWarnings(now);
  const connects = useConnects();
  // The first one began first, as the servers stand: most keep their place when they are there.
  const adds = useAdds().filter((a) => a.name !== null).reverse();
  const [counted, work] = useMemo(() => {
    const all = sortedSessions(sessions);
    return [countedByMachine(all, machines), workByMachine(all, machines)];
  }, [sessions, machines]);
  const ofHub = warnings.filter((w) => w.place.at === "hub");
  // One that came in and was not heard yet is among the machines already: its add is its line. Any other has a row of its
  // own. The hub drops an add once its server is there, and its row stays the same one, so that nothing blinks.
  const cameBy = useRef(new Map<string, string>()).current;
  for (const a of adds) if (a.deviceId) cameBy.set(a.deviceId, a.addId);
  const coming = adds.filter((a) => !machines.some((m) => m.id === a.deviceId));
  const rows: Array<Parameters<typeof MachineItem>[0]> = [
    ...machines.map((m) => {
      const add = addOf(m, adds);
      return {
        m,
        part: cameBy.get(m.id) ?? m.id,
        line: add ? addNow(add) : nowOf(m, counted.get(m.id) ?? NOTHING, now),
        opens: href(["machines", m.id]),
        work: work.get(m.id) ?? NOTHING,
        warnings: warnings.filter((w) => w.place.at === "machine" && w.place.id === m.id && w.place.group === "line" && !isFileWarning(w)),
        empty: empty(m),
        now,
      };
    }),
    ...coming.map((a) => ({ m: comingServer(a), part: a.addId, line: addNow(a), opens: getsReady(a) ? undefined : CONNECT_HREF, work: NOTHING, warnings: [], now })),
  ];
  return (
    <>
      {machines.length === 0 ? <EmptyState title={EMPTY.computers} hint="Start Lunafold on the computer where your folders are, and it shows up here." /> : null}
      <Rack label="Your machines">
        {rows.map((row) => (
          <MachineItem key={row.part} {...row} />
        ))}
        {connects.length > 0 ? <RackRow slot="connect-row" part="connect" icon={Plus} empty name={connectWords(connects)} href={CONNECT_HREF} /> : null}
      </Rack>
      <UnderRows className="flex flex-col gap-4 md:gap-5">
        {!ours || machines.length === 0 || coming.length > 0 || machines.some((m) => m.kind === "server") ? null : <ours.NoServer />}
        <Rack label={ours ? "Your hub and its limits" : "Your hub"} className="mt-2 md:mt-4">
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
          {ours ? <ours.LimitsRow status={status} onOpen={onLimits} /> : null}
        </Rack>
      </UnderRows>
    </>
  );
}

export function MachinesScreen({ ours }: { ours?: ListParts }) {
  const status = useStore(app, (s) => s.status);
  const stale = useStore(app, (s) => s.stale);
  const there = useMachinesThere();
  const machines = useMachines();
  const connects = useConnects();
  const listed = useHasList();
  const adds = useAdds();
  const { query } = useRoute();
  const [limits, setLimits] = useState(false);
  useEffect(askStored, []);
  useQuestions();
  // A sheet that an address asked for goes with it: the way back does not open it again.
  const leave = () => {
    setLimits(false);
    if (query.size > 0) navigate("#/machines", true);
  };
  // It opens where there is something to add or to answer, and stays while a server comes in, which can be the last that the
  // hub takes.
  const asked = status !== null && query.has("connect");
  const connecting = useRef(false);
  connecting.current = asked && (connecting.current || connects.length > 0 || adds.some((a) => a.name !== null));
  return (
    <Page slot="machines-screen" title="Machines" {...(ours ? { place: true, plus: false } : { backHref: "#/" })}>
      <Loaded loading={!there} skeleton={<SkeletonRack rows={5} />} className="gap-4 md:gap-5">
        {status ? <Machines status={status} ours={ours} onLimits={() => setLimits(true)} /> : null}
      </Loaded>
      <SlowLine active={!there || stale} className={SLOW} />
      {ours && status && (limits || query.has("limits")) ? <ours.LimitsSheet onClose={leave} /> : null}
      {connecting.current && listed ? <ConnectByCommand machines={machines} onClose={leave} /> : connecting.current ? <ConnectSheet kinds={connects} line={offersLine(status)} machines={machines} onClose={leave} /> : null}
    </Page>
  );
}
