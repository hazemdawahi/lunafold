import { useEffect, type ComponentType } from "react";
import { Cloud, Fingerprint, Globe, KeyRound, Monitor, Moon, Sun, type LucideIcon } from "lucide-react";
import { APP_VERSION } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, askStored, setTheme, type Theme } from "../../state/app.ts";
import { useKept, type KeptState } from "../../state/kept.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton } from "../kit.tsx";
import { storedWords } from "../machines/hub.ts";
import { PARTS } from "../machines/waiting.tsx";
import { href } from "../router.ts";
import { Loaded } from "../shared/Loaded.tsx";
import { Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { Segmented } from "../shared/Segmented.tsx";
import { SkeletonValue } from "../shared/Skeletons.tsx";
import { signOut } from "./signOut.tsx";
import { appsInShort, browsersInShort, passkeysInShort } from "./words.ts";

// Settings, behind the gear: what is set once, for this browser and for the account. What has a list of its own is one
// row here, with what is in it in a few words. The page with sessions of our own adds what a new one starts with, its
// agents and what rings (OurSettings.tsx).

/** What Settings has with sessions of our own. */
export interface SettingsParts {
  Start: ComponentType;
  Rings: ComponentType;
}

const THEMES: Array<{ id: Theme; label: string; icon: LucideIcon }> = [
  { id: "auto", label: "System", icon: Monitor },
  { id: "light", label: "Light", icon: Sun },
  { id: "dark", label: "Dark", icon: Moon },
];

/** One page of Settings. Its list says what stands beside its name; `instead` does while the hub cannot be asked. */
function PageRow<T>({ icon, name, href, list, words, instead }: { icon: LucideIcon; name: string; href: string; list: KeptState<T>; words: (data: T) => string; instead: string }) {
  const line = (
    <Loaded loading={!list.data && !list.error} skeleton={<SkeletonValue className="w-32" />}>
      {list.data ? <RemoteText className="block truncate" text={words(list.data)} /> : instead}
    </Loaded>
  );
  return <RackRow slot="settings-page" icon={icon} name={name} line={line} href={href} />;
}

/** Only where the hub has file apps: it is not asked for them where they sleep (contracts/launch.md). */
function FileAppsRow() {
  const apps = useKept("app-passwords", () => authApi.appPasswords());
  return <PageRow icon={KeyRound} name="File apps" href="#/settings/file-apps" list={apps} words={(d) => appsInShort(d.appPasswords)} instead="Your files in Finder and other apps" />;
}

/** The way to the hub's page, where its own numbers are. */
function HubRow() {
  const status = useStore(app, (s) => s.status);
  const stale = useStore(app, (s) => s.stale);
  useEffect(askStored, []);
  const words = (
    <Loaded loading={!status || stale} skeleton={<SkeletonValue className="w-28" />}>
      {status ? <span>{storedWords(status)}</span> : null}
    </Loaded>
  );
  return (
    <Rack className="-my-1">
      <RackRow slot="hub-row" icon={Cloud} name="Your hub" heading line={words} href={href(["machines", "hub"])} />
    </Rack>
  );
}

export function SettingsScreen({ ours }: { ours?: SettingsParts }) {
  const theme = useStore(app, (s) => s.theme);
  const me = useStore(app, (s) => s.me);
  // The same answers open the three pages at once.
  const passkeys = useKept("passkeys", () => authApi.passkeys());
  const browsers = useKept("web-sessions", () => authApi.webSessions());
  const fileApps = useStore(app, (s) => s.status?.awake?.includes("file_apps") === true);
  return (
    <Page slot="settings-screen" title="Settings" backHref="#/" className={PARTS}>
      {ours ? <ours.Start /> : null}
      <Section title="Sign-in" slot="sign-in">
        <Rack className="-my-1">
          <PageRow icon={Fingerprint} name="Passkeys" href="#/settings/passkeys" list={passkeys} words={(d) => passkeysInShort(d.passkeys, me?.passkeyId ?? null)} instead="Your face, your fingerprint or your screen lock" />
          <PageRow icon={Globe} name="Signed-in browsers" href="#/settings/browsers" list={browsers} words={(d) => browsersInShort(d.webSessions)} instead="Sign out one that you do not use any more" />
          {fileApps ? <FileAppsRow /> : null}
        </Rack>
      </Section>
      {/* What it has to say depends on this browser, and comes a moment later: nothing over it moves for that. */}
      {ours ? <ours.Rings /> : null}
      <Section title="Theme" slot="theme" className="gap-3">
        <div className="sm:max-w-md">
          <Segmented label="Theme" value={theme} options={THEMES} onChange={setTheme} />
        </div>
      </Section>
      {ours ? null : <HubRow />}
      <div className="flex flex-col gap-4">
        <ActionButton variant="danger" className="sm:self-start" onClick={signOut}>
          Sign out
        </ActionButton>
        <p className={QUIET_TEXT}>Lunafold web {APP_VERSION}</p>
      </div>
    </Page>
  );
}
