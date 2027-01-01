import { createRoot } from "react-dom/client";
import { captureSetupLink, watchSetupLink } from "./auth/links.ts";
import { app, bootAuth, installGlobalHandlers, showLastLook } from "./state/app.ts";
import { keepLastLook, recall } from "./state/remember.ts";
import { App, applyTheme, SignInScreen, startOurs } from "./ui/App.tsx";
import { installKeyboard } from "./ui/keyboard.ts";
import { installMotion } from "./ui/motion.ts";
import { currentRoute } from "./ui/router.ts";
import { layoutFor } from "./ui/shell/layout.ts";
import { preloadWorkspace } from "./ui/shell/workspaceScreens.tsx";
import "./index.css";
import "./styles.css";

// The setup code leaves the address bar before the page sends any request (auth.md §3).
const setup = captureSetupLink(location, history);
if (setup) watchSetupLink(window);

applyTheme(app.get().theme);
// What the page knew last time is in its first render; the hub is asked behind it (state/remember.ts). Not for a setup
// link or an approval: those pages show nothing of it.
const last = setup || location.pathname === "/approve" ? null : recall();
if (last) showLastLook(last);
keepLastLook();
installGlobalHandlers();
installMotion();
installKeyboard();
// A setup link in a browser that is signed in already is the page itself, so its address is, too.
void bootAuth().then(() => setup && app.get().auth === "signed_in" && history.replaceState(null, "", "/"));
const draw = () => createRoot(document.getElementById("app")!).render(<App setup={setup} />);
const wide = layoutFor(window.innerWidth) !== "phone";
if (setup) draw();
// The side with sessions of our own is a download too. The page's opening (index.html) stands until it is there.
else if (app.get().ourSessions) void startOurs(last, currentRoute(), wide).finally(draw);
else {
  draw();
  // What the address shows is not all in the start-up bundle (ui/shell/workspaceScreens.tsx): its download starts now,
  // beside the sign-in check, so it is there when the check answers.
  preloadWorkspace(currentRoute(), wide);
}
// Without a copy of last time the answer of the hub may well be "sign in".
if (!last) SignInScreen.preload();

if ("serviceWorker" in navigator && import.meta.env.PROD) {
  // Root scope: the share target (POST /share-target) and the offline shell (files-api.md §11.4).
  navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(() => undefined);
  // On the first visit the worker takes over late, and keeps nothing of what the page has loaded by then. The page asks for
  // those files once more, so that one visit is enough to open it without a net. A file that is on its way in that moment
  // is one of them: the browser names it when it has come.
  const files = `${location.origin}/assets/`;
  const keep = (list: PerformanceObserverEntryList) => {
    for (const { name, initiatorType, workerStart } of list.getEntries() as PerformanceResourceTiming[]) {
      if (name.startsWith(files) && !workerStart && initiatorType !== "fetch") fetch(name).catch(() => undefined);
    }
  };
  navigator.serviceWorker.addEventListener("controllerchange", () => new PerformanceObserver(keep).observe({ type: "resource", buffered: true }), { once: true });
}
