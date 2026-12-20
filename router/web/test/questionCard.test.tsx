// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import type { ElicitationRequestedData, ElicitationResolvedData } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app } from "../src/state/app.ts";
import { ElicitationCard } from "../src/ui/sessions/ElicitationCard.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { render, typeInto } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The question card (stream.md §10): a form made from the agent's schema, drawn with the app's fields. A problem is
// said at its field; nothing is sent until the form holds; an answered question is a line of history.

const SID = "5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73";
const RID = "eli_01m9zm4k083khznb8rysdtkv9m";

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ toasts: [] });
});

function question(properties: Record<string, unknown>, required: string[] = []): ElicitationRequestedData {
  return { requestId: RID, message: "Where should it go?", requestedSchema: { type: "object", properties, required }, toolCallId: null } as unknown as ElicitationRequestedData;
}

function show(requested: ElicitationRequestedData, resolved: ElicitationResolvedData | null = null): HTMLElement {
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<ElicitationCard sessionId={SID} requested={requested} resolved={resolved} />, root);
  return root.querySelector('section[aria-label="Question from the agent"]')!;
}

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

/** The control a label names, as a screen reader finds it. */
function field<T extends HTMLElement = HTMLInputElement>(card: Element, name: string): T {
  const label = [...card.querySelectorAll("label[for]")].find((l) => l.textContent?.startsWith(name)) as HTMLLabelElement | undefined;
  expect(label, `label ${name}`).toBeDefined();
  return document.getElementById(label!.htmlFor) as T;
}
/** What describes a control: its hint, or its problem. */
const described = (el: Element) => document.getElementById(el.getAttribute("aria-describedby") ?? "")?.textContent ?? null;
const button = (card: Element, text: string) => [...card.querySelectorAll("button")].find((b) => b.textContent?.trim() === text)!;
const choose = (select: HTMLSelectElement, value: string) => {
  select.value = value;
  select.dispatchEvent(new Event("change", { bubbles: true }));
};

const FORM = question(
  {
    branch: { type: "string", title: "Branch", enum: ["main", "release/0.1"], enumNames: ["Main", "Release 0.1"], description: "The branch to push." },
    tag: { type: "string", title: "Tag", minLength: 2 },
    count: { type: "integer", title: "How many", minimum: 1 },
    notify: { type: "boolean", title: "Notify the team", default: true, description: "Sends one message." },
    targets: { type: "array", title: "Targets", items: { enum: ["web", "cli"] }, description: "Pick what to build." },
  },
  ["branch", "targets"],
);

