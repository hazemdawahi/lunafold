import { createRoot } from "react-dom/client";
import { captureSetupLink, watchSetupLink } from "./auth/links.ts";
import { app, bootAuth, installGlobalHandlers, showLastLook } from "./state/app.ts";
import { models } from "./state/models.ts";
import { keepLastLook, recall } from "./state/remember.ts";
import { installSending } from "./state/sending.ts";
import { App, applyTheme, SignInScreen } from "./ui/App.tsx";
import { installKeyboard } from "./ui/keyboard.ts";
import { installMotion } from "./ui/motion.ts";
import { currentRoute } from "./ui/router.ts";
import { layoutFor } from "./ui/shell/layout.ts";
import { preloadFor } from "./ui/shell/screens.tsx";
import "./index.css";
import "./styles.css";

// The setup code leaves the address bar before the page sends any request (auth.md §3).
const setup = captureSetupLink(location, history);
if (setup) watchSetupLink(window);

applyTheme(app.get().theme);
// What the page knew last time is in its first render; the hub is asked behind it (state/remember.ts). Not for a setup
// link or an approval: those pages show nothing of it.
const last = setup || location.pathname === "/approve" ? null : recall();
if (last) {
  models.set({ seen: last.models });
  showLastLook(last);
}
keepLastLook();
installGlobalHandlers();
installSending();
installMotion();
installKeyboard();
createRoot(document.getElementById("app")!).render(<App setup={setup} />);
void bootAuth();
// What the address shows is not all in the start-up bundle (ui/shell/screens.tsx): its download starts now, beside
// the sign-in check, so it is there when the check answers. Without a copy of last time the answer may well be "sign in".
if (!last) SignInScreen.preload();
if (!setup) preloadFor(currentRoute(), layoutFor(window.innerWidth) !== "phone");

if ("serviceWorker" in navigator && import.meta.env.PROD) {
  // Root scope: the share target (POST /share-target) and the offline shell (files-api.md §11.4).
  navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(() => undefined);
}
