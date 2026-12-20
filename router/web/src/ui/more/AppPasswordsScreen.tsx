import { useState } from "react";
import { KeyRound, Plus } from "lucide-react";
import type { AppPassword, CreateAppPasswordResponse, Space } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { DOT, formatDateTime, oneLine, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Button, Checkbox, Field, Input, Modal, ModalActions, useAsync } from "../kit.tsx";
import { useSpaces } from "../hooks.ts";
import { Chip } from "../sessions/SessionChip.tsx";
import { HeaderAction } from "../shell/ScreenHeader.tsx";
import { MoreFrame } from "./MoreFrame.tsx";
import { Facts, Failed, Hint, List, ListRow, Loading, Panel, Secret, SMALL } from "./page.tsx";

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

const MONO = "font-mono text-[13px]";

function SuggestedApps() {
  return (
    <div data-slot="suggested-apps" className="flex flex-col gap-1.5 text-[13px] leading-5 text-muted-foreground [&_strong]:font-semibold [&_strong]:text-foreground">
      <p>
        <strong>iPhone and iPad:</strong> install Owlfiles or WebDAV Manager (or FE File Explorer), add a WebDAV server with these values, then turn on its
        Files integration so Office, iWork and Preview can open and save in place. The Files app's own “Connect to Server” only speaks SMB.
      </p>
      <p>
        <strong>Android:</strong> Owlfiles, or DAVx⁵ (WebDAV mount).
      </p>
      <p>
        <strong>Computers:</strong> Finder (Go → Connect to Server), rclone or Cyberduck.
      </p>
    </div>
  );
}

function ShownOnce({ res, onClose }: { res: CreateAppPasswordResponse; onClose(): void }) {
  const url = davUrl();
  return (
    <Modal title="Connect a file app" description="This password is shown only now. Enter it in the app, then close this sheet." onClose={onClose}>
      <div className="flex flex-col gap-4">
        <Facts>
          <dt>Server</dt>
          <dd className={MONO}>{url}</dd>
          <dt>Username</dt>
          <dd className={MONO}>{DAV_USERNAME}</dd>
        </Facts>
        <div className="flex flex-col gap-1.5">
          <div className="text-sm leading-5 font-medium">Password</div>
          <Secret label="App password">{res.password}</Secret>
        </div>
        <div className="flex flex-wrap gap-2 *:flex-1">
          <Button onClick={() => void copy(res.password, "Password")}>Copy password</Button>
          <Button variant="outline" onClick={() => void copy(url, "Server address")}>
            Copy server
          </Button>
        </div>
        <SuggestedApps />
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
 * A ticked option shows the keyboard's ring around the whole option, not on the box: Safari draws no shadow on a
 * checkbox, so the box's own ring (kit.tsx Checkbox) would not show there.
 */
const OPTION = "-mx-2 rounded-xl px-2 has-focus-visible:ring-[3px] has-focus-visible:ring-ring/50 [&>input:focus-visible]:ring-0";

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
    <Modal title="New app password" onClose={onClose}>
      <div className="flex flex-col gap-3">
        <Field label="Name" hint="One per app or device, so you can revoke it alone.">
          <Input value={name} maxLength={64} placeholder="iPhone Owlfiles" onChange={(e) => setName(e.currentTarget.value)} />
        </Field>
        {spaces.length > 1 ? (
          <fieldset className="flex min-w-0 flex-col">
            <legend className="text-sm leading-5 font-medium">Spaces</legend>
            <Checkbox className={OPTION} checked={all} onChange={(e) => setAll(e.currentTarget.checked)}>
              All spaces
            </Checkbox>
            {!all
              ? spaces.map((s) => (
                  <Checkbox
                    key={s.spaceId}
                    className={OPTION}
                    checked={picked.includes(s.spaceId)}
                    onChange={(e) => {
                      // Read now: React clears the event's currentTarget before a deferred state updater runs.
                      const checked = e.currentTarget.checked;
                      setPicked((p) => (checked ? [...p, s.spaceId] : p.filter((x) => x !== s.spaceId)));
                    }}
                  >
                    <RemoteText text={s.name} />
                  </Checkbox>
                ))
              : null}
          </fieldset>
        ) : null}
        <Checkbox className={OPTION} checked={readOnly} onChange={(e) => setReadOnly(e.currentTarget.checked)}>
          Read only
        </Checkbox>
      </div>
      <ModalActions>
        <ActionButton variant="default" onClick={create} disabled={!valid}>
          Create
        </ActionButton>
      </ModalActions>
    </Modal>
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
    <MoreFrame
      slot="app-passwords-screen"
      title="App passwords"
      active="app-passwords"
      // The icon alone at every width: "Create app password" in the card under it says the same in words.
      actions={<HeaderAction icon={Plus} label="New app password" onClick={() => setCreating(true)} />}
    >
      <Panel title="Connect a file app">
        {/* What to type into the app and the button on a phone, with the apps to use under them; side by side where there is room. */}
        <div className="grid gap-4 @2xl/pane:grid-cols-2 @2xl/pane:gap-6">
          <div className="flex min-w-0 flex-col gap-3.5">
            <Facts>
              <dt>Server</dt>
              <dd className={MONO}>{davUrl()}</dd>
              <dt>Username</dt>
              <dd className={MONO}>{DAV_USERNAME}</dd>
              <dt>Password</dt>
              <dd>a new app password</dd>
            </Facts>
            <Button className="@2xl/pane:self-start" onClick={() => setCreating(true)}>
              Create app password
            </Button>
          </div>
          <SuggestedApps />
        </div>
      </Panel>
      <Failed error={res.error} onRetry={res.reload} />
      {res.loading && !res.data ? (
        <Loading />
      ) : (res.data?.appPasswords ?? []).length === 0 ? (
        <Hint>No app passwords yet.</Hint>
      ) : (
        <List aria-label="App passwords">
          {res.data!.appPasswords.map((p) => (
            <ListRow
              key={p.appPasswordId}
              icon={KeyRound}
              title={
                <>
                  <RemoteText text={p.name} /> <span className="font-mono text-[13px] font-normal text-muted-foreground">…{p.hint}</span>
                </>
              }
              meta={
                <>
                  <RemoteText text={spaceNames(p, spaces)} />
                  {DOT}created {formatDateTime(p.createdAt)}
                  {DOT}
                  {oneLine(`used ${relativeTime(p.lastUsedAt)}`)}
                </>
              }
              chips={p.readOnly ? <Chip>read only</Chip> : null}
            >
              <ActionButton variant="danger" size="sm" className={SMALL} onClick={() => revoke(p)}>
                Revoke
              </ActionButton>
            </ListRow>
          ))}
        </List>
      )}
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
    </MoreFrame>
  );
}
