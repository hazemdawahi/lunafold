// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import { setFetch } from "../src/api/http.ts";
import { app } from "../src/state/app.ts";
import { Composer } from "../src/ui/sessions/Composer.tsx";
import { json } from "./helpers/fakeRouter.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The prompt box keeps what is typed and not yet sent. The chat screen is built again when the layout changes (a phone
// turned on its side) and when a file opens as its own screen on a phone; the text must be there afterwards.

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  // Empties the drafts for the next test.
  app.set({ auth: "signed_out" });
  app.set({ auth: "unknown" });
});

function mount(sessionId: string): HTMLTextAreaElement {
  if (!root) {
    root = document.createElement("div");
    document.body.appendChild(root);
  }
  render(<Composer sessionId={sessionId} detail={null} />, root);
  return root.querySelector<HTMLTextAreaElement>('textarea[aria-label="Message"]')!;
}

function unmount(): void {
  render(null, root!);
}

/** Types into the box React controls: the value is set below React's own setter, then the input event bubbles to it. */
function type(el: HTMLTextAreaElement, value: string): void {
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

describe("Composer draft", () => {
  it("is still there when the chat screen is built again, for its own session only", async () => {
    type(mount("ses_a"), "a half written prompt");
    await settle();
    unmount();
    expect(mount("ses_a").value).toBe("a half written prompt");
    unmount();
    expect(mount("ses_b").value).toBe("");
  });

  it("is gone once the prompt is sent", async () => {
    const sent: unknown[] = [];
    setFetch(async (_input, init) => {
      sent.push(JSON.parse(String(init?.body)));
      return json(202, { prompt: { promptId: "prm_1" }, position: 0 });
    });
    const box = mount("ses_a");
    type(box, "run the tests");
    await settle();
    root!.querySelector<HTMLButtonElement>('button[aria-label="Send"]')!.click();
    await settle();
    expect(sent).toHaveLength(1);
    expect(box.value).toBe("");
    unmount();
    expect(mount("ses_a").value).toBe("");
  });

  it("is dropped at sign-out", async () => {
    type(mount("ses_a"), "private words");
    await settle();
    unmount();
    app.set({ auth: "signed_out" });
    expect(mount("ses_a").value).toBe("");
  });
});
