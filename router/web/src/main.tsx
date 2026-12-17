import { render } from "preact";
import { captureSetupLink } from "./auth/links.ts";
import { bootAuth, installGlobalHandlers } from "./state/app.ts";
import { App } from "./ui/App.tsx";
import "./styles.css";

// The setup code leaves the address bar before the page sends any request (auth.md §3).
const setup = captureSetupLink(location, history);

installGlobalHandlers();
render(<App setup={setup} />, document.getElementById("app")!);
void bootAuth();

if ("serviceWorker" in navigator && import.meta.env.PROD) {
  // Root scope: the share target (POST /share-target) and the offline shell (files-api.md §11.4).
  navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(() => undefined);
}
