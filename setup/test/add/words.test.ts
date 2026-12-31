// The words of an add are those of contracts/machine.md §6.2 to §6.8.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { lookReader } from "../../src/add/facts.ts";
import { DEFAULTS } from "../../src/add/io.ts";
import { ENDS, LEFT, notesOf, OUTCOMES, SAYS, outcomeOf, type Outcome, type Row, STOPS } from "../../src/add/words.ts";
import { World } from "./world.ts";

const machineMd = readFileSync(new URL("../../../contracts/machine.md", import.meta.url), "utf8");

/** The rows of the table with this head: a list of cells each. */
function table(...head: string[]): string[][] {
  const lines = machineMd.split("\n").map((l) => l.trim());
  const at = lines.indexOf(`| ${head.join(" | ")} |`);
  const rows: string[][] = [];
  for (const line of lines.slice(at + 2)) {
    if (at === -1 || !line.startsWith("|")) break;
    rows.push(line.slice(1, -1).split(/(?<!\\)\|/).map((cell) => cell.trim()));
  }
  expect(rows.length, head.join(", ")).toBeGreaterThan(0);
  return rows;
}
/** Without the marks of code around it. */
const bare = (cell = ""): string => cell.replace(/^`(.*)`$/, "$1");
const words = (cell = ""): string[] => [...cell.matchAll(/`([^`]+)`/g)].map((m) => m[1] ?? "");

/** An answer to the look with these values, every other key empty. */
function look(values: Record<string, string>) {
  const reader = lookReader();
  const all: Record<string, string> = { check: "1", outcome: "ready", end: "1", ...values };
  const keys = table("Key", "Values", "What it says").map(([key]) => bare(key));
  reader.read(keys.map((key) => `${key}=${all[key] ?? ""}\n`).join(""));
  return reader.look();
}

describe("the tables of machine.md", () => {
  it("give every outcome of the look its line, its command and what is next", () => {
    const rows = table("Outcome", "When", "Line", "Command", "Next");
    expect(rows.map(([key]) => bare(key))).toEqual(Object.keys(OUTCOMES));
    for (const [key, , line, command, next] of rows) {
      const row: Row & { next: string } = OUTCOMES[bare(key) as Outcome];
      expect([row.line, row.next], key).toEqual([line, next]);
      if (bare(key) !== "docker_by_hand") expect(row.command ?? "", key).toBe(bare(command));
    }
  });

  it("give every system the command for Docker", () => {
    const apt = "`sudo apt-get update && sudo apt-get install -y docker.io`"; // awake, install.sh does it itself
    expect(machineMd).toContain(apt);
    for (const [family, , command] of [["`apt`", "", apt], ...table("Family", "Names", "Command")] as string[][]) {
      const answer = look({ family: bare(family), outcome: "docker_by_hand" });
      if (answer === null) throw new Error(`${family} is no answer`);
      expect(outcomeOf(answer, "docker_by_hand").command, family).toBe(bare(command));
      // One that stands still is started, not installed (§6.4).
      const stopped = look({ family: bare(family), docker: "stopped", outcome: "docker_by_hand" });
      const start = stopped && outcomeOf(stopped, "docker_by_hand");
      expect(start?.line, family).toBe("Docker is here but does not run. This starts it:");
      expect(machineMd.replace(/\n\s+/g, " "), family).toContain(`\`${start?.command}\``);
      expect(start?.command?.includes("rc-service"), family).toBe(bare(family) === "alpine");
    }
  });

  it("give every note and every end of an install its words", () => {
    const facts = { disk_free_mb: "12000", memory_mb: "1987" };
    const notes = table("Note", "When", "Line");
    const all = look({ ...facts, notes: notes.map(([key]) => bare(key)).join(" ") });
    expect(all && notesOf(all)).toEqual(notes.map(([, , line]) => line?.replace("{disk}", "11").replace("{memory}", "2")));
    const ends = table("Outcome", "When", "Line", "Command");
    expect(ends.map(([key]) => bare(key))).toEqual(Object.keys(ENDS));
    for (const [key, , line, command] of ends) {
      const row: Row = ENDS[bare(key) as keyof typeof ENDS];
      expect([row.line, row.command ?? ""], key).toEqual([line, bare(command)]);
    }
  });

  it("give every stop of an add its words", () => {
    const rows = table("Stop", "When", "Line", "Command");
    for (const [key, , line, command] of rows) {
      const row: Row | undefined = STOPS[bare(key) as keyof typeof STOPS];
      expect([row?.line, row?.command ?? ""], key).toEqual([line, bare(command)]);
    }
    // And Ctrl-C.
    const left = table("Ctrl-C came", "Line");
    expect(left.map(([, line]) => line)).toEqual(Object.values(LEFT));
    expect(rows.map(([key]) => bare(key))).toEqual(Object.keys(STOPS));
  });

  it("say what each key of the look can be", () => {
    for (const [cell, values] of table("Key", "Values", "What it says")) {
      const key = bare(cell);
      if (key === "outcome") continue;
      const forms: Record<string, string[]> = {
        text: ["Debian 13", "a._()/+:@-Z"],
        number: ["0", "71680"],
        name: ["build-box", "Web_1"],
        address: ["moon.example.com", "10.0.0.7:8443"],
      };
      const listed = forms[values ?? ""] ?? words(values);
      expect(listed.length, key).toBeGreaterThan(0);
      for (const value of listed) expect(look({ [key]: value })?.[key as "os"], `${key}=${value}`).toBe(value);
      const wrong = ["$(reboot)", "\u001b[2J", "x\u00e9", "x\ry", "x".repeat(DEFAULTS.serverTextMaxChars + 1)];
      if (values === "name" || values === "address") wrong.push("tap yes");
      else if (values !== "text") wrong.push("maybe");
      for (const value of wrong) expect(look({ [key]: value }), `${key}=${value}`).toBeNull();
      if (key !== "check" && key !== "end") expect(look({ [key]: "" }), `${key} is not known`).not.toBeNull();
    }
    expect(look({ outcome: "all_is_well" })).toBeNull();
  });
});

