import { Bot, Fingerprint, Globe, KeyRound, Monitor, Moon, Sun, type LucideIcon } from "lucide-react";
import { APP_VERSION } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { agentName, AGENTS_HREF, ownedAgents } from "../../state/agents.ts";
import { app, setTheme, type Theme } from "../../state/app.ts";
import { useKept, type KeptState } from "../../state/kept.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton } from "../kit.tsx";
import { PARTS } from "../machines/waiting.tsx";
import { NotificationSettings } from "../notifications/Notifications.tsx";
import { Choices } from "../shared/Choices.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { Segmented } from "../shared/Segmented.tsx";
import { SkeletonValue } from "../shared/Skeletons.tsx";
import { NewSessionMode } from "./NewSessionMode.tsx";
import { signOut } from "./signOut.tsx";
import { appsInShort, browsersInShort, namesInShort, passkeysInShort } from "./words.ts";

// Settings, behind the gear: what is set once, for this browser and for the account. What has a list of its own is one
// row here, with what is in it in a few words.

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

export function SettingsScreen() {
  const theme = useStore(app, (s) => s.theme);
  const me = useStore(app, (s) => s.me);
  const stale = useStore(app, (s) => s.stale);
  // None on a hub that knows no other agents.
  const agents = ownedAgents(useStore(app, (s) => s.status));
  // The same answers open the three pages at once.
  const passkeys = useKept("passkeys", () => authApi.passkeys());
  const browsers = useKept("web-sessions", () => authApi.webSessions());
  const apps = useKept("app-passwords", () => authApi.appPasswords());
  return (
    <Page slot="settings-screen" title="Settings" backHref="#/" className={PARTS}>
      <Section title="New sessions" slot="new-sessions" className="gap-3">
        <Choices />
        <p className={QUIET_TEXT}>For a project without a session yet. After that a new one starts like the last one there.</p>
        <NewSessionMode />
      </Section>
      {agents && !stale ? (
        <Section title="Agents" slot="agents">
          <Rack className="-my-1">
            <RackRow slot="settings-page" icon={Bot} name="Your agents" line={<RemoteText className="block truncate" text={namesInShort(agents.map(agentName))} />} href={AGENTS_HREF} />
          </Rack>
        </Section>
      ) : null}
      <Section title="Sign-in" slot="sign-in">
        <Rack className="-my-1">
          <PageRow icon={Fingerprint} name="Passkeys" href="#/settings/passkeys" list={passkeys} words={(d) => passkeysInShort(d.passkeys, me?.passkeyId ?? null)} instead="Your face, your fingerprint or your screen lock" />
          <PageRow icon={Globe} name="Signed-in browsers" href="#/settings/browsers" list={browsers} words={(d) => browsersInShort(d.webSessions)} instead="Sign out one that you do not use any more" />
          <PageRow icon={KeyRound} name="File apps" href="#/settings/file-apps" list={apps} words={(d) => appsInShort(d.appPasswords)} instead="Your files in Finder and other apps" />
        </Rack>
      </Section>
      {/* What it has to say depends on this browser, and comes a moment later: nothing over it moves for that. */}
      <NotificationSettings />
      <Section title="Theme" slot="theme" className="gap-3">
        <div className="sm:max-w-md">
          <Segmented label="Theme" value={theme} options={THEMES} onChange={setTheme} />
        </div>
      </Section>
      <div className="flex flex-col gap-4">
        <ActionButton variant="danger" className="sm:self-start" onClick={signOut}>
          Sign out
        </ActionButton>
        <p className={QUIET_TEXT}>Lunafold web {APP_VERSION}</p>
      </div>
    </Page>
  );
}
