// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import list from "../../../contracts/examples/files-api/AppPasswordsResponse.json";
import created from "../../../contracts/examples/files-api/CreateAppPasswordResponse.json";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import spacesExample from "../../../contracts/examples/files-api/SpacesResponse.json";
import type { DeploymentStatus } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { serverClock } from "../src/lib/clock.ts";
import { app } from "../src/state/app.ts";
import { AppPasswordsScreen } from "../src/ui/more/AppPasswordsScreen.tsx";
import { json } from "./helpers/fakeRouter.ts";
import { render, typeInto } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// An app password for chosen spaces (files-api.md §15). The browser tests create one for all spaces only, so the
// boxes of the single spaces are covered here: under React a box ticked after another one must still count.

const projects = spacesExample.spaces[0]!;
const notes = spacesExample.spaces[1]!;

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ status: null, stale: false, stepUpAt: null });
  location.hash = "";
});

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

describe("app passwords screen", () => {
  it("is led away from by the hub's word that it sleeps, never by the copy of the last look, which says nothing of it", async () => {
    setFetch(async () => json(200, list));
    location.hash = "#/settings/app-passwords";
    const { awake: _, ...copy } = { ...statusExample, awake: [] };
    app.set({ status: copy as unknown as DeploymentStatus, stale: true });
    root = document.createElement("div");
    document.body.appendChild(root);
    render(<AppPasswordsScreen />, root);
    await settle();
    expect(location.hash).toBe("#/settings/app-passwords");
    expect(root.querySelector('[data-slot="skeleton-region"]')).not.toBeNull();

    app.set({ stale: false });
    await settle();
    expect(location.hash).toBe("#/settings");
    expect(root.childElementCount).toBe(0);
  });

  it("sends every space ticked in the new app password sheet, in the order they were ticked", async () => {
    const posted: unknown[] = [];
    setFetch(async (input, init) => {
      if (new URL(input, "https://router.test").pathname === "/v1/app-passwords" && init.method === "POST") {
        posted.push(JSON.parse(String(init.body)));
        return json(200, created);
      }
      return json(200, list);
    });
    // Two spaces, and a step-up made just now, so creating asks for no passkey.
    app.set({ status: { ...statusExample, awake: ["file_apps"], spaces: spacesExample.spaces } as unknown as DeploymentStatus, stepUpAt: serverClock.now() });
    root = document.createElement("div");
    document.body.appendChild(root);
    render(<AppPasswordsScreen />, root);
    await settle();
    const tap = (within: Element, text: string) => [...within.querySelectorAll("button")].find((b) => b.textContent?.trim() === text)!.click();

    tap(root, "Create app password");
    await settle();
    const sheet = document.querySelector('[role="dialog"]')!;
    expect(sheet.getAttribute("aria-label")).toBe("New app password");
    typeInto(sheet.querySelector('input[placeholder="iPhone Owlfiles"]')!, "Files app");
    const boxes = () => [...sheet.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')];
    boxes()[0]!.click();
    await settle();
    // All folders, Projects, Notes, Read only.
    expect(boxes().map((b) => b.checked)).toEqual([false, false, false, false]);
    boxes()[2]!.click();
    boxes()[1]!.click();
    await settle();
    expect(boxes().map((b) => b.checked)).toEqual([false, true, true, false]);

    tap(sheet, "Create");
    await settle();
    expect(posted).toEqual([{ name: "Files app", spaces: [notes.spaceId, projects.spaceId] }]);
    expect(document.querySelector('[aria-label="App password"]')?.textContent).toBe(created.password);
  });
});
