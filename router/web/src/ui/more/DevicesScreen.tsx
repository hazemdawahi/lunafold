import { useState } from "react";
import { Cloud, Laptop } from "lucide-react";
import { D, type Device } from "../../contract.ts";
import { statusApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { DOT, oneLine, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { refreshStatus, toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Button, Field, Input, Modal, ModalActions, useAsync } from "../kit.tsx";
import { Chip } from "../sessions/SessionChip.tsx";
import { MoreFrame } from "./MoreFrame.tsx";
import { Failed, Hint, List, ListRow, Loading, PRESENCE_TONE, SMALL } from "./page.tsx";

// Devices (files-api.md §12): rename; revoke needs a step-up (auth.md §4.4).

function RenameSheet({ d, onDone, onClose }: { d: Device; onDone(): void; onClose(): void }) {
  const [name, setName] = useState(d.name);
  const clean = name.trim();
  return (
    <Modal title="Rename device" onClose={onClose}>
      <Field label="Name" hint={`Up to ${D.deviceNameMaxChars} characters; shown in conflict copies.`}>
        <Input value={name} maxLength={D.deviceNameMaxChars} onChange={(e) => setName(e.currentTarget.value)} />
      </Field>
      <ModalActions>
        <ActionButton
          variant="default"
          disabled={!clean || clean.length > D.deviceNameMaxChars}
          onClick={async () => {
            // files-api.md §2 lists PATCH under "owner (step-up)", auth.md §4.4 does not: ask only if the router does.
            await withStepUp(() => statusApi.renameDevice(d.deviceId, clean), { reason: "Rename a device", precheck: false });
            onDone();
          }}
        >
          Save
        </ActionButton>
      </ModalActions>
    </Modal>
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
    <MoreFrame slot="devices-screen" title="Devices" active="devices">
      <Failed error={res.error} onRetry={res.reload} />
      {res.loading && !res.data ? (
        <Loading />
      ) : devices.length === 0 ? (
        <Hint>No devices.</Hint>
      ) : (
        <List aria-label="Devices">
          {devices.map((d) => (
            <ListRow
              key={d.deviceId}
              icon={d.kind === "machine" ? Cloud : Laptop}
              title={
                <>
                  <RemoteText text={d.name} />
                  {d.primary ? " (home laptop)" : ""}
                </>
              }
              meta={
                <>
                  {oneLine(d.lastSeenAt === null ? "not seen yet" : `seen ${relativeTime(d.lastSeenAt)}`)}
                  {d.appVersion ? `${DOT}app ${d.appVersion}` : ""}
                  {d.claudeCodeVersion ? `${DOT}Claude Code ${d.claudeCodeVersion}` : ""}
                  {d.agents.some((a) => !a.ok) ? <span className="block text-destructive">Agent sign-in needs attention</span> : null}
                </>
              }
              chips={<Chip tone={PRESENCE_TONE[d.presence] ?? "muted"}>{d.presence}</Chip>}
            >
              <Button variant="outline" size="sm" className={SMALL} onClick={() => setRenaming(d)}>
                Rename
              </Button>
              <ActionButton variant="danger" size="sm" className={SMALL} onClick={() => revokeDevice(d).then((ok) => ok && res.reload())}>
                Revoke
              </ActionButton>
            </ListRow>
          ))}
        </List>
      )}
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
    </MoreFrame>
  );
}
