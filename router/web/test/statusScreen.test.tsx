// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import { statusApi } from "../src/api/routes.ts";
import type { DeploymentStatus, Device } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import { StatusScreen } from "../src/ui/status/StatusScreen.tsx";
import { render } from "./helpers/render.ts";

// The status screen on a page that hears of news only (files-api.md §12): what it holds can be hours old. The time a laptop
// was last seen says something only of a laptop that is away, and the screen asks for the rest when it opens.

const HOUR = 3_600_000;

let root: HTMLElement | null = null;
beforeEach(() => void vi.spyOn(statusApi, "status").mockReturnValue(new Promise(() => undefined)));
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ status: null });
  vi.restoreAllMocks();
});

function row(presence: Device["presence"]): string {
  const status = statusExample as unknown as DeploymentStatus;
  const laptop = status.devices.find((d) => d.kind === "laptop")!;
  app.set({ status: { ...status, devices: [{ ...laptop, name: "air", primary: true, presence, lastSeenAt: Date.now() - 3 * HOUR, revokedAt: null }] } });
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<StatusScreen />, root);
  return root.querySelector('[data-slot="status-laptop"]')!.textContent!;
}

describe("the laptops of the status screen", () => {
  it("say when one that is away was last seen", () => {
    expect(row("offline")).toBe("air (home)3 h agooffline");
  });

  it("say it of one that sleeps too", () => {
    expect(row("sleeping")).toBe("air (home)3 h agosleeping");
  });

  it("name no old time beside one that is online", () => {
    expect(row("online")).toBe("air (home)online");
  });
});

it("asks the router when it opens: files that came in are no news, and the page can have been open for hours", async () => {
  const old = statusExample as unknown as DeploymentStatus;
  const [space, ...rest] = old.spaces;
  const asked = vi.spyOn(statusApi, "status").mockResolvedValue({ ...old, spaces: [{ ...space!, trackedFiles: 4321 }, ...rest] });
  app.set({ status: old });
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<StatusScreen />, root);
  await vi.waitFor(() => expect(root!.textContent).toContain("4321 files"));
  expect(asked).toHaveBeenCalledTimes(1);
});
