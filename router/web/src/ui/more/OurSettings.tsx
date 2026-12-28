import { Bot } from "lucide-react";
import { RemoteText } from "../../render/remoteText.tsx";
import { agentName, AGENTS_HREF, ownedAgents } from "../../state/agents.ts";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { NotificationSettings } from "../notifications/Notifications.tsx";
import { Choices } from "../shared/Choices.tsx";
import { QUIET_TEXT, Rack, RackRow } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { NewSessionMode } from "./NewSessionMode.tsx";
import { SettingsScreen, type SettingsParts } from "./SettingsScreen.tsx";
import { namesInShort } from "./words.ts";

// Settings on the page with sessions of our own.

function Start() {
  const stale = useStore(app, (s) => s.stale);
  // None on a hub that knows no other agents.
  const agents = ownedAgents(useStore(app, (s) => s.status));
  return (
    <>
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
    </>
  );
}

const PARTS: SettingsParts = { Start, Rings: NotificationSettings };

export const OurSettingsScreen = () => <SettingsScreen ours={PARTS} />;
