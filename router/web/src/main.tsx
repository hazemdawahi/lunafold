import { createRoot } from "react-dom/client";
import { captureSetupLink } from "./auth/links.ts";
import { bootAuth, installGlobalHandlers } from "./state/app.ts";
import { App } from "./ui/App.tsx";
import { parseHash } from "./ui/router.ts";
import { layoutFor } from "./ui/shell/layout.ts";
import { preloadFor } from "./ui/shell/screens.tsx";
import "./index.css";
import "./styles.css";

// The setup code leaves the address bar before the page sends any request (auth.md §3).
const setup = captureSetupLink(location, history);

installGlobalHandlers();
createRoot(document.getElementById("app")!).render(<App setup={setup} />);
void bootAuth();
// What the address shows is not all in the start-up bundle (ui/shell/screens.tsx): its download starts now, beside
// the sign-in check, so it is there when the check answers.
if (!setup) preloadFor(parseHash(location.hash), layoutFor(window.innerWidth) !== "phone");

if ("serviceWorker" in navigator && import.meta.env.PROD) {
  // Root scope: the share target (POST /share-target) and the offline shell (files-api.md §11.4).
  navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(() => undefined);
}
