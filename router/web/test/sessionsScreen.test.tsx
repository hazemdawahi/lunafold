// @vitest-environment happy-dom
import { afterEach, expect, it } from "vitest";
import waits from "../../../contracts/examples/stream/SessionsChangedMsg.requests.json";
import { setFetch } from "../src/api/http.ts";
import { app, onViewerMessage } from "../src/state/app.ts";
import { useStore } from "../src/state/store.ts";
import type { RouterToViewerMsg } from "../src/contract.ts";
import { NewSessionSheet } from "../src/ui/sessions/NewSessionSheet.tsx";
import { SessionsScreen } from "../src/ui/sessions/SessionsScreen.tsx";
import { json } from "./helpers/fakeRouter.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// A new session that waits for the sleeping laptop is in the list and can be cancelled there; only one that needs the
// owner's trust asks for an answer (stream.md §6, D-453).

const [, away] = waits.requests;
let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ requests: [], openRequest: null, sessionsLoaded: false });
});

/** The list with the sheet the shell opens over it (AppShell.tsx). */
function Page() {
  const asked = useStore(app, (s) => s.openRequest);
  return (
    <>
      <SessionsScreen />
      {asked ? <NewSessionSheet asked={asked} onClose={() => app.set({ openRequest: null })} /> : null}
    </>
  );
}

const settle = async () => {
  for (let i = 0; i < 10; i++) await flush();
};
const rows = (section: string) => [...root!.querySelectorAll(`[data-slot="${section}"] [data-slot="request-row"]`)] as HTMLElement[];
const button = (text: string) => [...document.querySelectorAll<HTMLElement>('[role="dialog"] button')].find((b) => b.textContent === text)!;

it("lists it as paused under Recent; its sheet says for what it waits, stays closed once closed, and cancels it", async () => {
  const calls: string[] = [];
  setFetch(async (input, init) => {
    calls.push(`${init.method} ${new URL(input, "https://router.test").pathname}`);
    return json(200, { ...away, state: "cancelled", pausedReason: null });
  });
  root = document.createElement("div");
  document.body.appendChild(root);
  onViewerMessage(waits as unknown as RouterToViewerMsg);
  render(<Page />, root);
  expect(rows("sessions-waiting").map((r) => r.textContent)).toEqual([expect.stringMatching(/^New session in projects\/appNeeds you/)]);
  expect(rows("sessions-recent").map((r) => r.textContent)).toEqual([expect.stringMatching(/^New session in projects\/sitePaused/)]);

  rows("sessions-recent")[0]!.click();
  await settle();
  const sheet = document.querySelector('[role="dialog"]')!;
  expect(sheet.textContent).toContain("Your laptop is asleep or offline. Open it, and this session goes on.");
  expect(sheet.textContent).toContain("You can close this. It waits in the list, and starts when it can.");
  button("Close").click();
  await settle();
  expect([document.querySelector('[role="dialog"]'), rows("sessions-recent").length]).toEqual([null, 1]);

  rows("sessions-recent")[0]!.click();
  await settle();
  button("Cancel").click();
  await settle();
  expect(calls).toEqual([`DELETE /v1/session-requests/${away!.requestId}`]);
  expect(document.querySelector('[role="dialog"]')!.textContent).toContain("Cancelled.");
});
