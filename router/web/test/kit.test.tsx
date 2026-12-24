// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import { app, toast } from "../src/state/app.ts";
import { choose, confirm, DialogHost } from "../src/ui/dialogs.tsx";
import { ActionButton, Button, buttonClass, Checkbox, Field, Input, Modal, Select, Textarea, Toasts, useModalClose } from "../src/ui/kit.tsx";
import { render } from "./helpers/render.ts";

// The shared parts (src/ui/kit.tsx): sheets and dialogs on shadcn/ui's Dialog and AlertDialog, toasts, buttons, fields.
// They render next to the app's root, under <body>, as the browser shows them over the page.

let root: HTMLElement | null = null;
afterEach(async () => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ toasts: [] });
  // A closed dialog gives the focus back a moment later; let that pass before the next test.
  await later(20);
});

function mount(): HTMLElement {
  root = document.createElement("div");
  document.body.appendChild(root);
  return root;
}

const later = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));
const afterEffects = () => later(100);
const dialog = (role = "dialog") => document.querySelector<HTMLElement>(`[role="${role}"]`);
const buttons = (within: Element | null) => [...(within?.querySelectorAll("button") ?? [])];
const press = (target: Element, key: string, shiftKey = false) => target.dispatchEvent(new KeyboardEvent("keydown", { key, shiftKey, bubbles: true, cancelable: true }));
/** Escape as the browser sends it: to the page, and something on the way may take it. */
const escape = () => document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", cancelable: true }));

// A screen's sheet is a Modal (the old look's Sheet, which wrapped old content in it, went with the last old screen).
describe("Modal, as a screen's sheet", () => {
  it("has the focus as it opens, then leaves it in a field typed into at once and through re-renders; Escape calls the latest onClose", async () => {
    const el = mount();
    const closed: string[] = [];
    // Screens pass a new onClose on every render (FileViewer re-renders on each status update).
    const sheet = (label: string) => (
      <Modal title="Rename or move" onClose={() => closed.push(label)}>
        <input aria-label="Folder" />
      </Modal>
    );
    render(sheet("first"), el);
    expect(dialog()).not.toBeNull();
    expect(document.activeElement).toBe(dialog());
    // A field filled as soon as the sheet shows (as Playwright's fill does) keeps the focus once the effects ran.
    const field = dialog()!.querySelector("input")!;
    field.focus();
    await afterEffects();
    expect(document.activeElement).toBe(field);
    render(sheet("second"), el);
    await afterEffects();
    expect(document.activeElement).toBe(field);
    escape();
    expect(closed).toEqual(["second"]);
  });

  it("stays while it is busy, whatever asks it to close, and closes again when it is done", async () => {
    const el = mount();
    let closed = 0;
    const sheet = (busy: boolean) => (
      <Modal title="Server size" busy={busy} onClose={() => closed++}>
        <input aria-label="Size" />
      </Modal>
    );
    render(sheet(true), el);
    await afterEffects();
    const close = buttons(dialog()).find((b) => b.getAttribute("aria-label") === "Close")!;
    expect([dialog()!.getAttribute("aria-busy"), close.getAttribute("aria-disabled"), close.disabled]).toEqual(["true", "true", false]);
    escape();
    close.click();
    expect(closed).toBe(0);
    expect(dialog()).not.toBeNull();
    render(sheet(false), el);
    expect(dialog()!.getAttribute("aria-busy")).toBeNull();
    escape();
    expect(closed).toBe(1);
  });

  it("closes from the inside with useModalClose, also while it is busy: its action is done", async () => {
    const el = mount();
    let closed = 0;
    function Done() {
      const close = useModalClose();
      return <button onClick={close}>Done</button>;
    }
    render(
      <Modal title="Model" busy onClose={() => closed++}>
        <Done />
      </Modal>,
      el,
    );
    await afterEffects();
    buttons(dialog()).find((b) => b.textContent === "Done")!.click();
    expect(closed).toBe(1);
  });

  it("is a dialog named by its title, outside the screen that asked for it", () => {
    const el = mount();
    render(
      <div data-slot="files-screen">
        <Modal title="New folder" onClose={() => undefined}>
          <button>Create</button>
        </Modal>
      </div>,
      el,
    );
    const d = dialog()!;
    expect(d.getAttribute("aria-label")).toBe("New folder");
    expect(document.getElementById(d.getAttribute("aria-labelledby")!)!.textContent).toBe("New folder");
    // The dialog stands next to the app, as the browser shows it over the page.
    expect(el.contains(d)).toBe(false);
  });
});