describe("ElicitationCard", () => {
  it("draws the agent's schema with the app's fields, outside the old screens' wrapper", () => {
    const card = show(FORM);
    expect(card.closest(".lf-legacy")).toBeNull();
    expect(card.querySelector(".lf-legacy, .btn, .field, .check, .input-card")).toBeNull();
    expect(card.textContent).toContain("Claude asks");
    expect(card.textContent).toContain("Where should it go?");
    // A choice: the browser's own select, required in a word, with the agent's description as its hint.
    const branch = field<HTMLSelectElement>(card, "Branch");
    expect(branch.tagName).toBe("SELECT");
    expect(card.querySelector(`label[for="${branch.id}"]`)!.textContent).toBe("Branch (required)");
    expect(branch.getAttribute("aria-required")).toBe("true");
    expect([...branch.options].map((o) => [o.value, o.textContent])).toEqual([
      ["", "Choose…"],
      ["main", "Main"],
      ["release/0.1", "Release 0.1"],
    ]);
    expect(described(branch)).toBe("The branch to push.");
    // Text and numbers: one line each; a number brings up the phone's digits.
    const tag = field(card, "Tag");
    expect([tag.type, tag.getAttribute("aria-required"), tag.getAttribute("inputmode")]).toEqual(["text", null, null]);
    expect(field(card, "How many").getAttribute("inputmode")).toBe("numeric");
    // Yes or no: a ticked box that starts at the agent's default.
    const notify = [...card.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].find((c) => c.closest("label")?.textContent?.startsWith("Notify the team"))!;
    expect(notify.checked).toBe(true);
    expect(notify.closest("label")!.textContent).toBe("Notify the teamSends one message.");
    // Several of a set: one group with its name, its boxes and its hint.
    const group = card.querySelector("fieldset")!;
    expect(group.querySelector("legend")!.textContent).toBe("Targets (required)");
    expect([...group.querySelectorAll("label")].map((l) => l.textContent)).toEqual(["web", "cli"]);
    expect(described(group)).toBe("Pick what to build.");
    expect([...card.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["Submit", "Decline", "Cancel"]);
  });

  it("says each problem at its field, puts the focus on the first one and sends nothing", async () => {
    const sent: unknown[] = [];
    setFetch(async (_input, init) => {
      sent.push(init?.body);
      return json(200, { resolved: true });
    });
    const card = show(FORM);
    typeInto(field(card, "Tag"), "v");
    typeInto(field(card, "How many"), "0");
    await settle();
    button(card, "Submit").click();
    await settle();
    expect([...card.querySelectorAll('[role="alert"]')].map((a) => a.textContent)).toEqual(["Required", "At least 2 characters", "At least 1", "Choose at least one"]);
    const branch = field<HTMLSelectElement>(card, "Branch");
    expect(branch.getAttribute("aria-invalid")).toBe("true");
    expect(described(branch)).toBe("Required");
    expect(described(field(card, "Tag"))).toBe("At least 2 characters");
    expect(described(card.querySelector("fieldset")!)).toBe("Choose at least one");
    expect(document.activeElement).toBe(branch);
    expect(sent).toEqual([]);
    // Once the form holds, the problems go and the typed values are sent in the schema's types.
    choose(branch, "release/0.1");
    typeInto(field(card, "Tag"), "v0.1.0");
    typeInto(field(card, "How many"), "3");
    card.querySelectorAll<HTMLInputElement>('fieldset input[type="checkbox"]')[1]!.click();
    await settle();
    button(card, "Submit").click();
    await settle();
    expect(card.querySelectorAll('[role="alert"]')).toHaveLength(0);
    expect(sent.map((b) => JSON.parse(String(b)))).toEqual([{ response: { action: "accept", content: { branch: "release/0.1", tag: "v0.1.0", count: 3, notify: true, targets: ["cli"] } } }]);
  });

  it("shows a value the router refuses at its field", async () => {
    setFetch(async () => apiError(422, "invalid_request", { details: { field: "tag" } }));
    const card = show(question({ tag: { type: "string", title: "Tag" } }));
    typeInto(field(card, "Tag"), "v1");
    await settle();
    button(card, "Submit").click();
    await settle();
    expect(described(field(card, "Tag"))).toBe("The agent did not accept this value");
    expect(field(card, "Tag").getAttribute("aria-invalid")).toBe("true");
  });

  it("warns before a password, token or key is typed, and hides what is typed", () => {
    const card = show(question({ apiKey: { type: "string", title: "API key" }, name: { type: "string", title: "Name" } }));
    const warning = card.querySelector('[data-slot="notice"][role="alert"]')!;
    expect(warning.textContent).toBe("This form asks for a password, token or key. The agent will see what you type. Answer only if you expected this.");
    expect(field(card, "API key").type).toBe("password");
    expect(field(card, "Name").type).toBe("text");
  });

  it("can only be declined when it has a field it cannot draw", () => {
    const card = show(question({ where: { type: "object", title: "Where" }, name: { type: "string", title: "Name" } }));
    expect(card.textContent).toContain("Some fields cannot be shown here; you can decline.");
    expect(button(card, "Submit").disabled).toBe(true);
    expect(button(card, "Decline").disabled).toBe(false);
  });

  it("is a line of history once it is answered: who answered, and no form", () => {
    const resolved = (action: string, by: string) => ({ requestId: RID, response: { action }, by, principal: null }) as unknown as ElicitationResolvedData;
    let card = show(FORM, resolved("accept", "viewer"));
    expect(card.textContent).toBe("QuestionWhere should it go?Answered");
    expect(card.querySelector("form, input, select, button")).toBeNull();
    render(null, root!);
    root!.remove();
    card = show(FORM, resolved("decline", "terminal"));
    expect(card.textContent).toBe("QuestionWhere should it go?Declined in the terminal");
    render(null, root!);
    root!.remove();
    card = show(FORM, resolved("cancel", "router"));
    expect(card.textContent).toBe("QuestionWhere should it go?Cancelled by Lunafold");
  });
});
