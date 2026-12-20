import { Fragment } from "react";
import { ArrowLeftRight, Cloud, Laptop, RefreshCw, TriangleAlert, type LucideIcon } from "lucide-react";
import type { DeploymentStatus, Mode, SessionCounts, Warning } from "../../contract.ts";
import { statusApi } from "../../api/routes.ts";
import { formatBytes, formatDateTime, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, refreshStatus, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, reportError } from "../kit.tsx";
import { useNow } from "../hooks.ts";
import { Facts, LINK, List, Loading, Page, Panel, PRESENCE_TONE, ROW, SectionTitle, Segmented, Tile } from "../more/page.tsx";
import { href } from "../router.ts";
import { Chip } from "../sessions/SessionChip.tsx";
import { GuardCard } from "./GuardCard.tsx";
import { MachineCard } from "./MachineCard.tsx";
import { HEADER_ICON } from "../shell/ScreenHeader.tsx";
import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// Deployment status, mode switch, machine, guards and warnings (files-api.md §13–§14, modes.md §3, §9).
//
// What waits for the owner comes first, over the whole width: held changes, then warnings. Under it the state of
// the deployment, in one column on a phone and in two where the screen is 768 px wide or more: where sessions run,
// the machine and the laptops in the first, the counts and the storage in the second.

