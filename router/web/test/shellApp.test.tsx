// @vitest-environment happy-dom
import { flushSync } from "react-dom";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { requestStepUp, StepUpCancelled, stepUpState } from "../src/auth/stepUp.ts";
import { app, toast } from "../src/state/app.ts";
import { useStore } from "../src/state/store.ts";
import { App } from "../src/ui/App.tsx";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The page (src/ui/App.tsx) is made of parts that each keep their own errors: the screen that signs in or the app,
// the toasts, the dialogs and the passkey sheet. An error thrown while one renders must leave the others standing.
// The parts are stand-ins that can be made to throw; what is tested is the page around them.

const broken = { page: false, dialogs: false, stepUp: false };

vi.mock("../src/ui/auth/SignInScreen.tsx", () => ({
  SignInScreen: () => {
    if (broken.page) throw new Error("a sign-in screen that cannot render");
    return <main data-slot="sign-in">sign in</main>;
  },
}));
vi.mock("../src/ui/auth/SetupScreen.tsx", () => ({ SetupScreen: () => <main>setup</main> }));
vi.mock("../src/ui/auth/ApproveScreen.tsx", () => ({ ApproveScreen: () => <main>approve</main> }));
vi.mock("../src/ui/auth/Splash.tsx", () => ({ Splash: () => <div data-slot="splash">starting</div> }));
vi.mock("../src/ui/shell/AppShell.tsx", () => ({ AppShell: () => <div data-slot="app-shell">the app</div> }));
vi.mock("../src/ui/dialogs.tsx", () => ({
  DialogHost: () => {
    if (broken.dialogs) throw new Error("a dialog that cannot render");
    return <div data-slot="dialogs">dialogs</div>;
  },
}));
vi.mock("../src/ui/auth/StepUpSheet.tsx", () => ({
  StepUpSheet: () => {
    const request = useStore(stepUpState, (s) => s.request);
    if (!request) return null;
    if (broken.stepUp) throw new Error("a passkey sheet that cannot render");
    return <div role="dialog">{request.reason}</div>;
  },
}));
vi.mock("../src/ui/kit.tsx", async (original) => ({
  ...(await original<typeof import("../src/ui/kit.tsx")>()),
  Toasts: () => {
    const toasts = useStore(app, (s) => s.toasts);
    if (toasts.some((t) => t.text === "a toast that cannot render")) throw new Error("a toast that cannot render");
    return (
      <div data-slot="toasts">
        {toasts.map((t) => (
          <p key={t.id}>{t.text}</p>
        ))}
      </div>
    );
  },
}));

let root: HTMLElement | null = null;

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

/** The page, once the part that signs in has arrived (it is a download of its own). */
async function mount(): Promise<HTMLElement> {
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<App setup={null} />, root);
  await settle();
  return root;
}

const texts = (el: HTMLElement, selector: string) => [...el.querySelectorAll(selector)].map((n) => n.textContent);

// The first download of a part takes as long as the computer is busy: it is there before a test counts on it.
beforeAll(async () => {
  await Promise.all([import("../src/ui/shell/parts/auth.ts"), import("../src/ui/shell/parts/ours.ts"), import("../src/ui/shell/parts/sidebar.ts")]);
});

beforeEach(() => {
  // React reports each caught error on the console.
  vi.spyOn(console, "error").mockImplementation(() => undefined);
  Object.assign(broken, { page: false, dialogs: false, stepUp: false });
  app.set({ auth: "signed_out", toasts: [] });
});

afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  stepUpState.set({ request: null });
  app.set({ auth: "unknown", toasts: [] });
  vi.restoreAllMocks();
});

describe("App", () => {
  it("keeps a sign-in screen that cannot render to itself: the page says so, the toasts work, and signing in shows the app", async () => {
    broken.page = true;
    const el = await mount();
    expect(el.querySelector('[data-slot="page-error"]')!.textContent).toContain("This page failed to show.");
    expect(texts(el, '[data-slot="page-error"] button')).toEqual(["Reload"]);
    expect(el.querySelector('[data-slot="dialogs"]')).not.toBeNull();
    toast("still told");
    await settle();
    expect(texts(el, '[data-slot="toasts"] p')).toEqual(["still told"]);
    // Another sign-in state is another page: it gets a fresh start.
    app.set({ auth: "signed_in" });
    await settle();
    expect(el.querySelector('[data-slot="page-error"]')).toBeNull();
    expect(el.querySelector('[data-slot="app-shell"]')!.textContent).toBe("the app");
  });

  it("keeps a dialog that cannot render to itself: a notice with a retry, and the page and the toasts work", async () => {
    broken.dialogs = true;
    const el = await mount();
    expect(el.querySelector('[data-slot="sign-in"]')!.textContent).toBe("sign in");
    expect(el.querySelector('[data-slot="part-error"]')!.textContent).toContain("A dialog failed to show.");
    expect(texts(el, '[data-slot="part-error"] button')).toEqual(["Try again", "Reload"]);
    toast("still told");
    await settle();
    expect(texts(el, '[data-slot="toasts"] p')).toEqual(["still told"]);
    broken.dialogs = false;
    flushSync(() => el.querySelector<HTMLButtonElement>('[data-slot="part-error"] button')!.click());
    expect(el.querySelector('[data-slot="part-error"]')).toBeNull();
    expect(el.querySelector('[data-slot="dialogs"]')).not.toBeNull();
  });

  it("drops a toast that cannot render and shows the toasts again when the list changes", async () => {
    const el = await mount();
    toast("a toast that cannot render");
    await settle();
    expect(el.querySelector('[data-slot="toasts"]')).toBeNull();
    expect(el.querySelector('[data-slot="sign-in"]')).not.toBeNull();
    expect(el.querySelector('[data-slot="dialogs"]')).not.toBeNull();
    // The toast leaves the list (its time is up) and another comes.
    app.set({ toasts: [] });
    toast("told again");
    await settle();
    expect(texts(el, '[data-slot="toasts"] p')).toEqual(["told again"]);
  });

  it("cancels the request of a passkey sheet that cannot render, says so, and shows the next request", async () => {
    const el = await mount();
    broken.stepUp = true;
    const asked = requestStepUp("Delete a device");
    const outcome = asked.then(
      () => "confirmed",
      (e: unknown) => e,
    );
    await settle();
    // The action that asked ends as if the owner had cancelled, instead of waiting for a sheet nobody sees.
    expect(await outcome).toBeInstanceOf(StepUpCancelled);
    expect(stepUpState.get().request).toBeNull();
    expect(texts(el, '[data-slot="toasts"] p')).toEqual(["The unlock could not be shown. Try again."]);
    expect(el.querySelector('[data-slot="sign-in"]')).not.toBeNull();
    broken.stepUp = false;
    void requestStepUp("Delete a device").catch(() => undefined);
    await settle();
    expect(el.querySelector('[role="dialog"]')!.textContent).toBe("Delete a device");
  });
});
