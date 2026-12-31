// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import webRead from "../../../contracts/examples/files-api/AdminTokenRequest.web.json";
import devices from "../../../contracts/examples/files-api/DevicesResponse.json";
import { setFetch } from "../src/api/http.ts";
import { serverClock } from "../src/lib/clock.ts";
import { ApproveScreen } from "../src/ui/auth/ApproveScreen.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The approve screen shows what an admin-token request is for, from the web read of files-api.md §15.

const DETAILS = 'dl[aria-label="Request details"]';
const CODE = 'input[placeholder="ABCD-EFGH"]';

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  serverClock.reset();
});

async function mount(answer: (path: string) => Response): Promise<{ el: HTMLElement; paths: string[] }> {
  const paths: string[] = [];
  setFetch(async (input) => {
    const path = new URL(input, "https://router.test").pathname;
    paths.push(path);
    return answer(path);
  });
  history.replaceState(null, "", `/approve#${webRead.requestId}`);
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<ApproveScreen />, root);
  for (let i = 0; i < 10; i++) await flush();
  return { el: root, paths };
}

describe("approve screen", () => {
  it("shows the purpose, the requesting laptop's name and the expiry, and still asks for the code", async () => {
    serverClock.sync(webRead.expiresAt - 9 * 60_000);
    const { el, paths } = await mount((p) =>
      p === `/v1/admin-token-requests/${webRead.requestId}` ? json(200, webRead) : p === "/v1/devices" ? json(200, devices) : apiError(404, "not_found"),
    );
    const details = el.querySelector(DETAILS)!;
    expect(details).not.toBeNull();
    expect(details.textContent).toContain("lunafold machine rotate-token");
    expect(details.textContent).toContain("Studio MacBook");
    expect(details.textContent).toContain("in 9 min");
    expect(el.querySelector(CODE)).not.toBeNull();
    expect(paths).toEqual([`/v1/admin-token-requests/${webRead.requestId}`, "/v1/devices"]);
  });

  it("falls back to the code-only form when the router does not let the web read the request", async () => {
    for (const refusal of [apiError(404, "not_found"), apiError(403, "forbidden")]) {
      const { el } = await mount(() => refusal.clone());
      expect(el.querySelector(DETAILS)).toBeNull();
      expect(el.querySelector(CODE)).not.toBeNull();
      expect(el.querySelector('[role="alert"]')).toBeNull();
      render(null, el);
      el.remove();
    }
  });

  it("has no code and no answer at a hub with a list of machines, and says where the yes is given", async () => {
    const { el } = await mount(() => json(403, { error: { code: "forbidden", message: "no", retryable: false, details: { reason: "list" } } }));
    expect(el.querySelector("input, button:not([aria-label^='Copy'])")).toBeNull();
    expect(el.querySelector('[data-slot="secret"]')!.textContent).toBe("lunafold yes");
    expect(el.querySelector("a")!.getAttribute("href")).toBe("/#/");
  });
});
