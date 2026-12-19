import { Fragment } from "preact";
import type { DeploymentStatus, Mode, Warning } from "../../contract.ts";
import { statusApi } from "../../api/routes.ts";
import { formatBytes, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, refreshStatus, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, Icon, Pill, reportError, Spinner, TopBar } from "../kit.tsx";
import { useNow } from "../hooks.ts";
import { href } from "../router.ts";
import { GuardCard } from "./GuardCard.tsx";
import { MachineCard } from "./MachineCard.tsx";

// Deployment status, mode switch, machine, guards and warnings (files-api.md §13–§14, modes.md §3, §9).

const MODES: Array<{ id: Mode; label: string; text: string }> = [
  {
    id: "auto",
    label: "Auto",
    text: "Sessions run on your laptop while it is awake, and move to the cloud machine when it sleeps. A session on the cloud machine stays there until you switch it to your laptop.",
  },
  { id: "laptop", label: "Laptop", text: "Sessions run only on your laptop; they pause while it is away." },
  { id: "cloud", label: "Cloud", text: "Sessions run on the cloud machine, even while your laptop is awake." },
];

export async function switchMode(status: DeploymentStatus, mode: Mode): Promise<void> {
  if (mode === status.mode) return;
  const running = status.sessions.running + status.sessions.awaitingPermission;
  // Switching to auto stops no running reply (modes.md §9): a session on the cloud machine stays there (D-129).
  if (running > 0 && mode !== "auto") {
    const ok = await confirm(
      `Switch to ${mode}?`,
      `${running} session${running === 1 ? " is" : "s are"} busy. Sessions that must move are stopped now and continue on the other side.`,
      "Switch",
    );
    if (!ok) return;
  }
  const res = await statusApi.setMode(mode);
  app.set((s) => (s.status ? { status: { ...s.status, mode: res.mode } } : {}));
  toast(`Mode: ${res.mode}.`, "success");
}

function WarningItem({ w, status }: { w: Warning; status: DeploymentStatus }) {
  const device = w.deviceId ? status.devices.find((d) => d.deviceId === w.deviceId) : null;
  const purgeLink = w.code === "project_file_contains_secret" || w.code === "settings_contains_secret";
  return (
    <div class="list-item">
      <span style={{ color: "var(--warn)" }}>
        <Icon name="warn" />
      </span>
      <span class="main">
        <span style={{ display: "block" }}>
          <RemoteText text={w.message} />
        </span>
        <span class="meta">
          {w.code}
          {device ? (
            <>
              {" · "}
              <RemoteText text={device.name} />
            </>
          ) : null}
        </span>
        {purgeLink ? (
          <a class="small-text" href={href(["deleted", status.spaces[0]?.spaceId ?? ""])}>
            Purge a leaked file from history
          </a>
        ) : null}
      </span>
    </div>
  );
}

export function StatusScreen() {
  const status = useStore(app, (s) => s.status);
  const now = useNow(15_000);
  if (!status) {
    return (
      <div class="screen">
        <TopBar title="Status" />
        <div class="content">
          <Empty>
            <Spinner />
          </Empty>
        </div>
      </div>
    );
  }
  const laptops = status.devices.filter((d) => d.kind === "laptop" && d.revokedAt === null);
  const usedBytes = status.spaces.reduce((n, s) => n + s.totalBytes, 0);
  return (
    <div class="screen">
      <TopBar
        title="Status"
        right={
          <ActionButton class="icon-btn" label="Refresh" onClick={refreshStatus}>
            <Icon name="refresh" />
          </ActionButton>
        }
      />
      <div class="content">
        {status.guards.length ? (
          <>
            <div class="section-title">Held for your confirmation</div>
            {status.guards.map((g) => (
              <GuardCard key={g.confirmationId} g={g} spaces={status.spaces} now={now} />
            ))}
          </>
        ) : null}

        <section class="card" aria-label="Mode">
          <h2>Where sessions run</h2>
          <div class="segmented" role="group" aria-label="Mode">
            {MODES.map((m) => (
              <button key={m.id} aria-pressed={status.mode === m.id} onClick={() => void switchMode(status, m.id).catch(reportError)}>
                {m.label}
              </button>
            ))}
          </div>
          <p class="muted small-text" style={{ marginBottom: 0 }}>
            {MODES.find((m) => m.id === status.mode)?.text}
          </p>
        </section>

        <section class="card" aria-label="Sessions">
          <h2>Sessions</h2>
          <div class="row-actions" style={{ margin: 0 }}>
            <Pill kind="running">{status.sessions.running} running</Pill>
            <Pill kind="awaiting_permission">{status.sessions.awaitingPermission} waiting</Pill>
            <Pill kind="paused">{status.sessions.paused} paused</Pill>
            <Pill kind="error">{status.sessions.error} error</Pill>
            <Pill>{status.sessions.total} total</Pill>
          </div>
        </section>

        <MachineCard m={status.machine} />

        <section class="card" aria-label="Laptops">
          <h2>Laptops</h2>
          {laptops.length === 0 ? <p class="muted small-text">No laptop is connected.</p> : null}
          {laptops.map((d) => (
            <div key={d.deviceId} class="small-text" style={{ display: "flex", gap: "8px", alignItems: "center", padding: "4px 0" }}>
              <Icon name="laptop" size={18} />
              <span style={{ flex: 1 }}>
                <RemoteText text={d.name} />
                {d.primary ? " (home)" : ""}
              </span>
              <Pill kind={d.presence === "online" ? "ok" : d.presence === "sleeping" ? "warn" : "danger"}>{d.presence}</Pill>
              <span class="muted">{d.lastSeenAt ? relativeTime(d.lastSeenAt, now) : ""}</span>
            </div>
          ))}
          <a class="small-text" href="#/more/devices">
            Manage devices
          </a>
        </section>

        <section class="card" aria-label="Storage">
          <h2>Storage</h2>
          <dl class="kv">
            {status.spaces.map((s) => (
              <Fragment key={s.spaceId}>
                <dt>
                  <RemoteText text={s.name} />
                </dt>
                <dd>
                  {s.trackedFiles} files · {formatBytes(s.totalBytes)}
                </dd>
              </Fragment>
            ))}
            <dt>Budget</dt>
            <dd>
              {formatBytes(usedBytes)} of {formatBytes(status.settings.storageBudgetBytes)}
            </dd>
            <dt>Plan</dt>
            <dd>Cloudflare {status.caps.plan}</dd>
          </dl>
        </section>

        {status.warnings.length ? (
          <>
            <div class="section-title">Warnings</div>
            <div class="list">
              {status.warnings.map((w, i) => (
                <WarningItem key={`${w.code}-${i}`} w={w} status={status} />
              ))}
            </div>
          </>
        ) : null}
        <p class="muted small-text" style={{ textAlign: "center" }}>
          Router {status.routerVersion}
        </p>
      </div>
    </div>
  );
}
