import { useState } from "preact/hooks";
import type { AppPassword, CreateAppPasswordResponse, Space } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { formatDateTime, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, ErrorBanner, Icon, Pill, Sheet, Spinner, TopBar, useAsync } from "../kit.tsx";
import { useSpaces } from "../hooks.ts";

// App passwords for WebDAV file apps (files-api.md §15, auth.md §7, webdav.md §11): created with a step-up, the
// password is shown once.

export const DAV_USERNAME = "lunafold";

export function davUrl(origin: string = location.origin): string {
  return `${origin}/dav/`;
}

export async function copy(text: string, what: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    toast(`${what} copied.`, "success");
  } catch {
    toast("Copy failed; select the text and copy it.", "error");
  }
}

function SuggestedApps() {
  return (
    <div class="small-text">
      <p style={{ margin: "8px 0 4px" }}>
        <strong>iPhone and iPad:</strong> install Owlfiles or WebDAV Manager (or FE File Explorer), add a WebDAV server with these values, then turn on its
        Files integration so Office, iWork and Preview can open and save in place. The Files app's own “Connect to Server” only speaks SMB.
      </p>
      <p style={{ margin: "4px 0" }}>
        <strong>Android:</strong> Owlfiles, or DAVx⁵ (WebDAV mount).
      </p>
      <p style={{ margin: "4px 0" }}>
        <strong>Computers:</strong> Finder (Go → Connect to Server), rclone or Cyberduck.
      </p>
    </div>
  );
}

function ShownOnce({ res, onClose }: { res: CreateAppPasswordResponse; onClose(): void }) {
  const url = davUrl();
  return (
    <Sheet title="Connect a file app" onClose={onClose}>
      <p class="small-text" style={{ marginTop: 0 }}>
        This password is shown only now. Enter it in the app, then close this sheet.
      </p>
      <dl class="kv">
        <dt>Server</dt>
        <dd class="mono">{url}</dd>
        <dt>Username</dt>
        <dd class="mono">{DAV_USERNAME}</dd>
      </dl>
      <div class="field" style={{ marginTop: "12px" }}>
        <span>Password</span>
        <div class="secret-box" aria-label="App password">
          {res.password}
        </div>
      </div>
      <div class="row-actions">
        <button class="btn primary" onClick={() => void copy(res.password, "Password")}>
          Copy password
        </button>
        <button class="btn" onClick={() => void copy(url, "Server address")}>
          Copy server
        </button>
      </div>
      <SuggestedApps />
      <div class="actions">
        <button class="btn block" onClick={onClose}>
          Done
        </button>
      </div>
    </Sheet>
  );
}

function CreateSheet({ spaces, onCreated, onClose }: { spaces: Space[]; onCreated(r: CreateAppPasswordResponse): void; onClose(): void }) {
  const [name, setName] = useState("");
  const [all, setAll] = useState(true);
  const [picked, setPicked] = useState<string[]>([]);
  const [readOnly, setReadOnly] = useState(false);
  const valid = name.trim().length >= 1 && name.trim().length <= 64 && (all || picked.length > 0);
  const create = async () => {
    const req = { name: name.trim(), spaces: all ? null : picked, ...(readOnly ? { readOnly: true } : {}) };
    const res = await withStepUp(() => authApi.createAppPassword(req), { reason: "Create an app password" });
    onCreated(res);
  };
  return (
    <Sheet title="New app password" onClose={onClose}>
      <label class="field">
        <span>Name</span>
        <input value={name} maxLength={64} placeholder="iPhone Owlfiles" onInput={(e) => setName(e.currentTarget.value)} />
        <div class="hint">One per app or device, so you can revoke it alone.</div>
      </label>
      {spaces.length > 1 ? (
        <fieldset class="field" style={{ border: "none", padding: 0 }}>
          <legend style={{ fontWeight: 560, fontSize: "14px" }}>Spaces</legend>
          <label class="check">
            <input type="checkbox" checked={all} onChange={(e) => setAll(e.currentTarget.checked)} /> All spaces
          </label>
          {!all
            ? spaces.map((s) => (
                <label key={s.spaceId} class="check">
                  <input
                    type="checkbox"
                    checked={picked.includes(s.spaceId)}
                    onChange={(e) => setPicked((p) => (e.currentTarget.checked ? [...p, s.spaceId] : p.filter((x) => x !== s.spaceId)))}
                  />
                  <RemoteText text={s.name} />
                </label>
              ))
            : null}
        </fieldset>
      ) : null}
      <label class="check">
        <input type="checkbox" checked={readOnly} onChange={(e) => setReadOnly(e.currentTarget.checked)} /> Read only
      </label>
      <div class="actions">
        <ActionButton class="btn primary block" onClick={create} disabled={!valid}>
          Create
        </ActionButton>
      </div>
    </Sheet>
  );
}

function spaceNames(p: AppPassword, spaces: Space[]): string {
  if (p.spaces === null) return "all spaces";
  return p.spaces.map((id) => spaces.find((s) => s.spaceId === id)?.name ?? id).join(", ");
}

export function AppPasswordsScreen() {
  const spaces = useSpaces();
  const res = useAsync(() => authApi.appPasswords(), []);
  const [creating, setCreating] = useState(false);
  const [created, setCreated] = useState<CreateAppPasswordResponse | null>(null);

  const revoke = async (p: AppPassword) => {
    if (!(await confirm(`Revoke “${p.name}”?`, "Apps using it lose access at once. Its file locks are released.", "Revoke", true))) return;
    await authApi.deleteAppPassword(p.appPasswordId);
    toast("Revoked.", "success");
    res.reload();
  };

  return (
    <div class="screen">
      <TopBar
        backHref="#/more"
        title="App passwords"
        right={
          <button class="icon-btn" aria-label="New app password" onClick={() => setCreating(true)}>
            <Icon name="plus" />
          </button>
        }
      />
      <div class="content">
        <section class="card">
          <h2>Connect a file app</h2>
          <dl class="kv">
            <dt>Server</dt>
            <dd class="mono">{davUrl()}</dd>
            <dt>Username</dt>
            <dd class="mono">{DAV_USERNAME}</dd>
            <dt>Password</dt>
            <dd>a new app password</dd>
          </dl>
          <SuggestedApps />
          <button class="btn primary block" onClick={() => setCreating(true)}>
            Create app password
          </button>
        </section>
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : (res.data?.appPasswords ?? []).length === 0 ? (
          <Empty>No app passwords yet.</Empty>
        ) : (
          <div class="list">
            {res.data!.appPasswords.map((p) => (
              <div class="list-item" key={p.appPasswordId}>
                <span class="main">
                  <span class="title">
                    <RemoteText text={p.name} /> <span class="muted mono">…{p.hint}</span>
                  </span>
                  <span class="meta">
                    <RemoteText text={spaceNames(p, spaces)} /> · created {formatDateTime(p.createdAt)} · used {relativeTime(p.lastUsedAt)}
                  </span>
                </span>
                {p.readOnly ? <Pill>read only</Pill> : null}
                <ActionButton class="btn small danger" onClick={() => revoke(p)}>
                  Revoke
                </ActionButton>
              </div>
            ))}
          </div>
        )}
      </div>
      {creating ? (
        <CreateSheet
          spaces={spaces}
          onClose={() => setCreating(false)}
          onCreated={(r) => {
            setCreating(false);
            setCreated(r);
            res.reload();
          }}
        />
      ) : null}
      {created ? <ShownOnce res={created} onClose={() => setCreated(null)} /> : null}
    </div>
  );
}
