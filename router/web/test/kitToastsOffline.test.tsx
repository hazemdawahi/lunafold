// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";
import { app, toast } from "../src/state/app.ts";
import { Toasts } from "../src/ui/kit.tsx";
import { render } from "./helpers/render.ts";

// The toasts are drawn by sonner, which the page loads after its start (src/ui/kitToasts.tsx). Here that part cannot
// be loaded, as on a phone that went offline before it was fetched: the toasts must still show.
vi.mock("../src/ui/kitToasts.tsx", () => {
  throw new Error("the toasts part could not be loaded");
});

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ toasts: [] });
  vi.restoreAllMocks();
});

it("a toast shows in the plain list, as an alert in a live region, when sonner cannot be loaded", async () => {
  // React reports the failed load on the console.
  vi.spyOn(console, "error").mockImplementation(() => undefined);
  root = document.body.appendChild(document.createElement("div"));
  render(<Toasts />, root);
  toast("The router could not be reached.", "error", 60_000);
  await new Promise<void>((resolve) => setTimeout(resolve, 300));
  const alerts = [...document.querySelectorAll('[data-slot="toasts"][aria-live="polite"] [role="alert"]')];
  expect(alerts.map((n) => n.textContent)).toEqual(["The router could not be reached."]);
  expect(document.querySelector("[data-sonner-toaster]")).toBeNull();
  // The list goes on working: the next toast shows too, and one that left the list goes.
  toast("Saved.", "success", 60_000);
  await new Promise<void>((resolve) => setTimeout(resolve, 20));
  expect(document.querySelector('[data-slot="toasts"] [role="status"]')?.textContent).toBe("Saved.");
  app.set({ toasts: [] });
  await new Promise<void>((resolve) => setTimeout(resolve, 20));
  expect(document.querySelector('[data-slot="toast"]')).toBeNull();
});
