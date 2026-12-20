import { FileText, Monitor, Moon, SquareArrowOutUpRight, Sun, type LucideIcon } from "lucide-react";
import { APP_VERSION } from "../../contract.ts";
import { openInApp } from "../../files/records.ts";
import { DOT, oneLine, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, setTheme, type Theme } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { forgetOpenInApp } from "../files/OpenInApp.tsx";
import { ActionButton, useAsync } from "../kit.tsx";
import { href } from "../router.ts";
import { MoreFrame, MoreMenu } from "./MoreFrame.tsx";
import { FOCUS, Hint, List, ListRow, Loading, Panel, Segmented, SMALL } from "./page.tsx";
import { signOut } from "./WebSessionsScreen.tsx";
import { cn } from "@/lib/utils";

const THEMES: Array<{ id: Theme; label: string; icon: LucideIcon }> = [
  { id: "auto", label: "Auto", icon: Monitor },
  { id: "light", label: "Light", icon: Sun },
  { id: "dark", label: "Dark", icon: Moon },
];

/**
 * The More place itself: on a phone the menu of its screens, then what belongs to this browser (its theme and its
 * sign-out). Where the rail shows, the rail is the menu and this screen is what belongs to the browser.
 */
export function MoreScreen() {
  const theme = useStore(app, (s) => s.theme);
  return (
    <MoreFrame slot="more-screen" title="More" active={null}>
      <MoreMenu />
      <Panel title="Appearance" className="@md/pane:max-w-md">
        <Segmented label="Theme" value={theme} options={THEMES} onChange={setTheme} />
      </Panel>
      <ActionButton variant="danger" block className="@md/pane:w-auto @md/pane:self-start" onClick={signOut}>
        Sign out
      </ActionButton>
      <p className="text-center text-xs leading-5 text-muted-foreground @md/pane:text-left">Lunafold web {APP_VERSION}</p>
    </MoreFrame>
  );
}

export function OpenedInAppScreen() {
  const res = useAsync(() => openInApp.list(), []);
  const list = res.data ?? [];
  return (
    <MoreFrame slot="opened-screen" title="Opened in other apps" active="opened">
      {res.loading && !res.data ? (
        <Loading />
      ) : list.length === 0 ? (
        <Hint icon={SquareArrowOutUpRight}>Files you open in another app show up here until you replace them.</Hint>
      ) : (
        <List>
          {list.map((r) => (
            <ListRow
              key={`${r.namespace}:${r.path}`}
              icon={FileText}
              title={
                <a className={cn("rounded-sm hover:underline", FOCUS)} href={href(["file", r.namespace], { path: r.path })}>
                  <RemoteText text={r.name} />
                </a>
              }
              meta={
                <>
                  <RemoteText text={r.path} />
                  {DOT}
                  {oneLine(`version ${r.version}`)}
                  {DOT}
                  {oneLine(relativeTime(r.openedAt))}
                </>
              }
            >
              <ActionButton variant="outline" size="sm" className={SMALL} onClick={() => forgetOpenInApp(r).then(res.reload)}>
                Forget
              </ActionButton>
            </ListRow>
          ))}
        </List>
      )}
    </MoreFrame>
  );
}
