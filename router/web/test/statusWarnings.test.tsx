// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import { statusApi } from "../src/api/routes.ts";
import type { DeploymentStatus, Warning } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import { StatusScreen } from "../src/ui/status/StatusScreen.tsx";
import { render } from "./helpers/render.ts";

// The warning `cleanup_failing` (files-api.md §3.2, D-336) shows in the list like the others, with its reason, how
// long the cleanup has failed and when it tries again.

const MIN = 60_000;

let root: HTMLElement | null = null;
beforeEach(() => void vi.spyOn(statusApi, "status").mockReturnValue(new Promise(() => undefined)));
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ status: null });
  vi.restoreAllMocks();
});

function warnings(list: Warning[]): HTMLElement[] {
  app.set({ status: { ...(statusExample as unknown as DeploymentStatus), warnings: list } });
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<StatusScreen />, root);
  return [...root.querySelectorAll<HTMLElement>('[data-slot="warning"]')];
}

const cleanup = (message: string, error: string): Warning => {
  const now = Date.now();
  return { code: "cleanup_failing", message, details: { part: "gc", failures: 4, since: now - 120 * MIN, retryAt: now + 8 * MIN, error }, deviceId: null };
};

describe("status warnings", () => {
  it("shows a failing cleanup with the router's message, its count, its first failure and the next try", () => {
    const message = "The router's cleanup keeps failing while removing unused data: R2 list: 500 internal error";
    const [item] = warnings([cleanup(message, "R2 list: 500 internal error")]);
    // A number and its unit are joined by a no-break space.
    const nbsp = String.fromCharCode(160);
    expect(item!.textContent).toBe(`${message}cleanup_failing · 4${nbsp}failures in a row, the first 2${nbsp}h ago · next try in 8${nbsp}min`);
  });

  it("names the reason itself where the message does not", () => {
    const [item] = warnings([cleanup("The router's cleanup keeps failing", "R2 list: 500 internal error")]);
    expect(item!.querySelector('[data-slot="warning-reason"]')?.textContent).toBe("Reason: R2 list: 500 internal error");
  });

  it("shows any other warning as before: its message and its code", () => {
    const [item] = warnings((statusExample as unknown as DeploymentStatus).warnings);
    expect(item!.textContent).toBe("80% of today's Durable Object row writes are usedfree_plan_quota");
  });
});
