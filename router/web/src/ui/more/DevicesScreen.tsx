import { useState } from "preact/hooks";
import { D, type Device } from "../../contract.ts";
import { statusApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { refreshStatus, toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, ErrorBanner, Icon, Pill, Sheet, Spinner, TopBar, useAsync } from "../kit.tsx";

// Devices (files-api.md §12): rename; revoke needs a step-up (auth.md §4.4).

function RenameSheet({ d, onDone, onClose }: { d: Device; onDone(): void; onClose(): void }) {
  const [name, setName] = useState(d.name);
  const clean = name.trim();
  return (
    <Sheet title="Rename device" onClose={onClose}>
      <label class="field">
        <span>Name</span>
        <input value={name} maxLength={D.deviceNameMaxChars} onInput={(e) => setName(e.currentTarget.value)} />
        <div class="hint">Up to {D.deviceNameMaxChars} characters; shown in conflict copies.</div>
      </label>
      <div class="actions">
        <ActionButton
          class="btn primary block"
          disabled={!clean || clean.length > D.deviceNameMaxChars}
          onClick={async () => {
            // files-api.md §2 lists PATCH under "owner (step-up)", auth.md §4.4 does not: ask only if the router does.
            await withStepUp(() => statusApi.renameDevice(d.deviceId, clean), { reason: "Rename a device", precheck: false });
            onDone();
          }}
        >
          Save
        </ActionButton>
      </div>
    </Sheet>
  );
}

export async function revokeDevice(d: Device): Promise<boolean> {
  const ok = await confirm(
    `Revoke “${d.name}”?`,
    d.kind === "machine"
      ? "The cloud machine loses access at once. Set it up again from your laptop to use it."
      : "This laptop loses access at once. Its sessions stop syncing until you run lunafold setup on it again.",
    "Revoke",
    true,
  );
  if (!ok) return false;
  await withStepUp(() => statusApi.deleteDevice(d.deviceId), { reason: "Revoke a device" });
  toast("Device revoked.", "success");
  void refreshStatus().catch(() => undefined);
  return true;
}

export function DevicesScreen() {
  const res = useAsync(() => statusApi.devices(), []);
  const [renaming, setRenaming] = useState<Device | null>(null);
  const devices = (res.data?.devices ?? []).filter((d) => d.revokedAt === null);
  return (
    <div class="screen">
      <TopBar backHref="#/more" title="Devices" />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : devices.length === 0 ? (
          <Empty>No devices.</Empty>
        ) : (
          <div class="list">
            {devices.map((d) => (
              <div class="list-item" key={d.deviceId} style={{ flexWrap: "wrap" }}>
                <span class="file-icon" aria-hidden="true">
                  <Icon name={d.kind === "machine" ? "cloud" : "laptop"} size={20} />
                </span>
                <span class="main">
                  <span class="title">
                    <RemoteText text={d.name} />
                    {d.primary ? " (home laptop)" : ""}
                  </span>
                  <span class="meta">
                    {d.presence} · seen {relativeTime(d.lastSeenAt)}
                    {d.appVersion ? ` · app ${d.appVersion}` : ""}
                    {d.claudeCodeVersion ? ` · Claude Code ${d.claudeCodeVersion}` : ""}
                  </span>
                  {d.agents.some((a) => !a.ok) ? <span class="meta" style={{ color: "var(--danger)" }}>Agent sign-in needs attention</span> : null}
                </span>
                <Pill kind={d.presence === "online" ? "ok" : d.presence === "sleeping" ? "warn" : "danger"}>{d.presence}</Pill>
                <div class="row-actions" style={{ width: "100%", margin: "4px 0 0 48px" }}>
                  <button class="btn small" onClick={() => setRenaming(d)}>
                    Rename
                  </button>
                  <ActionButton class="btn small danger" onClick={() => revokeDevice(d).then((ok) => ok && res.reload())}>
                    Revoke
                  </ActionButton>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
      {renaming ? (
        <RenameSheet
          d={renaming}
          onClose={() => setRenaming(null)}
          onDone={() => {
            setRenaming(null);
            res.reload();
          }}
        />
      ) : null}
    </div>
  );
}
