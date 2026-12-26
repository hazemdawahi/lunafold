// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import type { ElicitationRequestedData, ElicitationResolvedData } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app } from "../src/state/app.ts";
import { Here } from "../src/ui/sessions/context.ts";
import { ElicitationCard } from "../src/ui/sessions/ElicitationCard.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { session } from "./helpers/hub.ts";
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
  render(
    <Here.Provider value={{ sessionId: SID, session: session(), machines: [] }}>
      <ElicitationCard requested={requested} resolved={resolved} />
    </Here.Provider>,
    root,
  );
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

  it("is a line of history once it is answered: what, who answered, and no form", () => {
    const resolved = (action: string, by: string, content?: Record<string, unknown>) => ({ requestId: RID, response: { action, ...(content ? { content } : {}) }, by, principal: null }) as unknown as ElicitationResolvedData;
    const again = (...args: Parameters<typeof show>) => {
      render(null, root!);
      root!.remove();
      return show(...args);
    };
    let card = show(FORM, resolved("accept", "viewer"));
    expect(card.textContent).toBe("Claude asked: Where should it go?Answered");
    expect(card.querySelector("form, input, select, button")).toBeNull();
    // By the names of the form, where the record has them.
    card = again(FORM, resolved("accept", "viewer", { branch: "release/0.1", tag: "v0.1.0", count: 3, notify: true, targets: ["cli"] }));
    expect(card.textContent).toBe("Claude asked: Where should it go?Answered: Release 0.1, v0.1.0, 3, Notify the team, cli");
    card = again(FORM, resolved("decline", "terminal"));
    expect(card.textContent).toBe("Claude asked: Where should it go?Declined in the terminal");
    card = again(FORM, resolved("cancel", "router"));
    expect(card.textContent).toBe("Claude asked: Where should it go?Cancelled by Lunafold");
    // What a form asked for in secret is never on the page again.
    card = again(question({ apiKey: { type: "string", title: "API key" } }), resolved("accept", "viewer", { apiKey: "sk-secret" }));
    expect(card.textContent).toBe("Claude asked: Where should it go?Answered");
  });

  it("has a question that a few buttons answer whole as buttons, as on Home, and still Decline and Cancel", async () => {
    const sent: unknown[] = [];
    setFetch(async (_input, init) => {
      sent.push(JSON.parse(String(init?.body)));
      return json(200, { resolved: true });
    });
    const card = show(question({ library: { type: "string", title: "Library", enum: ["Recharts", "Chart.js"] } }));
    expect([...card.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["Recharts", "Chart.js", "Decline", "Cancel"]);
    expect(card.querySelector("select, input")).toBeNull();
    button(card, "Chart.js").click();
    await settle();
    expect(sent).toEqual([{ response: { action: "accept", content: { library: "Chart.js" } } }]);
  });
});

