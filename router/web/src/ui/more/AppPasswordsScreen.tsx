import { useEffect, useState } from "react";
import { KeyRound } from "lucide-react";
import type { AppPassword, CreateAppPasswordResponse, Space } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { unlockName } from "../../auth/unlock.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { useKept } from "../../state/kept.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { confirm } from "../dialogs.tsx";
import { useAwake, useNow, useSpaces } from "../hooks.ts";
import { Button, Checkbox, Field, Input, Modal, ModalActions } from "../kit.tsx";
import { atAddress, navigate } from "../router.ts";
import { PARTS, SLOW } from "../machines/waiting.tsx";
import { SlowLine } from "../shared/Lines.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { Notices } from "../shared/Notices.tsx";
import { Failed, Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow, SkeletonRack, UnderRows, useRowPage, WordButton } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { CopyLine } from "./CopyLine.tsx";
import { OpenedInApps } from "./OpenedInApps.tsx";
import { RowWords } from "./RowWords.tsx";
import { SettingsListWaiting } from "./waiting.tsx";
import { dayWords, usedWords } from "./words.ts";
import { cn } from "@/lib/utils";

// App passwords for WebDAV file apps (files-api.md §15, auth.md §7, webdav.md §11): created with a step-up, the
// password is shown once.

const DAV_USERNAME = "lunafold";
const davUrl = (origin: string = location.origin): string => `${origin}/dav/`;

/** What a file app asks for when it connects. */
function Address({ className }: { className?: string }) {
  return (
    <div className={cn("flex flex-col gap-2.5", className)}>
      <CopyLine label="Server" title="Server" what="Server address" text={davUrl()} />
      <CopyLine label="User name" title="User name" what="User name" text={DAV_USERNAME} />
    </div>
  );
}

/** The apps that open the files on the device the owner holds; the guide has the ones for all others. */
export function appsHere(ua: string = navigator.userAgent, touch: boolean = navigator.maxTouchPoints > 1): string {
  // An iPad asks for the page of a Mac: only its touch screen tells them apart.
  if (/iPhone|iPad/.test(ua) || (/Macintosh/.test(ua) && touch)) return "On an iPhone or iPad: Owlfiles, WebDAV Manager or FE File Explorer. The Files app alone cannot connect.";
  if (/Android/.test(ua)) return "On Android: Owlfiles or DAVx⁵.";
  if (/Macintosh/.test(ua)) return "On a Mac: Finder (Go, Connect to Server), rclone or Cyberduck.";
  return "On a computer: rclone or Cyberduck.";
}

const SuggestedApps = () => (
  <p data-slot="suggested-apps" className={cn(QUIET_TEXT, "text-pretty")}>
    {appsHere()}
  </p>
);

function ShownOnce({ res, onClose }: { res: CreateAppPasswordResponse; onClose(): void }) {
  return (
    <Modal title="Connect a file app" description="The password is shown only now. Type it into the app, then close this sheet." onClose={onClose}>
      <div className="flex flex-col gap-2.5 pt-1">
        <CopyLine label="App password" title="Password" what="Password" text={res.password} />
        <Address />
      </div>
      <div className="mt-5">
        <SuggestedApps />
      </div>
      <ModalActions>
        <Button onClick={onClose}>Done</Button>
      </ModalActions>
    </Modal>
  );
}

