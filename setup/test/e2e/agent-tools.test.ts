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

  it("the last lines and the end of an uninstall name one line for each agent whose command is here, and start none (D-1498, D-1499)", async () => {
    const add = {
      claude: "Let Claude Code use your other machines: `claude mcp add --scope user lunafold -- ~/.lunafold/bin/lunafold mcp`",
      codex: "Let Codex use your other machines: `codex mcp add lunafold -- ~/.lunafold/bin/lunafold mcp`",
    };
    const remove = {
      claude: "If you gave Claude Code Lunafold's tools, take them away: `claude mcp remove --scope user lunafold`",
      codex: "If you gave Codex Lunafold's tools, take them away: `codex mcp remove lunafold`",
    };
    for (const here of [[], ["claude"], ["codex"], ["claude", "codex"]] as ("claude" | "codex")[][]) {
      const w = new World();
      const j = new JoinWorld();
      for (const agent of here) w.onPath[agent] = j.onPath[agent] = `/opt/homebrew/bin/${agent}`;
      await w.init();
      expect(await j.join(["my-workspace"])).toBe(0);
      w.prompt.on(/^Remove /, true);
      await w.uninstall();
      const joined = j.said.replace(/\s+/g, " ").replaceAll("`", "");
      for (const agent of ["claude", "codex"] as const) {
        expect(w.output().includes(add[agent])).toBe(here.includes(agent));
        expect(w.output().includes(remove[agent])).toBe(here.includes(agent));
        expect(joined.includes(add[agent].replaceAll("`", ""))).toBe(here.includes(agent));
      }
      expect([...w.exec.ran, ...j.exec.ran].filter(({ cmd }) => /(?:claude|codex)$/.test(cmd))).toEqual([]);
    }
  });

  it("in WSL2 the agent of Windows gets no line: its settings lie there, where the path of this computer leads nowhere", async () => {
    const w = new World();
    w.onPath.claude = "/mnt/c/Users/ana/AppData/Roaming/npm/claude";
    w.onPath.codex = "/mnt/data/bin/codex";
    await w.init();
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.output()).not.toMatch(/claude mcp (?:add|remove)/);
    expect(w.output()).toContain("codex mcp add");
    expect(w.output()).toContain("codex mcp remove");
  });

  it("an agent that has the entry from setup gets no line", async () => {
    const w = new World();
    withTools(w, ["claude"]);
    w.onPath.claude = "/opt/homebrew/bin/claude";
    w.onPath.codex = "/opt/homebrew/bin/codex";
    await w.init();
    expect(w.output()).not.toContain("claude mcp add");
    expect(w.output()).toContain("codex mcp add");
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
