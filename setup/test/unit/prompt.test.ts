import { PassThrough } from "node:stream";
import { describe, expect, it } from "vitest";
import { ttyPrompter } from "../../src/io/prompt.ts";
import type { Prompter } from "../../src/io/types.ts";
import { terminalEnv } from "../terminal/env.ts";
import { terminalStream } from "../terminal/screen.ts";

function streams(tty = false) {
  const input = new PassThrough();
  const output = new PassThrough();
  let shown = "";
  output.on("data", (d: Buffer) => (shown += d.toString()));
  const modes: boolean[] = [];
  if (tty) {
    Object.assign(input, { isTTY: true, setRawMode: (b: boolean) => (modes.push(b), input) });
  }
  const p = ttyPrompter({ input: input as unknown as NodeJS.ReadStream, output: output as unknown as NodeJS.WriteStream });
  return { p, input, shown: () => shown, modes };
}

describe("terminal prompts", () => {
  it("text: default, validation and re-ask", async () => {
    const s = streams();
    const a = s.p.text("Name", { default: "Mac", validate: (v) => (v.length > 3 ? "too long" : null) });
    s.input.write("toolong\n");
    s.input.write("\n");
    expect(await a).toBe("Mac");
    expect(s.shown()).toBe("Name [Mac]:   too long\nName [Mac]: ");
  });

  it("several answers in one chunk feed several questions", async () => {
    const s = streams();
    s.input.write("one\r\ntwo\n3\n");
    expect(await s.p.text("A")).toBe("one");
    expect(await s.p.text("B")).toBe("two");
    expect(await s.p.select("C", [{ value: "x", label: "X" }, { value: "y", label: "Y" }, { value: "z", label: "Z" }])).toBe("z");
  });

  it("confirm: default, yes/no, re-ask", async () => {
    const s = streams();
    s.input.write("\nmaybe\nYES\nn\n");
    expect(await s.p.confirm("Go?", true)).toBe(true);
    expect(await s.p.confirm("Go?", false)).toBe(true);
    expect(await s.p.confirm("Go?", true)).toBe(false);
    expect(s.shown()).toContain("please answer y or n");
  });

  it("select: default and range check", async () => {
    const s = streams();
    s.input.write("7\n\n");
    expect(await s.p.select("Pick", [{ value: "a", label: "A" }, { value: "b", label: "B" }], "b")).toBe("b");
    expect(s.shown()).toContain("enter 1–2");
  });

  it("end of input aborts", async () => {
    const s = streams();
    s.input.end();
    await expect(s.p.text("A")).rejects.toMatchObject({ code: "aborted" });
    await expect(s.p.text("B")).rejects.toMatchObject({ code: "aborted" });
  });

  it("secrets on a TTY: raw mode, no echo, backspace, Ctrl-C", async () => {
    const s = streams(true);
    const a = s.p.secret("Token");
    s.input.write("ab\u007fc\u001b[A\u001b[200~d\u001b[201~");
    s.input.write("\u001bOD\r");
    expect(await a).toBe("acd");
    expect(s.shown()).toBe("Token: \n");
    expect(s.modes).toEqual([true, false]);
    const b = s.p.secret("Token");
    s.input.write("x\u0003");
    await expect(b).rejects.toMatchObject({ code: "aborted" });
    expect(s.modes).toEqual([true, false, true, false]);
  });

  it("a secret may be left out where the question allows it: Enter is an answer, Ctrl-D is none", async () => {
    const s = streams(true);
    const optional = { validate: (v: string) => (v === "" ? null : "no") };
    const a = s.p.secret("Key", optional);
    s.input.write("\r");
    expect(await a).toBe("");
    const b = s.p.secret("Key", optional);
    s.input.write("\u0004");
    await expect(b).rejects.toMatchObject({ code: "aborted" });
    expect(s.shown()).toBe("Key: \nKey: \n");
  });

  const choices = [{ value: "a", label: "A" }, { value: "b", label: "B" }];
  it.each<[string, (p: Prompter) => Promise<unknown>]>([
    ["text", (p) => p.text("Name", { default: "Mac" })],
    ["secret", (p) => p.secret("Key", { validate: () => null })],
    ["confirm", (p) => p.confirm("Go?", true)],
    ["select", (p) => p.select("Pick", choices, "a")],
    ["pause", (p) => p.pause("Press Enter.")],
  ])("the end of the input is no Enter: %s", async (_, ask) => {
    const ended = streams();
    ended.input.write("a line that has no end");
    ended.input.end();
    await expect(ask(ended.p)).rejects.toMatchObject({ code: "aborted", message: "No more input." });
    // The window was closed while the question stood there.
    const closed = streams(true);
    const answer = ask(closed.p);
    closed.input.emit("error", new Error("read EIO"));
    await expect(answer).rejects.toMatchObject({ code: "aborted" });
    expect(closed.modes.at(-1)).not.toBe(true);
  });

  it("a secret: Ctrl-C right after Escape still stops it", async () => {
    const s = streams(true);
    const a = s.p.secret("Key");
    s.input.write("\u001b");
    s.input.write("\u0003");
    await expect(a).rejects.toMatchObject({ code: "aborted" });
  });

  it("on a terminal a question stands under the text of the lines before it, and what was wrong has a mark", async () => {
    terminalEnv();
    const { screen, stream } = terminalStream(40);
    const input = new PassThrough();
    const p = ttyPrompter({ input: input as unknown as NodeJS.ReadStream, output: stream });
    const type = (line: string) => {
      screen.feed(line);
      input.write(line);
    };
    const picked = p.select("Which of the two folders that were found is yours?", choices);
    type("3\n");
    await new Promise((r) => setImmediate(r));
    type("2\n");
    expect(await picked).toBe("b");
    const name = p.text("Its name", { default: "dev" });
    input.end();
    await expect(name).rejects.toMatchObject({ code: "aborted" });
    expect(screen.all()).toEqual([
      "    Which of the two folders that were",
      "    found is yours?",
      "      1) A",
      "      2) B",
      "    Choose: 3",
      "  × enter 1–2",
      "    Choose: 2",
      "    Its name [dev]:",
      "",
    ]);
  });
});
