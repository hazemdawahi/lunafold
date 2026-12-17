// @vitest-environment happy-dom
import { render } from "preact";
import { act } from "preact/test-utils";
import { afterEach, describe, expect, it } from "vitest";
import { Sheet } from "../src/ui/kit.tsx";

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
});

const afterEffects = () => new Promise<void>((resolve) => setTimeout(resolve, 100));

describe("Sheet", () => {
  it("has the focus as it opens, then leaves it in a field typed into at once and through re-renders; Escape calls the latest onClose", async () => {
    root = document.createElement("div");
    document.body.appendChild(root);
    const closed: string[] = [];
    // Screens pass a new onClose on every render (FileViewer re-renders on each status update).
    const sheet = (label: string) => (
      <Sheet title="Rename or move" onClose={() => closed.push(label)}>
        <input aria-label="Folder" />
      </Sheet>
    );
    render(sheet("first"), root);
    expect(document.activeElement).toBe(root.querySelector('[role="dialog"]'));
    // A field filled as soon as the sheet shows (as Playwright's fill does) keeps the focus once the effects ran.
    const field = root.querySelector("input")!;
    field.focus();
    await afterEffects();
    expect(document.activeElement).toBe(field);
    await act(() => render(sheet("second"), root!));
    await afterEffects();
    expect(document.activeElement).toBe(field);
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    expect(closed).toEqual(["second"]);
  });
});