// Claude's own questions as its adapter sends them: for each one its choices with what they mean, and a field for one's own words.
describe("Claude's questions", () => {
  const choice = (label: string, description?: string, preview?: string) => ({ const: label, title: label, ...(description ? { description } : {}), ...(preview ? { _meta: { "_claude/askUserQuestionOption": { preview } } } : {}) });
  const other = { type: "string", title: "Other", description: "Type your own answer, or add a note to the option you chose above (optional)." };
  const LIBRARY = { type: "string", title: "Library", oneOf: [choice("Recharts (Recommended)", "The dashboard uses it already"), choice("Plain SVG", "Nothing to install")] };
  const DAYS = { type: "array", title: "Days", description: "Which days should it show?", items: { anyOf: [choice("Weekdays"), choice("Weekends"), choice("Holidays")] } };
  const one = question({ question_0: LIBRARY, question_0_custom: other });
  const two = question({ question_0: { ...LIBRARY, description: "Which library should draw the chart?" }, question_0_custom: other, question_1: DAYS, question_1_custom: other });

  /** The card, and what the page sent. */
  async function asked(q: ElicitationRequestedData): Promise<{ card: Element; sent: unknown[] }> {
    const sent: unknown[] = [];
    setFetch(async (_url, init) => {
      sent.push(JSON.parse(String(init.body)));
      return json(200, { resolved: true });
    });
    const card = show(q);
    await new Promise((r) => setTimeout(r, 420));
    return { card, sent };
  }
  const texts = (card: Element, selector: string) => [...card.querySelectorAll(selector)].map((e) => e.textContent);

  it("one of them is answered with one tap on a choice, which says what it means", async () => {
    const { card, sent } = await asked(one);
    expect(card.querySelector("select")).toBeNull();
    expect(texts(card, '[data-slot="answers"] button')).toEqual(["Recharts (Recommended)The dashboard uses it already", "Plain SVGNothing to install"]);
    button(card, "Plain SVGNothing to install").click();
    await settle();
    expect(sent).toEqual([{ response: { action: "accept", content: { question_0: "Plain SVG" } } }]);
  });

  it("takes an answer in one's own words, and can be skipped", async () => {
    const { card, sent } = await asked(one);
    const own = card.querySelector<HTMLInputElement>('input[aria-label="Your own words"]')!;
    expect(button(card, "Skip it")).toBeDefined();
    expect(card.querySelector('[aria-label="Send your words"]')).toBeNull();
    typeInto(own, "  D3, please ");
    await settle();
    card.querySelector<HTMLElement>('[aria-label="Send your words"]')!.click();
    await settle();
    button(card, "Skip it").click();
    await settle();
    expect(sent).toEqual([{ response: { action: "accept", content: { question_0_custom: "D3, please" } } }, { response: { action: "decline" } }]);
  });

  it("several are chosen first and sent together: one choice or more of each, and nothing that was left out", async () => {
    const { card, sent } = await asked(two);
    expect(texts(card, "legend")).toEqual(["LibraryWhich library should draw the chart?", "DaysWhich days should it show?"]);
    const send = button(card, "Send the answers") as HTMLButtonElement;
    expect(send.disabled).toBe(true);
    const pick = async (label: string) => {
      [...card.querySelectorAll<HTMLElement>('[data-slot="choice"]')].find((l) => l.textContent!.startsWith(label))!.querySelector("input")!.click();
      await settle();
    };
    await pick("Weekdays");
    await pick("Weekends");
    await pick("Holidays");
    await pick("Weekends");
    send.click();
    await settle();
    await pick("Recharts");
    await pick("Plain SVG");
    send.click();
    await settle();
    expect(sent).toEqual([
      { response: { action: "accept", content: { question_1: ["Weekdays", "Holidays"] } } },
      { response: { action: "accept", content: { question_0: "Plain SVG", question_1: ["Weekdays", "Holidays"] } } },
    ]);
  });

  it("shows the drawing of a choice before it is sent, under the question and not under its word once more", async () => {
    const { card, sent } = await asked(question({ question_0: { type: "string", title: "Layout", oneOf: [choice("Left", "The list first", "[list] [chart]"), choice("Right")] }, question_0_custom: other }));
    expect(card.textContent).not.toContain("[list] [chart]");
    // The panel's title is the question: the group of choices has its word for a screen reader only.
    expect(card.querySelector("h2, h3")!.textContent).toBe("Where should it go?");
    expect(card.querySelector("legend.sr-only")!.textContent).toBe("Layout");
    card.querySelector<HTMLElement>('[data-slot="choice"] input')!.click();
    await settle();
    expect(card.querySelector("pre")!.textContent).toBe("[list] [chart]");
    button(card, "Answer").click();
    await settle();
    expect(sent).toEqual([{ response: { action: "accept", content: { question_0: "Left" } } }]);
  });

  it("is a line of history once it is answered: every question with its answer", () => {
    const resolved = (response: unknown) => ({ requestId: RID, response, by: "viewer", principal: null }) as unknown as ElicitationResolvedData;
    const said = (q: ElicitationRequestedData, response: unknown) => texts(show(q, resolved(response)), "p");
    expect(said(one, { action: "accept", content: { question_0: "Plain SVG", question_0_custom: "small" } })).toEqual(["Claude asked: Where should it go?", "Answered: Plain SVG, small"]);
    expect(said(one, { action: "decline" })).toEqual(["Claude asked: Where should it go?", "Skipped"]);
    expect(said(two, { action: "accept", content: { question_1: ["Weekdays", "Holidays"] } })).toEqual(["Claude asked 2 questions", "Library: no answer", "Days: Weekdays, Holidays"]);
  });

  it("leaves every other form a form", () => {
    for (const properties of [{ question_0: LIBRARY }, { question_0: LIBRARY, note: other }, { question_0: { ...LIBRARY, title: "API key" }, question_0_custom: other }]) expect(show(question(properties)).querySelector('[data-slot="question-fields"], [role="alert"], [data-slot="answers"]')).not.toBeNull();
    expect(show(question({ question_0: LIBRARY, note: other })).querySelector("select")).not.toBeNull();
  });
});