describe("Modal", () => {
  function Screen({ open, onClose }: { open: boolean; onClose: () => void }) {
    return (
      <>
        <button id="opener">Rename</button>
        {open ? (
          <Modal title="Rename device" description="Shown in the device list." onClose={onClose}>
            <input aria-label="Name" />
            <button>Save</button>
          </Modal>
        ) : null}
      </>
    );
  }

  it("keeps the focus inside: Tab goes round its controls, and a focus that leaves comes back", async () => {
    const el = mount();
    render(<Screen open={false} onClose={() => undefined} />, el);
    const opener = el.querySelector<HTMLButtonElement>("#opener")!;
    opener.focus();
    render(<Screen open onClose={() => undefined} />, el);
    await afterEffects();
    const d = dialog()!;
    expect(document.activeElement).toBe(d);
    // The title and the line under it name and describe the dialog.
    expect(document.getElementById(d.getAttribute("aria-labelledby")!)!.textContent).toBe("Rename device");
    expect(document.getElementById(d.getAttribute("aria-describedby")!)!.textContent).toBe("Shown in the device list.");
    const [save, close] = buttons(d) as [HTMLButtonElement, HTMLButtonElement];
    const name = d.querySelector("input")!;
    expect(close.getAttribute("aria-label")).toBe("Close");
    // From the last control Tab goes to the first, and Shift+Tab from the first to the last.
    close.focus();
    press(close, "Tab");
    expect(document.activeElement).toBe(name);
    press(name, "Tab", true);
    expect(document.activeElement).toBe(close);
    // The page behind is out of reach: a focus moved there comes back into the dialog.
    save.focus();
    opener.focus();
    expect(document.activeElement).toBe(save);
    // And it is hidden from a screen reader while the dialog is open.
    expect(opener.closest('[aria-hidden="true"]')).not.toBeNull();
  });

  it("closes on Escape and on its Close button, and gives the focus back to what opened it", async () => {
    const el = mount();
    let closes = 0;
    render(<Screen open={false} onClose={() => undefined} />, el);
    const opener = el.querySelector<HTMLButtonElement>("#opener")!;
    opener.focus();
    render(<Screen open onClose={() => closes++} />, el);
    await afterEffects();
    escape();
    expect(closes).toBe(1);
    buttons(dialog()).find((b) => b.getAttribute("aria-label") === "Close")!.click();
    expect(closes).toBe(2);
    // The screen takes the dialog away; the button that opened it has the focus again.
    dialog()!.querySelector("input")!.focus();
    render(<Screen open={false} onClose={() => undefined} />, el);
    await afterEffects();
    expect(dialog()).toBeNull();
    expect(document.activeElement).toBe(opener);
    expect(opener.closest('[aria-hidden="true"]')).toBeNull();
  });
});

