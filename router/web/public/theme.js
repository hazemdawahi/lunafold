// The theme that was chosen in Settings (src/state/app.ts keeps it), before the first paint: without this the page would
// open in the system's theme and change under the eye. index.html loads it; the page's CSP allows no script in the page
// itself. It is kept for a week by its name (_headers) and for good by the service worker: a change needs another name.
try {
  const theme = localStorage.getItem("lunafold.theme");
  if (theme === "light" || theme === "dark") document.documentElement.dataset.theme = theme;
} catch {
  // Storage is blocked: the system's theme.
}
