// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import { statusApi } from "../src/api/routes.ts";
import type { DeploymentStatus } from "../src/contract.ts";
import { app, onViewerMessage } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { HubPage } from "../src/ui/machines/HubPage.tsx";
import { MachinesScreen } from "../src/ui/machines/MachinesScreen.tsx";
import { nowOf } from "../src/ui/machines/now.ts";
import { device, serverDevice, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";

// The hub tells pages news only (files-api.md §12), so what a page holds can be hours old: the files that came in since,
// and when a machine that is online was last heard.

const HOUR = 3_600_000;
const MB = 1024 ** 2;
const holding = (bytes: number): DeploymentStatus => {
  const s = status();
  return { ...s, storage: { kind: "do", usedBytes: bytes }, spaces: s.spaces.map((x) => ({ ...x, totalBytes: bytes })) };
};

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ status: null, sessionsLoaded: false });
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("what is stored", () => {
  for (const [name, Screen] of [["the machines", MachinesScreen], ["the hub's own page", HubPage]] as const) {
    it(`is asked for again when ${name} open, but not right after a status`, async () => {
      vi.useFakeTimers({ toFake: ["Date"] });
      const asked = vi.spyOn(statusApi, "status").mockResolvedValue(holding(900 * MB));
      const show = () => {
        root = document.createElement("div");
        document.body.appendChild(root);
        render(<Screen />, root);
      };
      app.set({ sessionsLoaded: true, stale: false });
      onViewerMessage({ type: "status.changed", status: holding(100 * MB) } as never);
      show();
      expect(asked).not.toHaveBeenCalled();
      expect(root!.textContent).toContain("100 MB");
      render(null, root!);
      vi.setSystemTime(Date.now() + HOUR);
      show();
      await vi.waitFor(() => expect(root!.textContent).toContain("900 MB"));
      expect(asked).toHaveBeenCalledTimes(1);
    });
  }
});

it("names when a machine was last heard only beside one that is away", () => {
  const now = Date.now();
  const line = (presence: "online" | "offline") => nowOf(machinesOf(status({ devices: [device({ presence, lastSeenAt: now - 3 * HOUR }), serverDevice()] }))[0]!, [], now, "en-US").text;
  expect(line("offline")).toMatch(/^Offline since /);
  expect(line("online")).not.toMatch(/since|ago/);
});
