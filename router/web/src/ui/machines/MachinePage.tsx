import { useEffect, useMemo, useRef, useState, type ComponentType } from "react";
import { D, type DeploymentStatus, type Device, type SessionSummary, type WarningCode } from "../../contract.ts";
import { bigFilesApi } from "../../api/bigFiles.ts";
import { isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { addOf, useAdds } from "../../state/adds.ts";
import { app, refreshStatus, toast } from "../../state/app.ts";
import { onlyThere, type Said } from "../../state/bigFileWords.ts";
import { useHasList } from "../../state/list.ts";
import { removeCommand } from "../../state/listCommands.ts";
import { SERVER_ID, useMachines, type Machine } from "../../state/machines.ts";
import { optimistic } from "../../state/optimistic.ts";
import { useProjects, type ProjectView } from "../../state/projects.ts";
import type { PowerButton } from "../../state/serverPower.ts";
import { sortedSessions } from "../../state/sessions.ts";
import { withSessions } from "../../state/side.ts";
import { useStore } from "../../state/store.ts";
import { heldBack, heldWords, isFileWarning, loneFiles, syncSentence } from "../../state/syncWords.ts";
import { usePlacedWarnings, type PlacedWarning } from "../../state/warnings.ts";
import { NO_PROJECT_ON, ON, sinceWords } from "../../state/words.ts";
import { notSetUpWords } from "../../state/startWords.ts";
import { useSlide } from "../home/motion.tsx";
import { useNow, useOffline, useSettled } from "../hooks.ts";
import { Button, buttonClass, Field, Input, Modal, ModalActions, useModalClose } from "../kit.tsx";
import { CommandLine } from "../more/CopyLine.tsx";
import { useEmptyServer } from "../projects/known.ts";
import { href, navigate } from "../router.ts";
import { BigWords } from "../shared/BigWords.tsx";
import { EmptyState } from "../shared/EmptyState.tsx";
import { Sentence, SlowLine } from "../shared/Lines.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { LoneFiles } from "../shared/LoneFiles.tsx";
import { machineIcon } from "../shared/machineIcon.ts";
import { Notices } from "../shared/Notices.tsx";
import { Page } from "../shared/Page.tsx";
import { Disc, QUIET_TEXT, UnderRows, useRowPage, WordButton } from "../shared/Rack.tsx";
import { noRoomWords, waitsForYesWords } from "./connects.ts";
import { FactGrid } from "./FactGrid.tsx";
import { factsOf } from "./facts.ts";
import { todayFacts } from "./limits.ts";
import { GpuLine } from "./GpuLine.tsx";
import { addNow, countedByMachine, nowOf, powerNow, workByMachine } from "./now.ts";
import { NowLine } from "./NowLine.tsx";
import { PowerChange } from "./PowerChange.tsx";
import { startServer, stopServer, usePower, type PowerControl } from "./power.ts";
import { UnlockQuestion, useQuestions } from "./questions.ts";
import { backWords, removedWords } from "./restore.ts";
import { startErrorWords } from "./startErrors.ts";
import { StopSheet } from "./StopSheet.tsx";
import { ComputerValues } from "../values/ComputerValues.tsx";
import { ServerValues } from "../values/ServerValues.tsx";
import { useValuesView, ValuesRow } from "./ValuesRow.tsx";
import { MachineComing, PARTS, SLOW, useMachinesThere } from "./waiting.tsx";
import { cn } from "@/lib/utils";

// One machine (files-api.md §12, §13): what it does now, what it is, and what the owner can do with it: start it, stop it,
// give it a name, remove it (D-410). Removing one needs the unlock (auth.md §4.4). The page with sessions of our own adds
// those that are here, and the agents that run them (OurMachines.tsx).

/** What a machine's page has with sessions of our own. */
export interface MachineParts {
  Sessions: ComponentType<{ m: Machine; sessions: readonly SessionSummary[]; machines: readonly Machine[]; projects: readonly ProjectView[]; now: number }>;
  /** `warnings`: what is to say about its agents and tools. */
  Agents: ComponentType<{ m: Machine; warnings: readonly PlacedWarning[]; now: number }>;
}

/** About the sign-in of an agent that runs our own sessions: without them nothing here signs in. */
const SIGN_IN: ReadonlySet<string> = new Set<WarningCode>(["agent_token_expiring", "agent_login_expiring", "api_key_billing"]);

const PAGE_LINK = "rounded-sm underline decoration-1 underline-offset-[3px] outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50";

/** Changes a machine on the page; null takes it away. */
function patchDevice(id: string, patch: Partial<Device> | null): void {
  app.set((s) => {
    if (!s.status) return {};
    const devices = s.status.devices.flatMap((x) => (x.deviceId !== id ? [x] : patch ? [{ ...x, ...patch }] : []));
    return { status: { ...s.status, devices } };
  });
}

/** The name changes on the page at once, and is put back when the hub does not take it. */
const rename = (d: Device, name: string): Promise<boolean> =>
  optimistic(
    () => {
      patchDevice(d.deviceId, { name });
      return () => patchDevice(d.deviceId, { name: d.name });
    },
    () =>
      statusApi.renameDevice(d.deviceId, name).catch((e: unknown) => {
        throw isApiError(e, "already_exists") ? new Error("Another machine has this name.") : e;
      }),
    "Not renamed.",
  );

function RenameForm({ d }: { d: Device }) {
  const close = useModalClose();
  const [name, setName] = useState(d.name);
  const clean = name.trim();
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        if (clean !== d.name) void rename(d, clean);
        close();
      }}
    >
      <Field label="Name">
        <Input autoFocus value={name} maxLength={D.deviceNameMaxChars} onChange={(e) => setName(e.currentTarget.value)} />
      </Field>
      <ModalActions>
        <Button type="submit" disabled={!clean || clean.length > D.deviceNameMaxChars}>
          Save
        </Button>
      </ModalActions>
    </form>
  );
}