it("asks for one agreement of at most forty words, whatever is agreed to", async () => {
  // The longest name in words that a server can have.
  const long = "a b c d e f g h i j k l m n o pq";
  for (const docker of ["missing", "stopped"]) {
    for (const [name, limit] of [["build-box", DEFAULTS.agreementWordsMax], [long, DEFAULTS.agreementWordsMax]] as const) {
      const w = new World();
      w.server.facts.docker = docker;
      w.answers = ["?", "no"];
      expect(await w.add({ name })).toBe(1);
      const [sentence = ""] = w.lines().filter((l) => l.startsWith("Lunafold sets up") || l.startsWith("Lunafold starts"));
      expect(sentence).toContain(name);
      expect(sentence.split(/\s+/).length).toBeLessThanOrEqual(limit);
      const questions = w.events.filter((e) => e.kind === "ask").map((e) => e.text);
      expect(questions).toEqual(["Press Enter to go on, or type ? to see every change.", "Press Enter to go on, or type no to stop."]);
      if (name === "build-box") expect(`${sentence} ${questions[0]}`.split(/\s+/).length).toBeLessThanOrEqual(limit);
      expect(w.server.started).toBe(0);
      expect(w.hub.asks).toEqual([]);
      expect(w.lines().at(-1)).toBe(`Nothing changed on ${name}.`);
    }
  }
});

it("leaves the folder to the program's question where the server itself does not change, and nobody is asked where the hub has it with that yes", async () => {
  for (const facts of [
    { docker: "ok", container: "none" },
    { docker: "sudo", container: "older", files: "yes", volumes: "yes" },
    { docker: "sudo", container: "stopped", files: "yes", volumes: "yes" },
    { docker: "refused", root: "password" },
  ]) {
    const w = new World();
    Object.assign(w.server.facts, facts);
    expect(await w.add()).toBe(0);
    expect([w.events.filter((e) => e.kind === "ask"), w.hub.yeses]).toEqual([[], 1]);
    const again = new World();
    Object.assign(again.server.facts, { files: "yes", volumes: "yes", who: "connected", device: "dev_1" }, facts);
    if (facts.docker === "refused") again.record = { own: { mode: "ssh", host: "sam@build-box", deviceId: "dev_1" }, done: {} };
    again.hub.server = { deviceId: "dev_1", name: "build-box", state: "offline" };
    expect(await again.add()).toBe(0);
    expect([again.events.filter((e) => e.kind === "ask"), again.hub.yeses]).toEqual([[], 0]);
  }
});

it("leaves out the bill for a server at home", async () => {
  const w = new World();
  const io = w.io.bind(w);
  w.io = () => {
    const all = io();
    // `build-box` is a name of the ssh configuration, and this is its host.
    return { ...all, ssh: async (call) => (call.args[0] === "-G" ? (call.onOutput?.("hostname 192.168.1.20\nport 22\n"), { status: 0, errors: "" }) : all.ssh(call)) };
  };
  w.answers = [""];
  await w.add();
  expect(w.lines()).toContain("Lunafold sets up Docker on build-box.");
});
