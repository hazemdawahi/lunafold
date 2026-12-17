import { useEffect, useMemo, useState } from "preact/hooks";
import type { Passkey, SetupCodeResponse } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { authApi } from "../../api/routes.ts";
import { createRegistration, guessPasskeyName, PasskeyCancelled } from "../../auth/passkeys.ts";
import { requestStepUp, stepUpFresh, withStepUp } from "../../auth/stepUp.ts";
import { formatDateTime, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, ErrorBanner, Icon, Pill, reportError, Sheet, Spinner, TopBar, useAsync } from "../kit.tsx";
import { copy } from "./AppPasswordsScreen.tsx";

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
    <Sheet title="Add a passkey" onClose={onClose}>
      {!ready ? (
        <div class="actions">
          <ActionButton class="btn primary block" onClick={confirmFirst}>
            Confirm with your current passkey
          </ActionButton>
        </div>
      ) : (
        <>
          <label class="field">
            <span>Name</span>
            <input value={name} maxLength={64} onInput={(e) => setName(e.currentTarget.value)} />
          </label>
          <div class="actions">
            <ActionButton class="btn primary block" onClick={add} disabled={!name.trim()}>
              Create passkey
            </ActionButton>
          </div>
        </>
      )}
    </Sheet>
  );
}

function RenameSheet({ p, onDone, onClose }: { p: Passkey; onDone(): void; onClose(): void }) {
  const [name, setName] = useState(p.name);
  return (
    <Sheet title="Rename passkey" onClose={onClose}>
      <label class="field">
        <span>Name</span>
        <input value={name} maxLength={64} onInput={(e) => setName(e.currentTarget.value)} />
      </label>
      <div class="actions">
        <ActionButton
          class="btn primary block"
          disabled={!name.trim()}
          onClick={async () => {
            await authApi.renamePasskey(p.passkeyId, name.trim());
            onDone();
          }}
        >
          Save
        </ActionButton>
      </div>
    </Sheet>
  );
}

/** A setup code (auth.md §3) for a device with no session: single use, shown only here. */
function SetupLinkSheet({ res, onClose }: { res: SetupCodeResponse; onClose(): void }) {
  return (
    <Sheet title="Setup link" onClose={onClose}>
      <p class="small-text" style={{ marginTop: 0 }}>
        Open it on the other phone or computer before {formatDateTime(res.expiresAt)} to add a passkey there. It works once and is shown only now.
      </p>
      <div class="secret-box" aria-label="Setup link">
        <RemoteText text={res.url} />
      </div>
      <div class="row-actions">
        <button class="btn primary" onClick={() => void copy(res.url, "Link")}>
          Copy link
        </button>
        {"share" in navigator ? (
          <button class="btn" onClick={() => void navigator.share({ url: res.url }).catch(() => undefined)}>
            Share
          </button>
        ) : null}
      </div>
      <div class="actions">
        <button class="btn block" onClick={onClose}>
          Done
        </button>
      </div>
    </Sheet>
  );
}

export async function deletePasskey(p: Passkey, isCurrent: boolean): Promise<boolean> {
  const ok = await confirm(
    `Delete “${p.name}”?`,
    isCurrent ? "You are signed in with this passkey; this browser is signed out." : "Browsers signed in with it are signed out.",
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
  const res = useAsync(() => authApi.passkeys(), []);
  const [adding, setAdding] = useState(false);
  const [renaming, setRenaming] = useState<Passkey | null>(null);
  const [setupLink, setSetupLink] = useState<SetupCodeResponse | null>(null);
  const mintSetupLink = async () => setSetupLink(await withStepUp(() => authApi.createSetupCode(), { reason: "Add a passkey on another device" }));
  return (
    <div class="screen">
      <TopBar
        backHref="#/more"
        title="Passkeys"
        right={
          <button class="icon-btn" aria-label="Add a passkey" onClick={() => setAdding(true)}>
            <Icon name="plus" />
          </button>
        }
      />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : (res.data?.passkeys ?? []).length === 0 ? (
          <Empty>No passkeys.</Empty>
        ) : (
          <div class="list">
            {res.data!.passkeys.map((p) => (
              <div class="list-item" key={p.passkeyId}>
                <span class="main">
                  <span class="title">
                    <RemoteText text={p.name} />
                  </span>
                  <span class="meta">
                    added {formatDateTime(p.createdAt)} · used {relativeTime(p.lastUsedAt)} · {p.deviceType === "multiDevice" ? "synced" : "this device only"}
                  </span>
                </span>
                {me?.passkeyId === p.passkeyId ? <Pill kind="accent">this browser</Pill> : null}
                <button class="btn small" onClick={() => setRenaming(p)}>
                  Rename
                </button>
                <ActionButton
                  class="btn small danger"
                  onClick={() =>
                    deletePasskey(p, me?.passkeyId === p.passkeyId)
                      .then((ok) => ok && res.reload())
                      .catch(reportError)
                  }
                >
                  Delete
                </ActionButton>
              </div>
            ))}
          </div>
        )}
        <section class="card" style={{ marginTop: "12px" }}>
          <h2>Another phone or computer</h2>
          <p class="small-text muted" style={{ marginTop: 0 }}>
            Get a one-time link to open there; it adds a passkey for that device.
          </p>
          <ActionButton class="btn block" onClick={mintSetupLink}>
            Get a setup link
          </ActionButton>
        </section>
      </div>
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
    </div>
  );
}