function CreateSheet({ spaces, onCreated, onClose }: { spaces: Space[]; onCreated(r: CreateAppPasswordResponse): void; onClose(): void }) {
  const [name, setName] = useState("");
  const [all, setAll] = useState(true);
  const [picked, setPicked] = useState<string[]>([]);
  const [readOnly, setReadOnly] = useState(false);
  const valid = name.trim().length >= 1 && name.trim().length <= 64 && (all || picked.length > 0);
  const create = async () => onCreated(await authApi.createAppPassword({ name: name.trim(), spaces: all ? null : picked, ...(readOnly ? { readOnly: true } : {}) }));
  return (
    <Modal title="New app password" onClose={onClose}>
      <Field label="Name" hint="One for each app or device, so that you can take back a single one.">
        <Input value={name} maxLength={64} placeholder="iPhone Owlfiles" onChange={(e) => setName(e.currentTarget.value)} />
      </Field>
      <div className="mt-3 flex flex-col">
        {spaces.length > 1 ? (
          <fieldset className="flex min-w-0 flex-col">
            <legend className="mb-1 type-quiet font-medium">Folders</legend>
            <Checkbox checked={all} onChange={(e) => setAll(e.currentTarget.checked)}>
              All folders
            </Checkbox>
            {!all
              ? spaces.map((s) => (
                  <Checkbox
                    key={s.spaceId}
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
        <Checkbox checked={readOnly} onChange={(e) => setReadOnly(e.currentTarget.checked)}>
          Read only
        </Checkbox>
      </div>
      <ModalActions className="md:items-center md:gap-4">
        <UnlockButton reason="Create an app password" run={create} disabled={!valid}>
          Create
        </UnlockButton>
        <p className={cn(QUIET_TEXT, "max-md:text-center")}>Asks for {unlockName()}.</p>
      </ModalActions>
    </Modal>
  );
}

/** Where it reaches: nothing while that is everywhere, as it is for most. */
function reachWords(p: AppPassword, spaces: Space[]): string | null {
  const names = p.spaces === null ? null : p.spaces.map((id) => spaces.find((s) => s.spaceId === id)?.name ?? id).join(", ");
  return [names && `Only ${names}`, p.readOnly && "Read only"].filter(Boolean).join(". ") || null;
}

export function AppPasswordsScreen() {
  // While it sleeps (contracts/launch.md) its address leads to Settings. Until the hub has said it, what stands in for the page stays.
  const awake = useAwake("file_apps");
  useEffect(() => {
    if (awake === false && atAddress()) navigate("#/settings", true);
  }, [awake]);
  if (awake) return <AppPasswords />;
  if (awake === false) return null;
  return (
    <SettingsListWaiting title="File apps">
      <div className="invisible mt-2">
        <SuggestedApps />
      </div>
    </SettingsListWaiting>
  );
}

function AppPasswords() {
  const spaces = useSpaces();
  const res = useKept("app-passwords", () => authApi.appPasswords());
  const now = useNow();
  const blocked = usePlacedWarnings(now).filter((w) => w.place.at === "settings" && w.place.page === "file-apps");
  const [creating, setCreating] = useState(false);
  const [created, setCreated] = useState<CreateAppPasswordResponse | null>(null);
  const list = res.data?.appPasswords ?? null;
  const settled = list !== null || !!res.error;
  /** The list was there from the first moment, as last time: then nothing fades in. */
  const [known] = useState(settled);
  useRowPage("#/settings/file-apps");

  const revoke = async (p: AppPassword) => {
    if (!(await confirm(`Revoke “${escapeRemote(p.name)}”?`, "The app that uses it loses access at once, and the files it has in use are free again.", "Revoke", true))) return;
    await authApi.deleteAppPassword(p.appPasswordId);
    toast("Revoked.", "success");
    // Its row goes with the word that says so, not with the hub's next list.
    if (list) res.setData({ appPasswords: list.filter((x) => x.appPasswordId !== p.appPasswordId) });
    res.reload();
  };

  return (
    <Page slot="app-passwords-screen" title="File apps" backHref="#/settings" className={PARTS}>
      <Notices warnings={blocked} />
      <Section title="Connect a file app" className="gap-3">
        <p className={QUIET_TEXT}>Open your files in Finder, in Owlfiles or in another app. Each app gets a password of its own.</p>
        <Address className="@2xl/page:grid @2xl/page:grid-cols-2" />
        <Button className="sm:self-start" onClick={() => setCreating(true)}>
          Create app password
        </Button>
        <div className="mt-2">
          <SuggestedApps />
        </div>
      </Section>
      <Section title="App passwords">
        <Loaded loading={!settled} skeleton={<SkeletonRack rows={2} dated className="-my-1" />}>
          <Failed error={res.error} onRetry={res.reload} />
          {list?.length === 0 ? <p className={QUIET_TEXT}>None yet.</p> : null}
          {list && list.length > 0 ? (
            <Rack label="App passwords" className="-my-1">
              {list.map((p) => (
                <RackRow
                  key={p.appPasswordId}
                  slot="list-row"
                  part={p.appPasswordId}
                  icon={KeyRound}
                  name={<RemoteText text={p.name} />}
                  fact={<span className="type-code">…{p.hint}</span>}
                  line={
                    <RowWords more={`added ${dayWords(p.createdAt, now)}`}>
                      <RemoteText text={[reachWords(p, spaces), usedWords(p.lastUsedAt, now)].filter(Boolean).join(". ")} />
                    </RowWords>
                  }
                  action={
                    <WordButton label={`Revoke ${escapeRemote(p.name)}`} onClick={() => revoke(p)}>
                      Revoke
                    </WordButton>
                  }
                />
              ))}
            </Rack>
          ) : null}
        </Loaded>
        <SlowLine active={!settled} className={SLOW} />
      </Section>
      {/* With the list, whose length nobody knows before it is there: from then on it only makes room for a row. */}
      {settled ? (
        <UnderRows className={cn(!known && "appear")}>
          <OpenedInApps />
        </UnderRows>
      ) : null}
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
    </Page>
  );
}
