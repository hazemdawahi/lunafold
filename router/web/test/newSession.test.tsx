// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import type { DeploymentStatus } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app } from "../src/state/app.ts";
import { NewSessionSheet } from "../src/ui/sessions/NewSessionSheet.tsx";
import { apiError } from "./helpers/fakeRouter.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The mode New session starts on (config.md §6, D-377): the owner's default, read once, so that a form he has open never
// turns to another mode under him.

const status = (mode?: string): DeploymentStatus => {
  const s = structuredClone(statusExample) as unknown as DeploymentStatus;
  return { ...s, settings: { ...s.settings, ...(mode ? { newSessionModes: { claude: mode } } : {}) } };
};

let root: HTMLElement | null = null;
afterEach(async () => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ status: null });
  // A closed dialog gives the focus back a moment later; let that pass before the next test.
  await new Promise((resolve) => setTimeout(resolve, 20));
});

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

async function open(): Promise<() => string> {
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<NewSessionSheet onClose={() => undefined} />, root);
  await settle();
  return () => {
    const label = [...document.querySelectorAll("label")].find((l) => l.textContent === "Permission mode")!;
    return (document.getElementById(label.htmlFor) as HTMLSelectElement).value;
  };
}

describe("New session: the mode it starts on", () => {
  it("is the owner's default, and an open form keeps it when the default changes", async () => {
    app.set({ status: status("plan") });
    const mode = await open();
    expect(mode()).toBe("plan");
    app.set({ status: status("bypassPermissions") });
    await settle();
    expect(mode()).toBe("plan");
  });

  it("is the mode that asks until the first status is there", async () => {
    const mode = await open();
    expect(mode()).toBe("default");
    app.set({ status: status("acceptEdits") });
    await settle();
    expect(mode()).toBe("acceptEdits");
  });

  it("says what the router refused about the mode, not about the folder", async () => {
    setFetch(async () => apiError(422, "invalid_request", { details: { field: "agentModeId", reason: "format" } }));
    app.set({ status: status("plan") });
    await open();
    [...document.querySelectorAll("button")].find((b) => b.textContent === "Start session")!.click();
    await settle();
    expect(document.querySelector('[role="alert"]')?.textContent).toBe("This mode cannot be picked.");
  });
});
