// What setup says of Lunafold's tools in the settings of the agents, and of the commands of the other computers (config.md §1,
// §7). The program writes the entries (app/internal/agents/toolentry); setup reads its book of them.
import { describe, expect, it } from "vitest";
import { lunafoldCli } from "../../src/io/tools.ts";
import { fakeExec } from "../helpers/fake-exec.ts";
import { HOME, World } from "../helpers/world.ts";
import { JoinWorld } from "../join/world.ts";

const BOOK = `${HOME}/.lunafold/state/agent-tools.json`;
const CONFIG = `${HOME}/.lunafold/config.json`;
const TAKES = "Your other computers can run commands here.";
const TAKES_NONE = "Your other computers cannot run commands here. To allow it: `~/.lunafold/bin/lunafold jobs on`";

/** The program with `agents` in its list; `deleted`: those whose entry the person took out. */
function withTools(w: World, agents: string[], deleted: string[] = []): void {
  w.withTools = () => {
    w.fs.writeSync(BOOK, JSON.stringify({ entries: agents.map((agent) => ({ agent, file: "/x", ...(deleted.includes(agent) ? { deleted: true } : {}) })) }));
    return [];
  };
  w.withoutTools = () => {
    w.fs.files.delete(BOOK);
    return [];
  };
}

const switchOff = (w: World) => w.fs.writeSync(CONFIG, JSON.stringify({ ...JSON.parse(w.fs.text(CONFIG) ?? ""), runJobs: false }));

describe("Lunafold's tools", () => {
  it("with an empty list nobody says a word of them", async () => {
    const w = new World();
    await w.init();
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.output()).not.toContain("tools");
    expect(w.prompt.asked).toContain("Remove Lunafold's program, what starts it and the hooks for Claude Code? Your folder and your hub stay.");
  });

  it("the last lines, the question of uninstall and its answer name the agents that have them", async () => {
    const w = new World();
    withTools(w, ["claude", "codex"]);
    await w.init();
    expect(w.output()).toContain("Added here: a program in the background, hooks for Claude Code and Lunafold's tools for Claude Code and Codex.");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.prompt.asked).toContain(
      "Remove Lunafold's program, what starts it, the hooks for Claude Code and Lunafold's tools for Claude Code and Codex? Your folder and your hub stay.",
    );
    expect(w.output()).toContain("ok Removed Lunafold's tools for Claude Code and Codex.");
  });

  it("an entry that the person deleted is not named", async () => {
    const w = new World();
    withTools(w, ["claude", "codex"], ["claude"]);
    await w.init();
    expect(w.output()).toContain("and Lunafold's tools for Codex.");
  });

  it("an agent whose settings cannot be changed is one line, and setup goes on to its end", async () => {
    const line = "Codex did not get Lunafold's tools: /x has an error in it, or a form that Lunafold cannot change.";
    const w = new World();
    w.withTools = () => [line];
    w.withoutTools = () => [line];
    await w.init();
    expect(w.status).toBe(0);
    expect(w.output()).toContain(`! ${line}`);
    expect(w.output()).toContain("(full) setup is done.");
    // A run on a computer that is set up says it too.
    const again = w.out.length;
    await w.init();
    expect(w.out.slice(again)).toContain(`! ${line}`);
    const j = new JoinWorld();
    j.withTools = () => [line];
    expect(await j.join(["my-workspace"])).toBe(0);
    expect(j.said.replace(/\s+/g, " ")).toContain("Codex did not get Lunafold's tools");
    w.prompt.on(/^Remove /, true);
    const from = w.out.length;
    await w.uninstall();
    expect(w.out.slice(from).join("\n")).toContain(`! ${line}`);
    expect(w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`)).toBe(false);
  });

  it("the lines are what the program says on stderr", async () => {
    const cli = lunafoldCli(fakeExec(() => ({ stdout: "hooks installed\n", stderr: "one\r\n\ntwo\n" })).exec);
    expect(await cli.hooksInstall("/b")).toEqual(["one", "two"]);
    expect(await cli.hooksUninstall("/b")).toEqual(["one", "two"]);
  });
});

describe("the commands of the other computers", () => {
  it("init says that they can run here, and how to allow it where that is off", async () => {
    const w = new World();
    await w.init();
    expect(w.out).toContain(TAKES);
    switchOff(w);
    // The last lines are due once more, as after a run that was cut before it said them.
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...w.state(), lastLines: { here: false } }));
    const from = w.out.length;
    await w.init();
    expect(w.out.slice(from)).toContain(TAKES_NONE);
    expect(w.out.slice(from)).not.toContain(TAKES);
  });

  it("join says the same", async () => {
    const w = new JoinWorld();
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.said).toContain(TAKES);
  });
});
