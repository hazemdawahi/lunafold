import { useEffect, useMemo, useState } from "react";
import { Fingerprint, Plus } from "lucide-react";
import type { Passkey, SetupCodeResponse } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { authApi } from "../../api/routes.ts";
import { createRegistration, guessPasskeyName, PasskeyCancelled } from "../../auth/passkeys.ts";
import { requestStepUp, stepUpFresh, withStepUp } from "../../auth/stepUp.ts";
import { DOT, formatDateTime, oneLine, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Button, Field, Input, Modal, ModalActions, reportError, useAsync } from "../kit.tsx";
import { Chip } from "../sessions/SessionChip.tsx";
import { HeaderAction } from "../shell/ScreenHeader.tsx";
import { copy } from "./AppPasswordsScreen.tsx";
import { MoreFrame } from "./MoreFrame.tsx";
import { Failed, Hint, List, ListRow, Loading, Panel, Secret, SMALL } from "./page.tsx";

// Passkeys (auth.md §2, §4.4): adding one with an existing session and deleting one need a step-up; the last one
// needs `force=1`.

function AddPasskeySheet({ onDone, onClose }: { onDone(): void; onClose(): void }) {
  const [ready, setReady] = useState(stepUpFresh());
  const [name, setName] = useState(guessPasskeyName());
  const registration = useMemo(() => createRegistration(null), []);
  useEffect(() => {
    if (ready) registration.warm();
  }, [ready, registration]);
  // Two taps: Safari runs each WebAuthn ceremony only close to its own tap.
  const confirmFirst = async () => {
    await requestStepUp("Add a passkey");
    setReady(true);
  };
  const add = async () => {
    try {
      await registration.run(name.trim());
      toast("Passkey added.", "success");
      onDone();
    } catch (e) {
      if (e instanceof PasskeyCancelled) return;
      // The step-up expired between the two taps: ask for it again instead of failing on every retry.
      if (isApiError(e, "step_up_required")) setReady(false);
      else registration.warm();
      throw e;
    }
  };
  return (
    <Modal title="Add a passkey" onClose={onClose}>
      {!ready ? (
        <ModalActions className="mt-1">
          <ActionButton variant="default" onClick={confirmFirst}>
            Confirm with your current passkey
          </ActionButton>
        </ModalActions>
      ) : (
        <>
          <Field label="Name">
            <Input value={name} maxLength={64} onChange={(e) => setName(e.currentTarget.value)} />
          </Field>
          <ModalActions>
            <ActionButton variant="default" onClick={add} disabled={!name.trim()}>
              Create passkey
            </ActionButton>
          </ModalActions>
        </>
      )}
    </Modal>
  );
}

function RenameSheet({ p, onDone, onClose }: { p: Passkey; onDone(): void; onClose(): void }) {
  const [name, setName] = useState(p.name);
  return (
    <Modal title="Rename passkey" onClose={onClose}>
      <Field label="Name">
        <Input value={name} maxLength={64} onChange={(e) => setName(e.currentTarget.value)} />
      </Field>
      <ModalActions>
        <ActionButton
          variant="default"
          disabled={!name.trim()}
          onClick={async () => {
            await authApi.renamePasskey(p.passkeyId, name.trim());
            onDone();
          }}
        >
          Save
        </ActionButton>
      </ModalActions>
    </Modal>
  );
}

/** A setup code (auth.md §3) for a device with no session: single use, shown only here. */
function SetupLinkSheet({ res, onClose }: { res: SetupCodeResponse; onClose(): void }) {
  return (
    <Modal
      title="Setup link"
      description={`Open it on the other phone or computer before ${formatDateTime(res.expiresAt)} to add a passkey there. It works once and is shown only now.`}
      onClose={onClose}
    >
      <div className="flex flex-col gap-3">
        <Secret label="Setup link">
          <RemoteText text={res.url} />
        </Secret>
        <div className="flex flex-wrap gap-2 *:flex-1">
          <Button onClick={() => void copy(res.url, "Link")}>Copy link</Button>
          {"share" in navigator ? (
            <Button variant="outline" onClick={() => void navigator.share({ url: res.url }).catch(() => undefined)}>
              Share
            </Button>
          ) : null}
        </div>
      </div>
      <ModalActions>
        <Button variant="outline" onClick={onClose}>
          Done
        </Button>
      </ModalActions>
    </Modal>
  );
}

