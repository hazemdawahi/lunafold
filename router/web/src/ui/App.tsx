import type { ComponentChildren } from "preact";
import { useEffect } from "preact/hooks";
import type { SetupLink } from "../auth/links.ts";
import { app, getViewer } from "../state/app.ts";
import { useStore } from "../state/store.ts";
import { ApproveScreen } from "./auth/ApproveScreen.tsx";
import { SetupScreen } from "./auth/SetupScreen.tsx";
import { SignInScreen } from "./auth/SignInScreen.tsx";
import { StepUpSheet } from "./auth/StepUpSheet.tsx";
import { DialogHost } from "./dialogs.tsx";
import { EditorScreen } from "./editor/EditorScreen.tsx";
import { ConflictsScreen } from "./files/ConflictsScreen.tsx";
import { DeletedScreen } from "./files/DeletedScreen.tsx";
import { FilesScreen, SpacePicker } from "./files/FilesScreen.tsx";
import { FileViewer } from "./files/FileViewer.tsx";
import { HistoryScreen } from "./files/HistoryScreen.tsx";
import { LocksScreen } from "./files/LocksScreen.tsx";
import { ShareScreen } from "./files/ShareScreen.tsx";
import { Icon, Logo, Spinner } from "./kit.tsx";
import { AppPasswordsScreen } from "./more/AppPasswordsScreen.tsx";
import { DevicesScreen } from "./more/DevicesScreen.tsx";
import { MoreScreen, OpenedInAppScreen } from "./more/MoreScreen.tsx";
import { PasskeysScreen } from "./more/PasskeysScreen.tsx";
import { SettingsScreen } from "./more/SettingsScreen.tsx";
import { WebSessionsScreen } from "./more/WebSessionsScreen.tsx";
import { useRoute, type Route } from "./router.ts";
import { SessionScreen } from "./sessions/SessionScreen.tsx";
import { SessionsScreen } from "./sessions/SessionsScreen.tsx";
import { StatusScreen } from "./status/StatusScreen.tsx";

function Toasts() {
  const toasts = useStore(app, (s) => s.toasts);
  return (
    <div class="toasts" aria-live="polite">
      {toasts.map((t) => (
        <div key={t.id} class={`toast ${t.kind}`} role={t.kind === "error" ? "alert" : "status"}>
          {t.text}
        </div>
      ))}
    </div>
  );
}

function ConnBanner() {
  const conn = useStore(app, (s) => s.conn);
  if (conn.kind === "waiting" && conn.attempt >= 1) {
    return (
      <div class="conn-banner" role="status">
        Reconnecting…
        <button class="btn small" onClick={() => getViewer()?.checkHealth()}>
          Retry now
        </button>
      </div>
    );
  }
  if (conn.kind === "upgrade_required") {
    return (
      <div class="conn-banner" role="alert">
        A newer version is available.
        <button class="btn small" onClick={() => location.reload()}>
          Reload
        </button>
      </div>
    );
  }
  if (conn.kind === "replaced") {
    return (
      <div class="conn-banner" role="alert">
        Live updates stopped (this page connected too often).
        <button class="btn small" onClick={() => location.reload()}>
          Reload
        </button>
      </div>
    );
  }
  if (conn.kind === "forbidden") {
    return (
      <div class="conn-banner" role="alert">
        Live updates were refused. Reload the page.
      </div>
    );
  }
  return null;
}

const TABS: Array<{ id: string; label: string; icon: string; href: string }> = [
  { id: "sessions", label: "Sessions", icon: "chat", href: "#/" },
  { id: "files", label: "Files", icon: "folder", href: "#/files" },
  { id: "status", label: "Status", icon: "status", href: "#/status" },
  { id: "more", label: "More", icon: "menu", href: "#/more" },
];

function TabBar({ active }: { active: string }) {
  const status = useStore(app, (s) => s.status);
  const waiting = useStore(app, (s) => Object.values(s.sessions).filter((x) => !x.archived && x.pendingInputs > 0).length);
  const statusBadge = (status?.guards.length ?? 0) + (status?.warnings.length ?? 0);
  return (
    <nav class="tabbar" aria-label="Main">
      {TABS.map((t) => (
        <a key={t.id} href={t.href} aria-current={active === t.id ? "page" : undefined}>
          <Icon name={t.icon} />
          {t.label}
          {t.id === "sessions" && waiting > 0 ? <span class="dot">{waiting}</span> : null}
          {t.id === "status" && statusBadge > 0 ? <span class="dot">{statusBadge}</span> : null}
        </a>
      ))}
    </nav>
  );
}

