import { useState } from "preact/hooks";
import type { MachineSizesResponse, MachineStatus, SizeId } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { formatDuration, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, ErrorBanner, Pill, Sheet, Spinner, useAsync } from "../kit.tsx";
import { useNow } from "../hooks.ts";

// Machine status and controls (files-api.md §13, modes.md §8).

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

const STATE_KIND: Record<string, string> = { ready: "ok", starting: "accent", draining: "warn", stopping: "warn", failed: "danger", offline: "danger" };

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
    <Sheet title="Machine size" onClose={onClose}>
      {sizes.loading && !sizes.data ? <Spinner /> : null}
      <ErrorBanner error={sizes.error} onRetry={sizes.reload} />
      {sizes.data ? (
        <div class="list" role="radiogroup" aria-label="Sizes">
          {sizes.data.sizes.map((s) => (
            <label key={s.id} class="list-item" style={{ opacity: s.available ? 1 : 0.55 }}>
              <input type="radio" name="size" checked={chosen === s.id} disabled={!s.available} onChange={() => setChosen(s.id)} />
              <span class="main">
                <span class="title">
                  {s.label}
                  {s.id === sizes.data!.current ? " (current)" : ""}
                </span>
                <span class="meta">
                  {s.cpus} {s.cpuKind} CPU · {Math.round(s.memoryMb / 1024)} GB · ${s.pricePerHourUsd.toFixed(4)}/h · ${s.pricePerMonthUsd.toFixed(2)}/month always on
                </span>
                {!s.available && s.unavailableReason ? <span class="meta">{s.unavailableReason}</span> : null}
              </span>
            </label>
          ))}
        </div>
      ) : null}
      <div class="actions">
        <ActionButton class="btn primary block" onClick={resize} disabled={!chosen || chosen === sizes.data?.current}>
          Resize
        </ActionButton>
      </div>
    </Sheet>
  );
}

export function MachineCard({ m }: { m: MachineStatus }) {
  const now = useNow(1000);
  const [sizes, setSizes] = useState(false);
  const configured = m.provider !== "none" && m.state !== "not_configured";
  const canStart = configured && !m.alwaysOn && (m.state === "stopped" || m.state === "failed" || m.state === "offline");
  const canStop = configured && !m.alwaysOn && (m.state === "ready" || m.state === "starting" || m.state === "draining");

  const start = async () => {
    keepMachine(await statusApi.startMachine());
    toast("Starting the machine…", "success");
  };
  const stop = async () => {
    const res = await withForce((force) => statusApi.stopMachine(force), "Stop");
    if (res) keepMachine(res);
  };

  return (
    <section class="card" aria-label="Cloud machine">
      <h2>
        Cloud machine <Pill kind={STATE_KIND[m.state] ?? ""}>{STATE_TEXT[m.state] ?? m.state}</Pill>
      </h2>
      {!configured ? (
        // Setup cannot add a machine to a deployment set up without one (machine-choice.ts), and a plain re-run leaves
        // a machine it set up alone: only recovery mints a machine device or an enrollment code (setup bootstrap.ts).
        <p class="muted small-text" style={{ margin: 0 }}>
          {m.provider === "none" ? (
            "This deployment has no cloud machine, so sessions pause while your laptop sleeps."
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
          <dl class="kv">
            <dt>Provider</dt>
            <dd>{m.provider === "fly" ? "Fly.io" : m.provider === "own" ? "Own machine" : m.provider}</dd>
            {m.size ? (
              <>
                <dt>Size</dt>
                <dd>
                  {m.size.label} ({m.size.cpus} CPU, {Math.round(m.size.memoryMb / 1024)} GB)
                </dd>
              </>
            ) : null}
            {m.region ? (
              <>
                <dt>Region</dt>
                <dd>
                  <RemoteText text={m.region} />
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
          </dl>
          {m.retry ? (
            <div class="banner" style={{ marginTop: "10px" }}>
              Start attempt {m.retry.attempt} failed; next try {m.retry.nextAt > now ? `in ${Math.ceil((m.retry.nextAt - now) / 1000)} s` : "now"}.
            </div>
          ) : null}
          {m.lastError ? (
            <div class="banner error" style={{ marginTop: "10px" }}>
              {describeError(m.lastError)}
            </div>
          ) : null}
          {m.alwaysOn ? <p class="muted small-text">This machine is always on; start and stop do not apply.</p> : null}
          <div class="row-actions">
            {canStart ? (
              <ActionButton class="btn primary" onClick={start}>
                Start
              </ActionButton>
            ) : null}
            {canStop ? (
              <ActionButton class="btn" onClick={stop}>
                Stop
              </ActionButton>
            ) : null}
            {m.provider === "fly" ? (
              <button class="btn" onClick={() => setSizes(true)}>
                Change size
              </button>
            ) : null}
          </div>
        </>
      )}
      {sizes ? <SizesSheet current={m.size?.id ?? null} onClose={() => setSizes(false)} /> : null}
    </section>
  );
}
