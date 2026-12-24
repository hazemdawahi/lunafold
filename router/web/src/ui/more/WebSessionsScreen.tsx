import { useState } from "react";
import type { WebSession } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { formatDateTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { useKept } from "../../state/kept.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { warningWords } from "../../state/warningWords.ts";
import { useNow } from "../hooks.ts";
import { UnlockQuestion, useQuestions } from "../machines/questions.ts";
import { PARTS, SLOW } from "../machines/waiting.tsx";
import { Sentence, SlowLine } from "../shared/Lines.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { Failed, Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow, SkeletonRack, UnderRows, useRowPage, WordButton } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { browserIcon } from "./browserIcon.ts";
import { RowWords } from "./RowWords.tsx";
import { signOut } from "./signOut.tsx";
import { browserLabel } from "./userAgent.ts";
import { dayWords, lately, ownFirst } from "./words.ts";

// Signed-in browsers (auth.md §5, §11): revoking another session needs a step-up; this one signs out.

/** The browser's own description of itself is long and tells little: it stands in the question, and in the list only when no short name is known. */
function BrowserRow({ s, now, onSignOut }: { s: WebSession; now: number; onSignOut(): void }) {
  const name = browserLabel(s.userAgent);
  return (
    <RackRow
      slot="list-row"
      part={s.webSessionId}
      icon={browserIcon(s.userAgent)}
      name={name ?? <RemoteText text={s.userAgent || "Unknown browser"} />}
      line={<RowWords more={`signed in ${dayWords(s.createdAt, now)}`}>{s.current ? "This browser" : `Active ${lately(s.lastUsedAt, now)}`}</RowWords>}
      action={
        <WordButton label={`Sign out ${name ?? "this browser"}`} onClick={onSignOut}>
          Sign out
        </WordButton>
      }
    />
  );
}

export function WebSessionsScreen() {
  const res = useKept("web-sessions", () => authApi.webSessions());
  const now = useNow();
  const [leaving, setLeaving] = useState<WebSession | null>(null);
  useRowPage("#/settings/browsers");
  useQuestions();
  // What changed on the account of late: a passkey, an app password, a machine (the hub's `security_event`).
  const changes = usePlacedWarnings(now).filter((w) => w.place.at === "settings" && w.place.page === "browsers");
  const list = res.data
    ? ownFirst(
        [...res.data.webSessions].sort((a, b) => b.lastUsedAt - a.lastUsedAt),
        (s) => s.current,
      )
    : null;
  const settled = list !== null || !!res.error;
  return (
    <Page slot="web-sessions-screen" title="Signed-in browsers" backHref="#/settings">
      {/* What stands under the list comes with it: nobody knows its length before it is there, so nothing ever moves. */}
      <Loaded loading={!settled} skeleton={<SkeletonRack rows={2} dated />} className={PARTS}>
        <div className="flex flex-col gap-4">
          <Failed error={res.error} onRetry={res.reload} />
          {list ? (
            <Rack label="Signed-in browsers">
              {list.map((s) => (
                <BrowserRow key={s.webSessionId} s={s} now={now} onSignOut={() => (s.current ? void signOut() : setLeaving(s))} />
              ))}
            </Rack>
          ) : null}
        </div>
        {changes.length > 0 ? (
          <UnderRows>
            <Section title="Recent changes" slot="recent-changes">
              <ul role="list" className="flex flex-col gap-2 type-row">
                {changes.map((w) => (
                  <li key={w.key} className="[overflow-wrap:anywhere]">
                    <Sentence text={warningWords(w).title} />
                  </li>
                ))}
              </ul>
            </Section>
          </UnderRows>
        ) : null}
      </Loaded>
      <SlowLine active={!settled} className={SLOW} />
      {leaving ? (
        <UnlockQuestion
          title={`Sign out ${browserLabel(leaving.userAgent) ?? "that browser"}?`}
          verb="Sign it out"
          reason="Sign out another browser"
          onClose={() => setLeaving(null)}
          run={async () => {
            await authApi.deleteWebSession(leaving.webSessionId);
            toast("Signed out.", "success");
            setLeaving(null);
            // Its row goes with the word that says so, not with the hub's next list.
            if (list) res.setData({ webSessions: list.filter((s) => s.webSessionId !== leaving.webSessionId) });
            res.reload();
          }}
        >
          <p>It gets back in only with a passkey.</p>
          <p className={QUIET_TEXT}>
            Signed in {formatDateTime(leaving.createdAt)}. Otherwise it stays signed in until {formatDateTime(leaving.expiresAt)}.
          </p>
          <p data-slot="user-agent" className={QUIET_TEXT}>
            <RemoteText text={leaving.userAgent} />
          </p>
        </UnlockQuestion>
      ) : null}
    </Page>
  );
}