/** Screen for a route, and the tab it belongs to (null = full screen, no tab bar). */
export function screenFor(r: Route): { tab: string | null; node: ComponentChildren } {
  const [a, b, c] = r.parts;
  const q = (k: string) => r.query.get(k) ?? "";
  switch (a) {
    case undefined:
    case "sessions":
      return { tab: "sessions", node: <SessionsScreen /> };
    case "s":
      return b ? { tab: null, node: <SessionScreen key={b} sessionId={b} /> } : { tab: "sessions", node: <SessionsScreen /> };
    case "status":
      return { tab: "status", node: <StatusScreen /> };
    case "files":
      return { tab: "files", node: b ? <FilesScreen key={`${b}:${q("path")}`} ns={b} dir={q("path")} /> : <SpacePicker /> };
    case "file":
      return { tab: null, node: <FileViewer key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} /> };
    case "edit":
      return { tab: null, node: <EditorScreen key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} /> };
    case "history":
      return { tab: null, node: <HistoryScreen ns={b ?? ""} path={q("path")} /> };
    case "deleted":
      return { tab: null, node: <DeletedScreen ns={b ?? ""} prefix={q("prefix")} /> };
    case "conflicts":
      return { tab: null, node: <ConflictsScreen ns={b ?? ""} /> };
    case "locks":
      return { tab: null, node: <LocksScreen ns={b ?? ""} prefix={q("prefix")} /> };
    case "share":
      return { tab: null, node: <ShareScreen id={r.query.get("id")} error={r.query.get("error")} /> };
    case "more":
      switch (b) {
        case "app-passwords":
          return { tab: "more", node: <AppPasswordsScreen /> };
        case "passkeys":
          return { tab: "more", node: <PasskeysScreen /> };
        case "web-sessions":
          return { tab: "more", node: <WebSessionsScreen /> };
        case "devices":
          return { tab: "more", node: <DevicesScreen /> };
        case "opened":
          return { tab: "more", node: <OpenedInAppScreen /> };
        case "settings":
          return { tab: "more", node: <SettingsScreen /> };
        default:
          return { tab: "more", node: c === undefined ? <MoreScreen /> : <MoreScreen /> };
      }
    default:
      return { tab: "sessions", node: <SessionsScreen /> };
  }
}

function Main() {
  const route = useRoute();
  const { tab, node } = screenFor(route);
  return (
    <div class="app">
      <ConnBanner />
      {node}
      {tab ? <TabBar active={tab} /> : null}
    </div>
  );
}

function Splash() {
  return (
    <div class="app">
      <div class="brand">
        <Logo size={72} />
        <Spinner />
      </div>
    </div>
  );
}

function useThemeAttribute(): void {
  const theme = useStore(app, (s) => s.theme);
  useEffect(() => {
    const root = document.documentElement;
    if (theme === "auto") delete root.dataset.theme;
    else root.dataset.theme = theme;
    const dark = theme === "dark" || (theme === "auto" && window.matchMedia("(prefers-color-scheme: dark)").matches);
    document.querySelector('meta[name="theme-color"]')?.setAttribute("content", dark ? "#121018" : "#f6f5fa");
  }, [theme]);
}

export function App({ setup }: { setup: SetupLink | null }) {
  const auth = useStore(app, (s) => s.auth);
  useThemeAttribute();
  let body: ComponentChildren;
  if (setup && auth !== "signed_in") body = <SetupScreen link={setup} />;
  else if (auth === "unknown") body = <Splash />;
  else if (auth !== "signed_in") body = <SignInScreen offline={auth === "offline"} />;
  else if (location.pathname === "/approve") body = <ApproveScreen />;
  else body = <Main />;
  return (
    <>
      {body}
      <Toasts />
      <DialogHost />
      <StepUpSheet />
    </>
  );
}