describe("confirm and choose", () => {
  it("ask in an alert dialog that starts on Cancel, stays open on a click beside it, and answers no on Escape", async () => {
    const el = mount();
    render(<DialogHost />, el);
    const answer = confirm("Delete this file?", "It stays in history and in Recently deleted.", "Delete", true);
    await afterEffects();
    expect(dialog()).toBeNull();
    const d = dialog("alertdialog")!;
    expect(d.getAttribute("aria-label")).toBe("Delete this file?");
    expect(document.getElementById(d.getAttribute("aria-describedby")!)!.textContent).toBe("It stays in history and in Recently deleted.");
    expect(buttons(d).map((b) => b.textContent)).toEqual(["Delete", "Cancel"]);
    expect(document.activeElement?.textContent).toBe("Cancel");
    // A click beside it is not an answer.
    for (const type of ["pointerdown", "pointerup", "click"]) document.body.dispatchEvent(new MouseEvent(type, { bubbles: true }));
    await afterEffects();
    expect(dialog("alertdialog")).not.toBeNull();
    escape();
    expect(await answer).toBe(false);
    await afterEffects();
    expect(dialog("alertdialog")).toBeNull();
  });

  it("answer with the choice that was clicked", async () => {
    const el = mount();
    render(<DialogHost />, el);
    const answer = choose("This file changed", <p>notes.md was changed on another device.</p>, [
      { id: "keep_both", label: "Keep both", kind: "primary" },
      { id: "overwrite", label: "Replace theirs with mine", kind: "danger" },
      { id: "skip", label: "Keep theirs" },
    ]);
    await afterEffects();
    const d = dialog("alertdialog")!;
    expect(buttons(d).map((b) => b.textContent)).toEqual(["Keep both", "Replace theirs with mine", "Keep theirs", "Cancel"]);
    buttons(d)[1]!.click();
    expect(await answer).toBe("overwrite");
    await afterEffects();
    expect(dialog("alertdialog")).toBeNull();
  });
});

describe("Toasts", () => {
  const line = (role: string) => [...document.querySelectorAll(`[role="${role}"]`)].filter((n) => n.getAttribute("data-slot") === "toast");
  const shown = () => ({ status: line("status").map((n) => n.textContent), alert: line("alert").map((n) => n.textContent) });
  const expected = { status: ["Settings saved."], alert: ["The laptop that has this session is offline."] };
  async function until(what: string, done: () => boolean): Promise<void> {
    for (let i = 0; i < 150 && !done(); i++) await later(20);
    expect(done(), what).toBe(true);
  }

  it("shows each toast inside a live region: an error as an alert, anything else as a status; a toast that left the list goes", async () => {
    const el = mount();
    render(<Toasts />, el);
    toast("Settings saved.", "success", 60_000);
    toast("The laptop that has this session is offline.", "error", 60_000);
    // At once in the plain list, while sonner is still on its way.
    await later(0);
    expect(shown()).toEqual(expected);
    // A screen reader hears what is added to a polite live region.
    for (const n of [...line("status"), ...line("alert")]) expect(n.closest('[aria-live="polite"]')).not.toBeNull();
    // Then in sonner's list, each toast once.
    await until("sonner's list", () => document.querySelector("[data-sonner-toaster]") !== null && line("status").length + line("alert").length === 2);
    expect(shown()).toEqual(expected);
    expect(document.querySelector('[data-slot="toasts"]')).toBeNull();
    for (const n of [...line("status"), ...line("alert")]) expect(n.closest('section[aria-live="polite"] [data-sonner-toast]')).not.toBeNull();
    app.set({ toasts: [] });
    await until("no toast left", () => line("status").length + line("alert").length === 0);
  });
});