const MODES: Array<{ id: Mode; label: string; icon: LucideIcon; text: string }> = [
  {
    id: "auto",
    label: "Auto",
    icon: ArrowLeftRight,
    text: "Sessions run on your laptop while it is awake, and move to the cloud machine when it sleeps. A session on the cloud machine stays there until you switch it to your laptop.",
  },
  { id: "laptop", label: "Laptop", icon: Laptop, text: "Sessions run only on your laptop; they pause while it is away." },
  { id: "cloud", label: "Cloud", icon: Cloud, text: "Sessions run on the cloud machine, even while your laptop is awake." },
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

const num = (v: unknown) => (typeof v === "number" && Number.isFinite(v) ? v : null);
/** "2 h ago" with the number and its unit on one line: a no-break space between them. */
const unbroken = (text: string) => text.replace(/(\d) /g, `$1${String.fromCharCode(160)}`);

/**
 * What the details of `cleanup_failing` add to its message (files-api.md §3.2, D-336): the router's reason, where the
 * message does not hold it already, and how long the cleanup has failed and when it tries again.
 */
export function cleanupFacts(w: Warning, now: number): { reason: string | null; when: string | null } | null {
  if (w.code !== "cleanup_failing" || !w.details) return null;
  const d = w.details;
  const [failures, since, retryAt] = [num(d.failures), num(d.since), num(d.retryAt)];
  const error = typeof d.error === "string" ? d.error.trim() : "";
  const parts: string[] = [];
  const first = since !== null ? relativeTime(since, now) : null;
  if (failures === 1) parts.push(first ? `1 failure ${first}` : "1 failure");
  else if (failures !== null) parts.push(first ? `${failures} failures in a row, the first ${first}` : `${failures} failures in a row`);
  else if (since !== null) parts.push(`failing since ${formatDateTime(since)}`);
  if (retryAt !== null) parts.push(retryAt > now ? `next try ${relativeTime(retryAt, now)}` : "next try now");
  return { reason: error && !w.message.includes(error) ? error : null, when: parts.length ? unbroken(parts.join(" · ")) : null };
}

function WarningItem({ w, status, now }: { w: Warning; status: DeploymentStatus; now: number }) {
  const device = w.deviceId ? status.devices.find((d) => d.deviceId === w.deviceId) : null;
  const purgeLink = w.code === "project_file_contains_secret" || w.code === "settings_contains_secret";
  const cleanup = cleanupFacts(w, now);
  return (
    <li data-slot="warning" className={cn(ROW, "flex-nowrap items-start")}>
      <Tile icon={TriangleAlert} tone="gold" />
      <div className="min-w-0 flex-1">
        <div className="text-sm leading-5 font-medium [overflow-wrap:anywhere]">
          <RemoteText text={w.message} />
        </div>
        {cleanup?.reason ? (
          <div data-slot="warning-reason" className="mt-0.5 text-[13px] leading-5 [overflow-wrap:anywhere]">
            Reason: <RemoteText text={cleanup.reason} />
          </div>
        ) : null}
        <div className="mt-0.5 text-[13px] leading-5 text-muted-foreground [overflow-wrap:anywhere]">
          {/* The router's name for the warning, set as a code: it is no sentence. */}
          <code data-slot="warning-code" className="font-mono text-xs">
            {w.code}
          </code>
          {device ? (
            <>
              {" · "}
              <RemoteText text={device.name} />
            </>
          ) : null}
          {cleanup?.when ? ` · ${cleanup.when}` : null}
        </div>
        {purgeLink ? (
          <a className={cn(LINK, "mt-1 inline-block text-[13px] leading-5")} href={href(["deleted", status.spaces[0]?.spaceId ?? ""])}>
            Purge a leaked file from history
          </a>
        ) : null}
      </div>
    </li>
  );
}

/** The session counts in the tones of the session chips; a count of none is grey. */
const COUNTS: Array<{ key: keyof SessionCounts; label: string; tone: string }> = [
  { key: "running", label: "running", tone: "text-brand-violet-deep dark:text-[#cfc3ff]" },
  { key: "awaitingPermission", label: "waiting", tone: "text-amber-700 dark:text-brand-gold" },
  { key: "paused", label: "paused", tone: "text-foreground" },
  { key: "error", label: "error", tone: "text-destructive" },
  { key: "total", label: "total", tone: "text-foreground" },
];

function SessionsPanel({ counts }: { counts: SessionCounts }) {
  return (
    <Panel title="Sessions">
      <dl data-slot="session-counts" className="grid grid-cols-5 gap-1.5">
        {COUNTS.map((c) => (
          <div key={c.key} className="flex min-w-0 flex-col-reverse items-center rounded-xl bg-muted/60 px-1 py-2">
            <dt className="max-w-full truncate text-xs leading-4 text-muted-foreground">{c.label}</dt>
            <dd className={cn("text-xl leading-7 font-semibold tabular-nums", counts[c.key] > 0 ? c.tone : "text-muted-foreground")}>{counts[c.key]}</dd>
          </div>
        ))}
      </dl>
    </Panel>
  );
}

function StoragePanel({ status }: { status: DeploymentStatus }) {
  const used = status.spaces.reduce((n, s) => n + s.totalBytes, 0);
  const budget = status.settings.storageBudgetBytes;
  const share = budget > 0 ? Math.min(100, Math.round((used / budget) * 100)) : 0;
  const text = `${formatBytes(used)} of ${formatBytes(budget)}`;
  return (
    <Panel title="Storage">
      <div role="progressbar" aria-label="Storage used" aria-valuemin={0} aria-valuemax={100} aria-valuenow={share} aria-valuetext={text} className="h-1.5 overflow-hidden rounded-full bg-muted">
        <div className={cn("h-full min-w-1 rounded-full", used > budget ? "bg-destructive" : "bg-primary")} style={{ width: `${share}%` }} />
      </div>
      <Facts>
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
        <dd>{text}</dd>
        <dt>Plan</dt>
        <dd>Cloudflare {status.caps.plan}</dd>
      </Facts>
    </Panel>
  );
}

export function StatusScreen() {
  const status = useStore(app, (s) => s.status);
  const now = useNow(15_000);
  if (!status) {
    return (
      <Page slot="status-screen" title="Status">
        <Loading />
      </Page>
    );
  }
  const laptops = status.devices.filter((d) => d.kind === "laptop" && d.revokedAt === null);
  return (
    <Page
      slot="status-screen"
      title="Status"
      actions={
        <ActionButton className={cn(buttonVariants({ variant: "ghost", size: "icon-lg" }), HEADER_ICON)} label="Refresh" onClick={refreshStatus}>
          <RefreshCw className="size-[18px]" />
        </ActionButton>
      }
    >
      {status.guards.length ? (
        <div data-slot="status-guards" className="flex flex-col gap-2">
          <SectionTitle gold>Held for your confirmation</SectionTitle>
          {status.guards.map((g) => (
            <GuardCard key={g.confirmationId} g={g} spaces={status.spaces} now={now} />
          ))}
        </div>
      ) : null}

      {status.warnings.length ? (
        <div data-slot="status-warnings" className="flex flex-col gap-2">
          <SectionTitle>Warnings</SectionTitle>
          <List className="@4xl/page:grid @4xl/page:grid-cols-2 @4xl/page:*:only:col-span-2">
            {status.warnings.map((w, i) => (
              <WarningItem key={`${w.code}-${i}`} w={w} status={status} now={now} />
            ))}
          </List>
        </div>
      ) : null}

      <div data-slot="status-grid" className="grid items-start gap-4 @3xl/page:grid-cols-2 @5xl/page:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-4">
          <Panel title="Where sessions run">
            <Segmented label="Mode" value={status.mode} options={MODES} onChange={(mode) => void switchMode(status, mode).catch(reportError)} />
            <p className="text-[13px] leading-5 text-muted-foreground">{MODES.find((m) => m.id === status.mode)?.text}</p>
          </Panel>

          {/* The place of the machines: one card today, a list of them once a deployment can have several. */}
          <div data-slot="machine-list" className="flex min-w-0 flex-col gap-2">
            <MachineCard m={status.machine} />
          </div>

          <Panel title="Laptops">
            {laptops.length === 0 ? (
              <p className="text-sm leading-6 text-muted-foreground">No laptop is connected.</p>
            ) : (
              <ul role="list" className="flex flex-col gap-2">
                {laptops.map((d) => (
                  <li key={d.deviceId} data-slot="status-laptop" className="flex min-h-7 items-center gap-2.5 text-sm leading-5">
                    <Laptop aria-hidden="true" className="size-[18px] shrink-0 text-muted-foreground" />
                    <span className="min-w-0 flex-1 truncate">
                      <RemoteText text={d.name} />
                      {d.primary ? " (home)" : ""}
                    </span>
                    <span className="shrink-0 text-[13px] text-muted-foreground">{d.lastSeenAt ? relativeTime(d.lastSeenAt, now) : ""}</span>
                    <Chip tone={PRESENCE_TONE[d.presence] ?? "muted"}>{d.presence}</Chip>
                  </li>
                ))}
              </ul>
            )}
            <a className={cn(LINK, "self-start text-sm leading-5")} href="#/more/devices">
              Manage devices
            </a>
          </Panel>
        </div>

        <div className="flex min-w-0 flex-col gap-4">
          <SessionsPanel counts={status.sessions} />
          <StoragePanel status={status} />
        </div>
      </div>

      <p className="text-center text-xs leading-5 text-muted-foreground">Router {status.routerVersion}</p>
    </Page>
  );
}
