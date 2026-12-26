import { describe, expect, it } from "vitest";
import type { FirstLook, LookAgent } from "../../src/contract.ts";
import { agentLines, agentSignIn } from "../../src/run/agents.ts";
import { World } from "../helpers/world.ts";

const CLAUDE: LookAgent = { kind: "claude", name: "Claude Code", command: "claude", version: "2.1.353", state: "signed_in" };
const OUT: LookAgent = { ...CLAUDE, state: "signed_out", signIn: { program: "/opt/homebrew/bin/claude", args: ["auth", "login"] } };
const CODEX: LookAgent = {
  kind: "codex",
  name: "Codex",
  command: "codex",
  version: "0.155.0",
  state: "signed_out",
  signIn: { program: "/opt/homebrew/bin/codex", args: ["login"] },
};
const look = (agents: LookAgent[], complete = true): FirstLook => ({ complete, agents, folders: [] });

const OPENS = "! Claude Code is not signed in yet. Its own sign-in opens here now.";
const LATER = "! Claude Code is not signed in yet. Sign in later: `claude auth login`";
const NONE = "Claude Code is not here yet. Install it (https://code.claude.com/docs/en/quickstart): Lunafold finds it by itself.";

describe("what is said of the agents here", () => {
  it.each<[string, FirstLook | null, string[], LookAgent | null]>([
    ["one, signed in", look([CLAUDE]), ["ok Claude Code, signed in"], null],
    ["it does not say", look([{ ...CLAUDE, state: "unknown", version: null }]), ["ok Claude Code"], null],
    ["one, signed out: its own sign-in opens", look([OUT]), [], OUT],
    ["one signed out beside one that is signed in", look([CLAUDE, CODEX]), ["ok Claude Code, signed in", "Codex is not signed in. When you want it: `codex login`"], null],
    ["one signed out beside one that does not say", look([{ ...CLAUDE, state: "unknown" }, CODEX]), ["ok Claude Code", "Codex is not signed in. When you want it: `codex login`"], null],
    ["two signed out: only the first opens", look([OUT, CODEX]), ["Codex is not signed in. When you want it: `codex login`"], OUT],
    [
      "too old, and another one signed out",
      look([{ ...CLAUDE, state: "too_old", version: "2.1.300", minVersion: "2.1.327" }, CODEX]),
      ["! Claude Code 2.1.300 is too old: Lunafold needs 2.1.327. Update it, and your sessions show up."],
      CODEX,
    ],
    ["none", look([]), [NONE], null],
    ["none that was seen before the time was over", look([], false), [], null],
    ["no answer", null, [], null],
  ])("%s", (_, seen, lines, opens) => {
    const w = new World();
    expect(agentLines(seen, { out: w.screen.output(), sys: w.io().sys })).toEqual(opens);
    expect(w.out).toEqual(lines);
    w.screen.check();
  });
});

describe("an agent's own sign-in", () => {
  it("runs once, as its profile says, in this terminal, and Lunafold reads nothing of it", async () => {
    const w = new World();
    expect(await agentSignIn(await w.ctx(), OUT)).toBe(true);
    expect(w.exec.ran).toEqual([{ cmd: "/opt/homebrew/bin/claude", args: ["auth", "login"], opts: { inherit: true } }]);
    expect(w.out).toEqual([OPENS, "ok Claude Code, signed in"]);
    w.screen.check();
  });

  it.each([
    ["the person ends it", 130],
    ["it fails", 1],
    ["its program is gone", 127],
  ])("goes on when %s, and says how to do it later", async (_, code) => {
    const w = new World();
    w.onExec = () => ({ code });
    expect(await agentSignIn(await w.ctx(), OUT)).toBe(false);
    expect(w.exec.ran).toHaveLength(1);
    expect(w.out).toEqual([OPENS, LATER]);
    w.screen.check();
  });

  it("does not open where nobody can sign in: without a terminal, and in a dry run", async () => {
    const w = new World();
    w.prompt.interactive = false;
    expect(await agentSignIn(await w.ctx(), OUT)).toBe(false);
    w.prompt.interactive = true;
    expect(await agentSignIn(await w.ctx(["--dry-run"]), OUT)).toBe(false);
    expect([w.exec.ran, w.out]).toEqual([[], [LATER, LATER]]);
  });
});
