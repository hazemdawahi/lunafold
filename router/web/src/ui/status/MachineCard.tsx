import { useState } from "react";
import { Cloud, Server } from "lucide-react";
import type { MachineSizesResponse, MachineStatus, SizeId } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { formatDuration, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Button, Modal, ModalActions, Notice, useAsync } from "../kit.tsx";
import { useNow } from "../hooks.ts";
import { CARD, Facts, Failed, Loading, Tile } from "../more/page.tsx";
import { Chip, type Tone } from "../sessions/SessionChip.tsx";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";

// Machine status and controls (files-api.md §13, modes.md §8).
//
// The card is laid out as one entry of a list: a head line with the machine's name, where it is and its state, then
// its facts and its buttons. Today a deployment has no machine or one (StatusScreen.tsx shows the card alone); when
// it has several (docs/LAUNCH.md item 21), the same card is one of a list, with the machine's own name as its title.

const STATE_TEXT: Record<string, string> = {
  not_configured: "Not set up",
  stopped: "Stopped",
  starting: "Starting",
  ready: "Running",
  draining: "Finishing turns",
  stopping: "Stopping",
  failed: "Failed to start",
  offline: "Offline",
};

const STATE_TONE: Record<string, Tone> = { ready: "green", starting: "violet", draining: "gold", stopping: "gold", failed: "red", offline: "red" };

function keepMachine(m: MachineStatus): void {
  app.set((s) => (s.status ? { status: { ...s.status, machine: m } } : {}));
}

/** Runs a machine action; on `machine_busy` asks before forcing (running turns are stopped). */
export async function withForce(action: (force: boolean) => Promise<MachineStatus>, what: string): Promise<MachineStatus | null> {
  try {
    return await action(false);
  } catch (e) {
    if (!isApiError(e, "machine_busy")) throw e;
    const n = Array.isArray(e.details.sessions) ? e.details.sessions.length : 0;
    const ok = await confirm(
      `${what} anyway?`,
      `${n === 1 ? "A session is" : `${n || "Some"} sessions are`} running a turn on the machine. ${what} now stops ${n === 1 ? "it" : "them"}; each continues when it runs again.`,
      `${what} now`,
      true,
    );
    if (!ok) return null;
    return action(true);
  }
}

/** A size's CPUs and memory, unless its label says them already, as the router's labels do ("Small: 2 shared CPUs, 4 GB"). */
function specsOf(s: { label: string; cpus: number; cpuKind: string; memoryMb: number }): string | null {
  const gb = Math.round(s.memoryMb / 1024);
  return s.label.includes(`${gb} GB`) ? null : `${s.cpus} ${s.cpuKind} CPU, ${gb} GB`;
}

/** The radio button of an option card, drawn the same in both themes: a ring, filled with the brand's violet when chosen. */
const RADIO =
  "mt-0.5 size-[18px] shrink-0 appearance-none rounded-full border-[1.5px] border-foreground/45 bg-transparent outline-none transition-[border-width,border-color] checked:border-[5.5px] checked:border-primary checked:bg-white disabled:border-foreground/20";

function SizesSheet({ current, onClose }: { current: SizeId | null; onClose(): void }) {
  const sizes = useAsync<MachineSizesResponse>(() => statusApi.machineSizes(), []);
  const [chosen, setChosen] = useState<SizeId | null>(current);
  const resize = async () => {
    if (!chosen) return;
    const m = await withForce((force) => statusApi.resizeMachine(chosen, force), "Resize");
    if (m) {
      keepMachine(m);
      toast("Resizing the machine…", "success");
      onClose();
    }
  };
  return (
    <Modal title="Machine size" onClose={onClose}>
      {sizes.loading && !sizes.data ? <Loading /> : null}
      <Failed error={sizes.error} onRetry={sizes.reload} />
      {sizes.data ? (
        <div role="radiogroup" aria-label="Sizes" className="flex flex-col gap-2">
          {sizes.data.sizes.map((s) => (
            <label
              key={s.id}
              data-slot="size-option"
              className={cn(
                "flex items-start gap-3 rounded-2xl border px-3.5 py-3 transition-colors has-checked:border-primary has-checked:bg-primary/[0.07] has-focus-visible:ring-[3px] has-focus-visible:ring-ring/50 dark:has-checked:border-brand-lilac/60 dark:has-checked:bg-brand-violet/[0.14]",
                s.available ? "cursor-pointer hover:bg-accent/50" : "text-muted-foreground",
              )}
            >
              <input type="radio" name="size" className={RADIO} checked={chosen === s.id} disabled={!s.available} onChange={() => setChosen(s.id)} />
              <span className="min-w-0 flex-1">
                <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[15px] leading-5 font-semibold">
                  {s.label}
                  {s.id === sizes.data!.current ? <Chip tone="violet">current</Chip> : null}
                </span>
                <span className="mt-0.5 block text-[13px] leading-5 text-muted-foreground">
                  {[specsOf(s), `$${s.pricePerHourUsd.toFixed(4)}/h`, `$${s.pricePerMonthUsd.toFixed(2)}/month always on`].filter(Boolean).join(" · ")}
                </span>
                {!s.available && s.unavailableReason ? <span className="mt-0.5 block text-[13px] leading-5 text-muted-foreground">{s.unavailableReason}</span> : null}
              </span>
            </label>
          ))}
        </div>
      ) : null}
      <ModalActions>
        <ActionButton variant="default" onClick={resize} disabled={!chosen || chosen === sizes.data?.current}>
          Resize
        </ActionButton>
      </ModalActions>
    </Modal>
  );
}

