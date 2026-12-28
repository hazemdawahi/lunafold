// @vitest-environment happy-dom
import { describe, expect, it } from "vitest";
import { app } from "../src/state/app.ts";
import { SignInScreen } from "../src/ui/auth/SignInScreen.tsx";
import { render } from "./helpers/render.ts";

// The page for a device without a passkey (src/ui/auth/SignInScreen.tsx; contracts/auth.md §2, §3). `npx lunafold init`
// shows a code only until one device has used it. After that the way in is a link from a device that is signed in, and
// this page is the only place where a new phone can read that.

describe("the sign-in page", () => {
  function says(ourSessions: boolean): string {
    app.set({ ourSessions });
    const el = document.createElement("div");
    render(<SignInScreen offline={false} />, el);
    const said = el.textContent ?? "";
    render(null, el);
    return said;
  }

  it("names the way in for a new hub, and the one for a phone that comes later", () => {
    const said = says(true);
    expect(said).toContain("Run npx lunafold init on your computer and scan the code it shows.");
    expect(said).toContain("Signed in on another device? Open Settings, Passkeys there, and choose Get a setup link.");
  });

  it("promises no code without sessions of our own: there setup opens its page on the computer itself", () => {
    const said = says(false);
    expect(said).toContain("Run npx lunafold init on your computer and follow what it says.");
    expect(said).toContain("Signed in on another device? Open Settings, Passkeys there, and choose Get a setup link.");
  });
});
