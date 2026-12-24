// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import running from "../../../contracts/examples/files-api/MachineStatus.json";
import notConfigured from "../../../contracts/examples/files-api/MachineStatus.not-configured.json";
import type { MachineStatus } from "../src/contract.ts";
import { MachineCard } from "../src/ui/status/MachineCard.tsx";
import { render } from "./helpers/render.ts";

// The status screen's machine card (files-api.md §13): a machine the router counts as not set up gets a hint that names
// the laptop command that fixes it (`lunafold setup --recover`: a plain re-run of setup leaves a machine it set up
// alone), or none when setup cannot add a machine.

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
});

function card(m: MachineStatus): HTMLElement {
  if (root) render(null, root);
  root?.remove();
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<MachineCard m={m} />, root);
  return root;
}

describe("machine card", () => {
  it("sends the owner of a machine without a device to `lunafold setup --recover`, and says what recovery costs", () => {
    const cost = "every earlier device token, web session and app password then stops working.";
    const fly = card({ ...(notConfigured as MachineStatus), provider: "fly" });
    expect(fly.querySelector("code")?.textContent).toBe("lunafold setup --recover");
    expect(fly.textContent).toContain("Not set up");
    expect(fly.textContent).toContain(
      `The machine has no device token, so it cannot connect. Run lunafold setup --recover on your laptop to give it one; ${cost}`,
    );
    const own = card({ ...(notConfigured as MachineStatus), provider: "own" });
    expect(own.querySelector("code")?.textContent).toBe("lunafold setup --recover");
    expect(own.textContent).toContain(
      "Your Linux machine has not enrolled. Run the command setup printed on it. Once its code is used or expired, run " +
        `lunafold setup --recover on your laptop for a new one; ${cost}`,
    );
  });

  it("tells a deployment set up without a cloud machine that it has none, and names no command", () => {
    const el = card(notConfigured as MachineStatus);
    expect(el.textContent).toContain("This deployment has no cloud machine. While your laptop sleeps, its sessions wait.");
    expect(el.querySelector("code")).toBeNull();
  });

  it("shows the controls instead of a hint for a running machine", () => {
    const el = card(running as MachineStatus);
    expect(el.textContent).not.toContain("lunafold");
    expect([...el.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["Stop", "Change size"]);
  });
});