/**
 * `knownAlone`: machines that joined before the other passkeys know only this one, so with it gone they take no yes to
 * Auto mode and Bypass permissions until a recovery (auth.md §4.5).
 */
export async function deletePasskey(p: Passkey, isCurrent: boolean, knownAlone = false): Promise<boolean> {
  const ok = await confirm(
    `Delete “${p.name}”?`,
    `${isCurrent ? "You are signed in with this passkey; this browser is signed out." : "Browsers signed in with it are signed out."}${knownAlone ? " Some of your machines may know only this one for Auto mode and Bypass permissions: use one of those modes once before you delete it." : ""}`,
    "Delete",
    true,
  );
  if (!ok) return false;
  try {
    await withStepUp(() => authApi.deletePasskey(p.passkeyId, false), { reason: "Delete a passkey" });
  } catch (e) {
    if (!isApiError(e, "invalid_state")) throw e;
    const last = await confirm(
      "This is your last passkey",
      "Without a passkey you can only get back in from your laptop (lunafold setup). Delete it anyway?",
      "Delete my last passkey",
      true,
    );
    if (!last) return false;
    await withStepUp(() => authApi.deletePasskey(p.passkeyId, true), { reason: "Delete your last passkey" });
  }
  toast("Passkey deleted.", "success");
  return true;
}

export function PasskeysScreen() {
  const me = useStore(app, (s) => s.me);
  const yes = useStore(app, (s) => s.status?.ownerYes);
  const res = useAsync(() => authApi.passkeys(), []);
  const all = res.data?.passkeys ?? [];
  const knownAlone = (p: Passkey) => !yes && all.length > 1 && all.every((x) => x.createdAt >= p.createdAt);
  const [adding, setAdding] = useState(false);
  const [renaming, setRenaming] = useState<Passkey | null>(null);
  const [setupLink, setSetupLink] = useState<SetupCodeResponse | null>(null);
  const mintSetupLink = async () => setSetupLink(await withStepUp(() => authApi.createSetupCode(), { reason: "Add a passkey on another device" }));
  return (
    <MoreFrame
      slot="passkeys-screen"
      title="Passkeys"
      active="passkeys"
      actions={<HeaderAction icon={Plus} label="Add a passkey" word="Add a passkey" onClick={() => setAdding(true)} />}
    >
      <Failed error={res.error} onRetry={res.reload} />
      {res.loading && !res.data ? (
        <Loading />
      ) : (res.data?.passkeys ?? []).length === 0 ? (
        <Hint>No passkeys.</Hint>
      ) : (
        <List aria-label="Passkeys">
          {res.data!.passkeys.map((p) => (
            <ListRow
              key={p.passkeyId}
              icon={Fingerprint}
              title={<RemoteText text={p.name} />}
              meta={
                <>
                  added {formatDateTime(p.createdAt)}
                  {DOT}
                  {oneLine(`used ${relativeTime(p.lastUsedAt)}`)}
                  {DOT}
                  {p.deviceType === "multiDevice" ? "synced" : "this device only"}
                </>
              }
              chips={me?.passkeyId === p.passkeyId ? <Chip tone="violet">this browser</Chip> : null}
            >
              <Button variant="outline" size="sm" className={SMALL} onClick={() => setRenaming(p)}>
                Rename
              </Button>
              <ActionButton
                variant="danger"
                size="sm"
                className={SMALL}
                onClick={() =>
                  deletePasskey(p, me?.passkeyId === p.passkeyId, knownAlone(p))
                    .then((ok) => ok && res.reload())
                    .catch(reportError)
                }
              >
                Delete
              </ActionButton>
            </ListRow>
          ))}
        </List>
      )}
      <Panel title="Another phone or computer">
        <p className="text-[13px] leading-5 text-muted-foreground">Get a one-time link to open there; it adds a passkey for that device.</p>
        <ActionButton variant="outline" className="@2xl/pane:self-start" onClick={mintSetupLink}>
          Get a setup link
        </ActionButton>
      </Panel>
      {setupLink ? (
        <SetupLinkSheet
          res={setupLink}
          onClose={() => {
            setSetupLink(null);
            res.reload();
          }}
        />
      ) : null}
      {adding ? (
        <AddPasskeySheet
          onClose={() => setAdding(false)}
          onDone={() => {
            setAdding(false);
            res.reload();
          }}
        />
      ) : null}
      {renaming ? (
        <RenameSheet
          p={renaming}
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