/** Where the machine is, in one line under its name: who runs it and in which region. */
function whereText(m: MachineStatus): string {
  return m.provider === "fly" ? "Fly.io" : m.provider === "own" ? "Own machine" : m.provider;
}

export function MachineCard({ m }: { m: MachineStatus }) {
  const now = useNow(1000);
  const [sizes, setSizes] = useState(false);
  const configured = m.provider !== "none" && m.state !== "not_configured";
  const canStart = configured && !m.alwaysOn && (m.state === "stopped" || m.state === "failed" || m.state === "offline");
  const canStop = configured && !m.alwaysOn && (m.state === "ready" || m.state === "starting" || m.state === "draining");
  const canResize = configured && m.provider === "fly";

  const start = async () => {
    keepMachine(await statusApi.startMachine());
    toast("Starting the machine…", "success");
  };
  const stop = async () => {
    const res = await withForce((force) => statusApi.stopMachine(force), "Stop");
    if (res) keepMachine(res);
  };

  return (
    <section data-slot="machine-card" aria-label="Cloud machine" className="min-w-0">
      <Card className={CARD}>
        <div className="flex items-center gap-3">
          <Tile icon={m.provider === "own" || m.provider === "local" ? Server : Cloud} />
          <div className="min-w-0 flex-1">
            <h2 className="text-[15px] leading-5 font-semibold">Cloud machine</h2>
            {configured ? (
              <p className="mt-0.5 truncate text-[13px] leading-5 text-muted-foreground">
                {whereText(m)}
                {m.region ? (
                  <>
                    {" · "}
                    <RemoteText text={m.region} />
                  </>
                ) : null}
              </p>
            ) : null}
          </div>
          <Chip tone={STATE_TONE[m.state] ?? "muted"} pulse={m.state === "starting"}>
            {STATE_TEXT[m.state] ?? m.state}
          </Chip>
        </div>
        {!configured ? (
          // Setup cannot add a machine to a deployment set up without one (machine-choice.ts), and a plain re-run leaves
          // a machine it set up alone: only recovery mints a machine device or an enrollment code (setup bootstrap.ts).
          <p className="text-sm leading-6 text-muted-foreground [&_code]:rounded-md [&_code]:bg-muted [&_code]:px-1.5 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-[13px] [&_code]:text-foreground">
            {m.provider === "none" ? (
              "This deployment has no cloud machine. While your laptop sleeps, its sessions wait."
            ) : m.provider === "own" ? (
              <>
                Your Linux machine has not enrolled. Run the command setup printed on it. Once its code is used or expired, run{" "}
                <code>lunafold setup --recover</code> on your laptop for a new one; every earlier device token, web session and
                app password then stops working.
              </>
            ) : (
              <>
                The machine has no device token, so it cannot connect. Run <code>lunafold setup --recover</code> on your laptop
                to give it one; every earlier device token, web session and app password then stops working.
              </>
            )}
          </p>
        ) : (
          <>
            <Facts>
              {m.size ? (
                <>
                  <dt>Size</dt>
                  <dd>
                    {m.size.label}
                    {specsOf(m.size) ? <span className="whitespace-nowrap text-muted-foreground"> ({specsOf(m.size)})</span> : null}
                  </dd>
                </>
              ) : null}
              {m.startedAt && m.state === "ready" ? (
                <>
                  <dt>Running since</dt>
                  <dd>{relativeTime(m.startedAt, now)}</dd>
                </>
              ) : null}
              {m.claudeCodeVersion ? (
                <>
                  <dt>Claude Code</dt>
                  <dd>{m.claudeCodeVersion}</dd>
                </>
              ) : null}
              {m.usageToday ? (
                <>
                  <dt>Today</dt>
                  <dd>
                    {formatDuration(m.usageToday.runS)} running{m.usageToday.apiCostUsd > 0 ? ` · $${m.usageToday.apiCostUsd.toFixed(2)} API` : ""}
                  </dd>
                </>
              ) : null}
            </Facts>
            {m.retry ? (
              <Notice tone="warn">
                Start attempt {m.retry.attempt} failed; next try{" "}
                {m.retry.nextAt <= now ? "now" : m.retry.nextAt - now < 60_000 ? `in ${Math.ceil((m.retry.nextAt - now) / 1000)} s` : relativeTime(m.retry.nextAt, now)}.
              </Notice>
            ) : null}
            {m.lastError ? <Notice tone="error">{describeError(m.lastError)}</Notice> : null}
            {m.alwaysOn ? <p className="text-[13px] leading-5 text-muted-foreground">This machine is always on; start and stop do not apply.</p> : null}
            {canStart || canStop || canResize ? (
              <div className="flex flex-wrap gap-2 *:flex-1 sm:*:flex-none">
                {canStart ? (
                  <ActionButton variant="default" onClick={start}>
                    Start
                  </ActionButton>
                ) : null}
                {canStop ? (
                  <ActionButton variant="outline" onClick={stop}>
                    Stop
                  </ActionButton>
                ) : null}
                {canResize ? (
                  <Button variant="outline" onClick={() => setSizes(true)}>
                    Change size
                  </Button>
                ) : null}
              </div>
            ) : null}
          </>
        )}
      </Card>
      {sizes ? <SizesSheet current={m.size?.id ?? null} onClose={() => setSizes(false)} /> : null}
    </section>
  );
}
