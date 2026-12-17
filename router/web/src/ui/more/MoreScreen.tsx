import { APP_VERSION } from "../../contract.ts";
import { openInApp } from "../../files/records.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, setTheme, type Theme } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { forgetOpenInApp } from "../files/OpenInApp.tsx";
import { ActionButton, Empty, Icon, Spinner, TopBar, useAsync } from "../kit.tsx";
import { href } from "../router.ts";
import { signOut } from "./WebSessionsScreen.tsx";

const THEMES: Array<{ id: Theme; label: string }> = [
  { id: "auto", label: "Auto" },
  { id: "light", label: "Light" },
  { id: "dark", label: "Dark" },
];

function Link({ to, icon, title, meta }: { to: string; icon: string; title: string; meta: string }) {
  return (
    <a class="list-item" href={to}>
      <span class="file-icon" aria-hidden="true">
        <Icon name={icon} size={20} />
      </span>
      <span class="main">
        <span class="title">{title}</span>
        <span class="meta">{meta}</span>
      </span>
    </a>
  );
}

export function MoreScreen() {
  const theme = useStore(app, (s) => s.theme);
  return (
    <div class="screen">
      <TopBar title="More" />
      <div class="content">
        <div class="list">
          <Link to="#/more/settings" icon="sliders" title="Settings" meta="Daily cloud budget, time limits, file history" />
          <Link to="#/more/app-passwords" icon="key" title="Connect a file app" meta="App passwords for WebDAV" />
          <Link to="#/more/opened" icon="open" title="Opened in other apps" meta="Replace files with your edited versions" />
          <Link to="#/more/devices" icon="laptop" title="Devices" meta="Laptops and the cloud machine" />
          <Link to="#/more/passkeys" icon="lock" title="Passkeys" meta="Add, rename or delete" />
          <Link to="#/more/web-sessions" icon="status" title="Signed-in browsers" meta="Sign out other browsers" />
        </div>
        <section class="card">
          <h2>Appearance</h2>
          <div class="segmented" role="group" aria-label="Theme">
            {THEMES.map((t) => (
              <button key={t.id} aria-pressed={theme === t.id} onClick={() => setTheme(t.id)}>
                {t.label}
              </button>
            ))}
          </div>
        </section>
        <ActionButton class="btn block danger" onClick={signOut}>
          Sign out
        </ActionButton>
        <p class="muted small-text" style={{ textAlign: "center" }}>
          Lunafold web {APP_VERSION}
        </p>
      </div>
    </div>
  );
}

export function OpenedInAppScreen() {
  const res = useAsync(() => openInApp.list(), []);
  const list = res.data ?? [];
  return (
    <div class="screen">
      <TopBar backHref="#/more" title="Opened in other apps" />
      <div class="content">
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : list.length === 0 ? (
          <Empty>Files you open in another app show up here until you replace them.</Empty>
        ) : (
          <div class="list">
            {list.map((r) => (
              <div class="list-item" key={`${r.namespace}:${r.path}`}>
                <a class="main" href={href(["file", r.namespace], { path: r.path })} style={{ color: "inherit", textDecoration: "none" }}>
                  <span class="title">
                    <RemoteText text={r.name} />
                  </span>
                  <span class="meta">
                    <RemoteText text={r.path} /> · version {r.version} · {relativeTime(r.openedAt)}
                  </span>
                </a>
                <ActionButton class="btn small" onClick={() => forgetOpenInApp(r).then(res.reload)}>
                  Forget
                </ActionButton>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