describe("buttons and fields", () => {
  it("a button takes the app's size and a kind; class names of its own stay as they are", () => {
    const el = mount();
    render(
      <>
        <Button>Save</Button>
        <Button variant="danger" size="sm">
          Delete
        </Button>
        <ActionButton onClick={() => undefined} variant="outline" block>
          Retry
        </ActionButton>
        <ActionButton onClick={() => undefined} className="btn primary block">
          Start session
        </ActionButton>
        <ActionButton onClick={() => undefined}>Refresh</ActionButton>
      </>,
      el,
    );
    const [save, del, retry, start, refresh] = buttons(el).map((b) => b.className.split(" "));
    expect(save).toEqual(expect.arrayContaining(["bg-primary", "text-primary-foreground", "min-h-12", "md:min-h-11", "rounded-full"]));
    expect(del).toEqual(expect.arrayContaining(["border", "text-destructive", "h-8"]));
    expect(del).not.toContain("min-h-12");
    expect(retry).toEqual(expect.arrayContaining(["border", "min-h-12", "w-full"]));
    expect(start).toEqual(["btn", "primary", "block"]);
    // With neither a look nor class names it is the app's main button (the old look's "btn" went with styles.css).
    expect(refresh).toEqual(expect.arrayContaining(["bg-primary", "text-primary-foreground", "min-h-12", "md:min-h-11", "rounded-full"]));
    expect(buttonClass({ variant: "outline", size: "sm" }).split(" ")).toEqual(expect.arrayContaining(["border", "h-8"]));
  });

  it("a busy button is not disabled, so it keeps the focus; it takes no second click until its action is done", async () => {
    const el = mount();
    let runs = 0;
    let finish!: () => void;
    const action = () => {
      runs++;
      return new Promise<void>((resolve) => (finish = resolve));
    };
    let saves = 0;
    const form = (busy: boolean) => (
      <>
        <ActionButton onClick={action} className="btn primary">
          Refresh
        </ActionButton>
        <Button busy={busy} onClick={() => saves++}>
          Save
        </Button>
      </>
    );
    render(form(false), el);
    const [refresh, save] = buttons(el) as [HTMLButtonElement, HTMLButtonElement];
    refresh.focus();
    refresh.click();
    await later(0);
    expect(runs).toBe(1);
    expect([refresh.getAttribute("aria-busy"), refresh.getAttribute("aria-disabled"), refresh.disabled]).toEqual(["true", "true", false]);
    expect(document.activeElement).toBe(refresh);
    refresh.click();
    await later(0);
    expect(runs).toBe(1);
    finish();
    await later(0);
    expect([refresh.getAttribute("aria-busy"), refresh.getAttribute("aria-disabled"), refresh.disabled]).toEqual(["false", null, false]);
    refresh.click();
    await later(0);
    expect(runs).toBe(2);
    finish();
    // Button with `busy`: the same, for a screen that keeps the state itself.
    save.click();
    expect(saves).toBe(1);
    render(form(true), el);
    expect([save.getAttribute("aria-busy"), save.getAttribute("aria-disabled"), save.disabled]).toEqual(["true", "true", false]);
    save.click();
    expect(saves).toBe(1);
  });

  it("a field ties its label and its hint to the control; an error takes the hint's place and marks the control invalid", () => {
    const el = mount();
    const form = (error?: string) => (
      <>
        <Field label="Passkey name" hint="Shown in your passkey list." error={error}>
          <Input defaultValue="iPhone" />
        </Field>
        <Field label="Space">
          <Select defaultValue="b">
            <option value="a">Projects</option>
            <option value="b">Notes</option>
          </Select>
        </Field>
        <Field label="First prompt">
          <Textarea defaultValue="Run the tests" />
        </Field>
        <Checkbox defaultChecked>Read only</Checkbox>
      </>
    );
    render(form(), el);
    const input = el.querySelector<HTMLInputElement>('input:not([type="checkbox"])')!;
    const select = el.querySelector("select")!;
    const textarea = el.querySelector("textarea")!;
    const box = el.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
    const labels = [...el.querySelectorAll("label")];
    expect(labels.map((l) => l.textContent)).toEqual(["Passkey name", "Space", "First prompt", "Read only"]);
    expect(labels[0]!.htmlFor).toBe(input.id);
    expect(labels[1]!.htmlFor).toBe(select.id);
    expect(labels[2]!.htmlFor).toBe(textarea.id);
    expect(new Set([input.id, select.id, textarea.id]).size).toBe(3);
    // A ticked option is the browser's own checkbox inside its label.
    expect(labels[3]!.contains(box)).toBe(true);
    expect(box.checked).toBe(true);
    expect(document.getElementById(input.getAttribute("aria-describedby")!)!.textContent).toBe("Shown in your passkey list.");
    expect(input.getAttribute("aria-invalid")).toBeNull();
    expect(select.getAttribute("aria-describedby")).toBeNull();
    expect(select.value).toBe("b");
    render(form("A name is needed."), el);
    expect(document.getElementById(input.getAttribute("aria-describedby")!)!.textContent).toBe("A name is needed.");
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(el.textContent).not.toContain("Shown in your passkey list.");
  });
});
