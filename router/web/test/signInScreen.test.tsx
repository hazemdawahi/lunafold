// @vitest-environment happy-dom
import { describe, expect, it } from "vitest";
import { app } from "../src/state/app.ts";
import { SignInScreen } from "../src/ui/auth/SignInScreen.tsx";
import { render } from "./helpers/render.ts";

// The page for a browser without a passkey (src/ui/auth/SignInScreen.tsx; contracts/auth.md §3, §13.1). A computer with
// Lunafold opens the page for one, and a new phone gets a link from a device that is signed in. This page is the only place
// where they can read that.

describe("the sign-in page", () => {
  function says(ourSessions: boolean): string {
    app.set({ ourSessions });
    const el = document.createElement("div");
    render(<SignInScreen offline={false} />, el);
    const said = el.textContent ?? "";
    render(null, el);
    return said;
  }

  it("names the way in for a browser on a computer, and the one for a phone, on both sides", () => {
    for (const ourSessions of [true, false]) {
      const said = says(ourSessions);
      expect(said).toContain("No passkey in this browser? Type lunafold open --new on a computer with Lunafold.");
      expect(said).toContain("Signed in on another device? Open Settings, Passkeys there, and choose Get a setup link.");
      expect(said).not.toContain("npx lunafold");
    }
  });
});