/** The question waits this long at most for what the hub says of the files that only this machine has. */
const ASKS_MS = 3000;

/** What nobody has once this machine is gone; undefined until the hub has answered, null when there is nothing. */
function useOnlyThere(d: Device): Said | null | undefined {
  const [said, setSaid] = useState<Said | null | undefined>(d.capabilities?.includes("data") ? undefined : null);
  useEffect(() => {
    if (!d.capabilities?.includes("data")) return;
    let open = true;
    const answer = (words: Said | null) => open && setSaid((before) => (before === undefined ? words : before));
    const late = setTimeout(answer, ASKS_MS, null);
    bigFilesApi.only(d.deviceId).then((only) => answer(onlyThere(only)), () => answer(null));
    return () => {
      open = false;
      clearTimeout(late);
    };
    // As it was when the question was asked.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return said;
}

function RemoveQuestion({ m, d, machines, sessions, onRemoving, onClose }: { m: Machine; d: Device; machines: readonly Machine[]; sessions: readonly SessionSummary[]; onRemoving(): void; onClose(): void }) {
  const server = d.kind === "machine";
  // As it was asked: the hub says that the sessions have gone on before this goes.
  const [goesOnElsewhere] = useState(() => (server ? null : removedWords(m, machines, sessions)));
  // They came in through this computer, and their own sign-ins go on without it (auth.md §3.1).
  const added = machines.filter((m) => m.device?.addedBy === d.deviceId);
  const only = useOnlyThere(d);
  if (only === undefined) return null;
  return (
    <UnlockQuestion
      title={`Remove ${escapeRemote(d.name)}?`}
      verb="Remove"
      reason="Remove a machine"
      onClose={onClose}
      run={async () => {
        onRemoving();
        await statusApi.deleteDevice(d.deviceId);
        navigate("#/machines", true);
        patchDevice(d.deviceId, null);
        toast("Removed.", "success");
        void refreshStatus().catch(() => undefined);
      }}
    >
      <p>{server ? (withSessions() ? "It is signed out at once. Its files and the sign-ins of its agents stay on it. To use it again, add it again." : "It is signed out at once. A job that runs there stops. Its files stay on it. To use it again, add it again.") : "It is signed out at once. Its files stay on it, and stop syncing until you set Lunafold up on it again."}</p>
      {only ? (
        <p data-slot="only-there">
          <BigWords of={only} />
        </p>
      ) : null}
      {goesOnElsewhere ? (
        <p data-slot="its-sessions">
          <Sentence text={goesOnElsewhere} />
        </p>
      ) : null}
      {added.map((m) => (
        <p key={m.id}>
          <RemoteText text={m.name} />, the server that it added, stays connected.
        </p>
      ))}
    </UnlockQuestion>
  );
}

/**
 * Start or Stop, where the hub has the server's power. It is one button for both, and stays while the server goes off: what
 * is under it does not jump, and a keyboard keeps its place.
 */
function Power({ m, work }: { m: Machine; work: readonly SessionSummary[] }) {
  // The copy of last time is not the hub's word: what a tap would do may be long done.
  const stale = useStore(app, (s) => s.stale);
  const { start, stop } = m.can;
  const goes = m.server !== null && !m.server.alwaysOn && m.state === "stopping";
  // The second of two quick taps on Start is not one on Stop.
  const settled = useSettled(start ? "start" : "stop", true);
  if (!start && !stop && !goes) return null;
  return (
    <Button variant={start ? "default" : "outline"} disabled={stale} busy={goes} onClick={() => settled && void (start ? startServer() : stopServer(m, work))} className={cn("max-sm:w-full", !settled && "pointer-events-none")}>
      {start ? "Start" : "Stop"}
    </Button>
  );
}

/**
 * The same for a server of the owner's own: one button, and beside it the way back while it stops. On its way it keeps the
 * button's place where there is nothing to tap, for the same reasons.
 */
function OwnPower({ m, control }: { m: Machine; control: PowerControl }) {
  const stale = useStore(app, (s) => s.stale);
  const { card, busy, press } = control;
  const goes = m.state === "stopping" ? "Stop" : m.state === "starting" ? "Start" : null;
  const main = card.button;
  // What stands under a finger changes with the server: the second of two quick taps on Stop is not one on Stop now.
  const settled = useSettled(main?.words ?? goes ?? "", true);
  if (!main && !goes) return null;
  const waits = cn("max-sm:flex-1", !settled && "pointer-events-none");
  return (
    <div data-slot="machine-power" className="flex shrink-0 gap-2.5 max-sm:w-full">
      {card.second && !ofKey(card.second) ? (
        <Button variant="outline" disabled={stale} busy={busy} onClick={() => settled && press(card.second!)} className={waits}>
          {card.second.words}
        </Button>
      ) : null}
      <Button key="main" variant={main?.words === "Start" ? "default" : "outline"} disabled={stale} busy={busy || !main} onClick={() => settled && main && press(main)} className={waits}>
        {main?.words ?? goes}
      </Button>
    </div>
  );
}

/** The start key's one tap stands in line with its words, below the others (power.md §8.6). */
const ofKey = (b: PowerButton) => b.action === "start_key" || b.action === "drop_key";

/** What is to say about a server's Stop and Start, one line for each thing, and the start key's one tap. */
function PowerNotes({ control }: { control: PowerControl }) {
  const stale = useStore(app, (s) => s.stale);
  const { card, busy, press } = control;
  const offers = card.second && ofKey(card.second) ? card.second : null;
  const lines = card.note?.split("\n") ?? [];
  const offer = offers ? lines.pop() : undefined;
  return (
    <div data-slot="power-notes" className={cn(QUIET_TEXT, "mt-0.5 flex flex-col gap-0.5")}>
      {lines.map((line, i) => (
        <p key={i}>
          <Sentence text={line} />
          {card.page && i === lines.length - 1 ? (
            <>
              {" "}
              <a href={card.page.href} target="_blank" rel="noopener noreferrer" className={PAGE_LINK}>
                {card.page.words}
              </a>
            </>
          ) : null}
        </p>
      ))}
      {offers ? (
        <p data-slot="start-key" className="flex flex-wrap items-center gap-x-3">
          {offer}
          {/* In line with the words above it where it has a line of its own. */}
          <WordButton tone={offers.action === "start_key" ? "main" : "quiet"} className="-my-2 -ml-3" disabled={stale || busy} onClick={() => press(offers)}>
            {offers.words}
          </WordButton>
        </p>
      ) : null}
    </div>
  );
}

/** What it does now, since when, its power, and how far its files are (`sync`). `work` is what a stop would cut. */
function Head({ m, sync, empty, counted, work, control, now }: { m: Machine; sync: string | null; empty: boolean; counted: readonly SessionSummary[]; work: readonly SessionSummary[]; control: PowerControl | null; now: number }) {
  const add = addOf(m, useAdds());
  const does = add ? addNow(add) : powerNow(nowOf(m, counted, now), m, control?.card.line);
  // While it is on, what it works on says more than its power does.
  const says = control && m.power?.state !== "on" ? control.card : null;
  const s = m.server;
  const setUp = m.state !== "not_set_up";
  // The card of a server that is off has its own lines.
  const back = m.state === "online" ? backWords(m.device) : null;
  const started = m.state === "online" && s?.startedAt ? `On ${sinceWords(s.startedAt, now)}` : null;
  // Without sessions of our own "On" is all that its line says: since when stands there too, and not once more below.
  const line = started && !withSessions() && does.text === ON ? { ...does, text: started } : does;
  const more = says ? [] : [
    back && back !== does.text ? `${back}.` : "",
    s?.lastError ? startErrorWords(s.lastError) : "",
    started && withSessions() ? `${started}.` : "",
    s?.alwaysOn && setUp && !m.power && app.get().status?.awake?.includes("power") ? "It is always on: Lunafold does not start or stop it." : "",
  ].filter(Boolean);
  return (
    <section data-slot="machine-card" aria-label={escapeRemote(m.name)} className="flex flex-col gap-4 sm:flex-row sm:items-center">
      {/* As high as it is with the line of what goes on there, so that nothing moves when that ends. */}
      <div className="flex min-h-15 min-w-0 flex-1 items-center gap-4">
        <Disc icon={machineIcon(m)} on={does.making && m.state === "online"} className="size-14 [&>svg]:size-6" />
        <div className="min-w-0 flex-1">
          <div data-slot="machine-now" className={cn("relative type-title", does.making && "mb-4")}>
            {says?.session ? (
              <a href={href(["s", says.session])} className={cn(PAGE_LINK, "text-inherit")}>
                <RemoteText text={says.line} />
              </a>
            ) : (
              <NowLine now={line} whole />
            )}
          </div>
          {more.length > 0 ? <p className={cn(QUIET_TEXT, "mt-0.5")}>{more.join(" ")}</p> : null}
          {control?.card.note ? <PowerNotes control={control} /> : null}
          {empty ? (
            <p data-slot="no-projects" className={cn(QUIET_TEXT, "mt-0.5")}>
              {NO_PROJECT_ON}
            </p>
          ) : null}
          {sync !== null ? (
            // Empty while nobody knows it: the line comes to its place.
            <p data-slot="machine-sync" className={cn(QUIET_TEXT, "mt-0.5 min-h-[1lh] tabular-nums [overflow-wrap:anywhere]")}>
              <Sentence text={sync} />
            </p>
          ) : null}
        </div>
      </div>
      {control ? <OwnPower m={m} control={control} /> : <Power m={m} work={work} />}
      {control?.sheet ? <StopSheet sheet={control.sheet} onYes={control.press} onClose={control.close} /> : null}
      <PowerChange m={m} />
    </section>
  );
}

/**
 * With a list of machines one goes by a new signed list alone, which a computer makes (contracts/trust.md §18): the hub could only
 * take its token, and would give it another. So the page has the command. A computer cannot take itself off while another one is
 * there, and the last one only by an uninstall.
 */
function HowToRemove({ m, machines }: { m: Machine; machines: readonly Machine[] }) {
  const computers = machines.filter((x) => x.kind === "computer").length;
  const [where, text] =
    m.kind === "server" ? ["To remove it, on one of your computers", removeCommand(m)] : computers > 1 ? ["To remove it, on another of your computers", removeCommand(m)] : ["To take Lunafold off your only computer, there", "npx lunafold uninstall"];
  return (
    <div data-slot="machine-remove" className="max-w-xl">
      <CommandLine label="Remove it: command" where={where} text={text} />
    </div>
  );
}

/** All of its page under the title. */
function Whole({ m, status, ours, onRemoving }: { m: Machine; status: DeploymentStatus; ours?: MachineParts; onRemoving: () => void }) {
  const stale = useStore(app, (s) => s.stale);
  const away = useOffline();
  const sessions = useStore(app, (s) => s.sessions);
  const machines = useMachines();
  const projects = useProjects();
  const empty = useEmptyServer(projects)(m);
  const now = useNow();
  const under = useSlide<HTMLDivElement>();
  const warnings = usePlacedWarnings(now);
  const [open, setOpen] = useState<"rename" | "remove" | null>(null);
  const values = useValuesView(m);
  const control = usePower(m, now);
  const all = useMemo(() => sortedSessions(sessions), [sessions]);
  const [counted, work] = useMemo(() => [countedByMachine(all, machines), workByMachine(all, machines)], [all, machines]);
  const { server: s, device: d } = m;
  const listed = useHasList();
  const mine = (group: "line" | "tools") => warnings.filter((w) => w.place.at === "machine" && w.place.id === m.id && w.place.group === group && !isFileWarning(w));
  const lone = loneFiles(m, warnings, now, true);
  const held = heldWords(m, warnings);
  // What the hub said before it went away is no word about now. The line keeps its place until there is one.
  const room = d?.fileSync?.noRoom;
  const says = stale || away ? null : room ? noRoomWords(room) : syncSentence(d?.fileSync, { spaces: status.spaces, ...heldBack(m, warnings), now });
  const sync = d?.waitsForYes ? waitsForYesWords(d.waitsForYes) : d?.fileSync ? (says ?? "") : null;
  // The server goes on also after that computer was removed.
  const by = d?.addedBy ? [{ label: "Added by", value: machines.find((x) => x.device?.deviceId === d.addedBy)?.name ?? "A computer that is gone" }] : [];
  // The version of an agent belongs to what sleeps in this version (contracts/launch.md §1). The copy of last time does not say what is
  // awake: with a list of machines nothing of it is there, and without one it stands as it did, so that nothing moves.
  const agents = withSessions() || (stale ? !listed : app.get().status?.awake?.includes("agent_state") === true);
  const facts = [...factsOf(m, stale, agents), ...by, ...(s && app.get().status?.awake?.includes("budgets") ? todayFacts(s, status.settings) : [])];
  const tools = mine("tools");
  const help = m.state === "not_set_up" && s ? notSetUpWords(s.provider) : null;
  const close = () => setOpen(null);
  return (
    <>
      <Head m={m} sync={sync} empty={empty} counted={counted.get(m.id) ?? []} work={work.get(m.id) ?? []} control={control} now={now} />
      {help ? (
        // A server that setup made and that never got its key: a plain re-run leaves it alone, and only recovery mints a
        // device or an enrollment code for one (setup bootstrap.ts). One that an add brings in is not in this state.
        <p data-slot="machine-help" className="max-w-xl type-read">
          <Sentence text={[help.line, help.help].filter(Boolean).join(" ")} />
        </p>
      ) : null}
      <LoneFiles {...lone} held={held} coming={stale ? d?.fileSync?.problemCount : 0} />
      <div ref={under} className={cn("flex min-w-0 flex-col", PARTS)}>
        <Notices warnings={ours ? mine("line") : [...mine("line"), ...tools.filter((w) => !SIGN_IN.has(w.warning.code))]} />
        <GpuLine m={m} control={control} />
        <FactGrid facts={facts} />
        {ours ? <ours.Sessions m={m} sessions={all} machines={machines} projects={projects} now={now} /> : null}
        {(ours && tools.length > 0) || d ? (
          <UnderRows className={cn("flex flex-col", PARTS)}>
            {ours ? <ours.Agents m={m} warnings={tools} now={now} /> : null}
            {listed ? <ServerValues m={m} view={values.view} /> : <ValuesRow m={m} sessions={all} view={values.view} reload={values.reload} />}
            <ComputerValues m={m} view={values.view} reload={values.reload} />
            {d && listed ? <HowToRemove m={m} machines={machines} /> : null}
            {/* Not over the copy of last time: what is above it (its agents, its values) comes with the hub's answer, and would push it down. */}
            {d && !listed ? (
              <Loaded loading={stale || values.coming} skeleton={null}>
                <div data-slot="machine-actions" className="flex flex-wrap gap-2">
                  <Button variant="outline" onClick={() => setOpen("rename")}>
                    Rename
                  </Button>
                  <Button variant="danger" onClick={() => setOpen("remove")}>
                    {m.kind === "server" ? "Remove this server" : "Remove this computer"}
                  </Button>
                </div>
              </Loaded>
            ) : null}
          </UnderRows>
        ) : null}
      </div>
      {open === "rename" && d ? (
        <Modal title={m.kind === "server" ? "Rename this server" : "Rename this computer"} onClose={close}>
          <RenameForm d={d} />
        </Modal>
      ) : null}
      {open === "remove" && d ? <RemoveQuestion m={m} d={d} machines={machines} sessions={all} onRemoving={onRemoving} onClose={close} /> : null}
    </>
  );
}

export function MachinePage({ id, ours }: { id: string; ours?: MachineParts }) {
  const status = useStore(app, (s) => s.status);
  const stale = useStore(app, (s) => s.stale);
  const there = useMachinesThere();
  const machines = useMachines();
  // While the owner removes it the page stays as it is until the list takes its place: the hub may say first that it is gone.
  const removing = useRef<Machine | null>(null);
  // The page of a server without a device goes on as that server's once it has one.
  const m = machines.find((x) => x.id === id || (id === SERVER_ID && x.server !== null && x.server.deviceId === status?.machine.deviceId)) ?? removing.current;
  useRowPage(href(["machines", id]));
  useQuestions();
  if (status && !m) {
    return (
      <Page slot="machine-page" title="Machine" backHref="#/machines">
        <EmptyState
          whole
          title="This machine is gone."
          action={
            <a href="#/machines" className={buttonClass({ variant: "outline" })}>
              All machines
            </a>
          }
        />
      </Page>
    );
  }
  return (
    <Page slot="machine-page" title={m ? <RemoteText text={m.name} /> : "Machine"} backHref="#/machines">
      <Loaded loading={!there} skeleton={<MachineComing />} className={PARTS}>
        {status && m ? <Whole m={m} status={status} ours={ours} onRemoving={() => void (removing.current = m)} /> : null}
      </Loaded>
      <SlowLine active={!there || stale} className={SLOW} />
    </Page>
  );
}
