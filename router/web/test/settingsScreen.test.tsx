// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import refusal from "../../../contracts/examples/common/ErrorResponse.history-confirmation.json";
import example from "../../../contracts/examples/config/Settings.json";
import type { Settings } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { serverClock } from "../src/lib/clock.ts";
import { app } from "../src/state/app.ts";
import { cutoffDate } from "../src/ui/more/historyLoss.tsx";
import { SettingsScreen } from "../src/ui/more/SettingsScreen.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { render, typeInto } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// A lower "Keep file history" (config.md §6, D-334): the router refuses it with what would go, the screen asks the
// owner, and only "Delete older history" sends the same request again with `?confirmHistoryRetentionDays=<to>`.

const settings = example as unknown as Settings;
const details = refusal.error.details;
/** A number and its noun are joined by a no-break space. */
const nbsp = String.fromCharCode(160);

let root: HTMLElement | null = null;
afterEach(async () => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ stepUpAt: null, toasts: [] });
  // A closed dialog gives the focus back a moment later; let that pass before the next test.
  await new Promise((resolve) => setTimeout(resolve, 20));
});

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

const patches: Array<{ query: string; body: unknown }> = [];

/** Every other request: the settings, and nothing about notifications (push.test.ts and notifications.test.tsx have those). */
const others = (input: string) => (input === "/v1/settings" ? json(200, settings) : apiError(404, "not_found"));

function open(): HTMLElement {
  patches.length = 0;
  setFetch(async (input, init) => {
    const url = new URL(input, "https://router.test");
    if (url.pathname === "/v1/settings" && init.method === "PATCH") {
      const body = JSON.parse(String(init.body)) as Partial<Settings>;
      patches.push({ query: url.search, body });
      // The router saves the lower value only once the request repeats it.
      if (url.searchParams.get("confirmHistoryRetentionDays") === String(details.to)) return json(200, { ...settings, ...body });
      return json(422, refusal);
    }
    return others(input);
  });
  // A step-up made just now: saving asks for no passkey.
  app.set({ stepUpAt: serverClock.now() });
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<SettingsScreen />, root);
  return root;
}

const field = (el: Element, label: string) => {
  const l = [...el.querySelectorAll("label")].find((x) => x.textContent === label)!;
  return document.getElementById(l.htmlFor) as HTMLInputElement;
};
const button = (el: Element | null, text: string) => [...(el?.querySelectorAll("button") ?? [])].find((b) => b.textContent?.trim() === text);
const question = () => document.querySelector<HTMLElement>('[role="alertdialog"]');

describe("settings screen: a lower Keep file history", () => {
  it("asks first, names the two values, what goes and from which day; keeping sends nothing more and puts the stored value back", async () => {
    const el = open();
    await settle();
    const history = field(el, "Keep file history");
    expect(history.value).toBe("30");
    typeInto(history, "7");
    await settle();
    button(el, "Save")!.click();
    await settle();

    const dialog = question();
    expect(dialog?.getAttribute("aria-label")).toBe("Keep file history for 7 days instead of 30?");
    const said = dialog!.querySelector('[data-slot="alert-dialog-description"]')!.textContent;
    expect(said).toBe(
      `History from before ${cutoffDate(details.cutoffAt)} is deleted for good within the hour: 1,234${nbsp}earlier versions and 56${nbsp}items in Recently deleted.` +
        "This cannot be undone: raising the value later brings nothing back.",
    );
    expect([...dialog!.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["Delete older history", "Keep 30 days"]);
    expect(patches).toEqual([{ query: "", body: { historyRetentionDays: 7 } }]);

    button(dialog, "Keep 30 days")!.click();
    await settle();
    expect(question()).toBeNull();
    expect(patches).toHaveLength(1);
    expect(field(el, "Keep file history").value).toBe("30");
    // Nothing is marked as refused: the owner chose to keep the value.
    expect(el.querySelector('[data-slot="field-error"]')).toBeNull();
  });

  it("sends the same request again with the confirmation after Delete older history, and shows what was saved", async () => {
    const el = open();
    await settle();
    typeInto(field(el, "Keep file history"), "7");
    typeInto(field(el, "Recent sessions"), "20");
    await settle();
    button(el, "Save")!.click();
    await settle();
    button(question(), "Delete older history")!.click();
    await settle();
    expect(question()).toBeNull();
    expect(patches).toEqual([
      { query: "", body: { sessionRecentDays: 20, historyRetentionDays: 7 } },
      { query: "?confirmHistoryRetentionDays=7", body: { sessionRecentDays: 20, historyRetentionDays: 7 } },
    ]);
    expect(field(el, "Keep file history").value).toBe("7");
    expect(app.get().toasts.map((t) => t.text)).toContain("Settings saved.");
  });

  it("a refusal of another kind still marks the field and asks nothing", async () => {
    const el = open();
    setFetch(async (input, init) => {
      if (init.method === "PATCH") return json(422, { error: { code: "invalid_request", message: "no", retryable: false, details: { field: "historyRetentionDays" } } });
      return others(input);
    });
    await settle();
    typeInto(field(el, "Keep file history"), "7");
    await settle();
    button(el, "Save")!.click();
    await settle();
    expect(question()).toBeNull();
    expect(el.querySelector('[data-slot="field-error"]')?.textContent).toBe("Your router did not accept this value.");
  });
});
