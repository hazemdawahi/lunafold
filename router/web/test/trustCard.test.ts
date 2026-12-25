import { describe, expect, it } from "vitest";
import listFile from "../../../contracts/agent-list.json";
import type { AgentKind, Space, TrustCard, TrustCardValues } from "../src/contract.ts";
import { agentName } from "../src/state/agents.ts";
import { trustText, trustTitle, valuesOf, valuesText } from "../src/state/trustCard.ts";

// The folder trust question's words (files-api.md §10.3, D-344): counts and names per group, the cut with "...", and
// only the news where the folder was trusted before.

const spaces = [{ spaceId: "spc_1", name: "Projects" }] as unknown as Space[];
const card = (over: Partial<TrustCard> = {}): TrustCard => ({ spaceId: "spc_1", cwd: "projects/app", listedAt: 1, groups: [], changes: [], ...over });

describe("trust question", () => {
  it("names the folder, and a workspace's own folder by the workspace's name", () => {
    expect(trustTitle(card(), spaces)).toBe("Trust projects/app for Claude?");
    expect(trustTitle(card({ cwd: "" }), spaces)).toBe("Trust Projects for Claude?");
    expect(trustTitle(card({ cwd: "", spaceId: "spc_2" }), spaces)).toBe("Trust this workspace for Claude?");
  });

  it("counts what the folder's files can run, a few names per group", () => {
    const groups: TrustCard["groups"] = [
      { group: "hooks", count: 2, names: ["PreToolUse", "PostToolUse"] },
      { group: "mcp", count: 3, names: ["github", "postgres", "sentry"] },
      { group: "skills", count: 1, names: ["deploy"] },
      { group: "more", count: 12, names: [] },
    ];
    expect(trustText(card({ groups }))).toBe("It can run commands: 2 hooks (PreToolUse, PostToolUse), 3 MCP servers (github, postgres, ...), 1 skill (deploy), 12 more.");
  });

  it("does not speak of commands where the files only let Claude act without a question", () => {
    const groups: TrustCard["groups"] = [
      { group: "skills", count: 1, names: ["deploy"] },
      { group: "agents", count: 1, names: ["reviewer"] },
      { group: "approvals", count: 2, names: ["Bash", "WebFetch"] },
    ];
    expect(trustText(card({ groups }))).toBe("It lets Claude act without asking you: 1 skill (deploy), 1 subagent (reviewer), 2 tool approvals (Bash, WebFetch).");
    // Listed for a session in Auto mode alone (agents.md §3.9).
    expect(trustText(card({ groups: [{ group: "instructions", count: 1, names: ["CLAUDE.md"] }] }))).toBe("It lets Claude act without asking you: 1 instruction file (CLAUDE.md).");
  });

  it("says only what is new or changed in a folder that was trusted before", () => {
    const changes: TrustCard["changes"] = [
      { group: "hooks", name: "SessionStart", change: "added" },
      { group: "mcp", name: "github", change: "changed" },
      { group: "mcp", name: "postgres", change: "changed" },
      { group: "env", name: "ANTHROPIC_BASE_URL", change: "added" },
    ];
    const news = card({ changes, groups: [{ group: "hooks", count: 1, names: ["SessionStart"] }] });
    expect(trustTitle(news, spaces)).toBe("Trust what is new in projects/app?");
    expect(trustText(news)).toBe("New: 1 hook (SessionStart), 1 environment variable (ANTHROPIC_BASE_URL). Changed: 2 MCP servers (github, postgres).");
    expect(trustText(card({ changes: changes.slice(1, 2) }))).toBe("Changed: 1 MCP server (github).");
  });

  it("uses each group's word", () => {
    const groups = (["helpers", "env", "plugins"] as const).map((group) => ({ group, count: 2, names: ["a", "b"] }));
    expect(trustText(card({ groups }))).toBe("It can run commands: 2 helper commands (a, b), 2 environment variables (a, b), 2 plugins (a, b).");
  });

  it("counts a group that only a newer hub knows, and still asks", () => {
    const groups = [{ group: "hooks", count: 1, names: ["PreToolUse"] }, { group: "a_new_one", count: 3, names: ["x"] }] as unknown as TrustCard["groups"];
    expect(trustText(card({ groups }))).toBe("It can run commands: 1 hook (PreToolUse), 3 more.");
    expect(trustText(card({ changes: [{ group: "a_new_one", name: "x", change: "added" }] as unknown as TrustCard["changes"] }))).toBe("New: 1 more.");
  });

  describe("with the values of a project (values.md §5.6)", () => {
    const VALUES = { group: "values", count: 1, names: ["6 values in 2 files"] } as const;
    const HOOK = { group: "hooks", count: 1, names: ["Stop"] } as const;
    const values = (names: number, over: Partial<TrustCardValues> = {}): TrustCardValues => ({ deviceId: "dev_1", root: "shop", files: 2, names, ready: true, signIns: [], ...over });
    const asks = (names: number, over: Partial<TrustCard> = {}) => card({ cwd: "shop", groups: [{ ...VALUES, names: [...VALUES.names] }], values: values(names), ...over });
    const machines = [{ id: "dev_1", name: "build-box" }];
    const line = (v: TrustCardValues, agent?: AgentKind) => Object.values(valuesText(v, "shop", "build-box", agent)).join(" ");

    it("is about the server that would get them", () => {
      expect(trustTitle(asks(6), spaces, "claude", machines)).toBe("First time on build-box");
      expect(trustTitle(asks(6), spaces)).toBe("First time on this server");
    });

    it("counts them, 6 and 1, and says where they come from and who can read them", () => {
      expect(line(values(6))).toBe("shop gets the 6 values from its .env files. Everything that runs on build-box can read them.");
      expect(line(values(1, { files: 1 }))).toBe("shop gets the 1 value from its .env file. Everything that runs on build-box can read it.");
      expect(valuesText(values(6), "shop", "build-box").count).toBe("6 values");
    });

    it("says that this session may start without them while the last computer that had them is away, since another one can have them too, and names what the agent could sign in with", () => {
      const late = "is asleep or away, so this session may start without";
      expect(line(values(6, { ready: false }))).toBe(`shop gets the 6 values from its .env files. Everything that runs on build-box can read them. The computer that had them last ${late} them. They come when a computer that has them is back.`);
      expect(line(values(1, { ready: false }))).toContain(`can read it. The computer that had it last ${late} it. It comes when a computer that has it is back.`);
      expect(line(values(6, { signIns: ["OPENAI_API_KEY"] }), "codex")).toMatch(/can read them\. Codex could use OPENAI_API_KEY to sign in\.$/);
    });

    it("has a line of commands only where the folder has some, also when only the values are new", () => {
      expect(trustText(asks(6))).toBe("");
      expect(trustText(asks(6, { groups: [{ ...VALUES, names: [...VALUES.names] }, { ...HOOK, names: [...HOOK.names] }] }))).toBe("It can run commands: 1 hook (Stop).");
      // After the line about the values, "It" would be the server.
      expect(trustText(asks(6, { groups: [{ ...HOOK, names: [...HOOK.names] }] }), "claude", "shop")).toBe("shop can run commands: 1 hook (Stop).");
      const added = { group: "values", name: "6 values in 2 files", change: "added" } as const;
      expect(trustText(asks(6, { changes: [added] }))).toBe("");
      expect(trustText(asks(6, { changes: [added, { group: "hooks", name: "Stop", change: "added" }] }))).toBe("New: 1 hook (Stop).");
    });

    it("asks as before with none, and never promises what the hub cannot give", () => {
      expect(valuesOf(asks(0))).toBeNull();
      expect(valuesOf(card())).toBeNull();
      expect(trustTitle(asks(0), spaces, "claude", machines)).toBe("Trust shop for Claude?");
      expect(trustText(asks(0))).toBe("The values of its environment files stay on your computer.");
      expect(trustText(asks(6, { values: undefined }))).toBe("The values of its environment files stay on your computer.");
    });
  });

  describe("with the packages that a server installs (environment.md §10.4)", () => {
    const setup = (name: string) => ({ group: "setup", count: 1, names: [name] }) as const;
    const of = (...groups: ReadonlyArray<{ group: string; count: number; names: readonly string[] }>) => groups as unknown as TrustCard["groups"];
    const HOOK = { group: "hooks", count: 1, names: ["Stop"] };

    it("says it in one sentence, before the commands of the folder's files", () => {
      expect(trustText(card({ groups: of(setup("npm, uv")) }))).toBe("It installs its packages (npm, uv).");
      expect(trustText(card({ groups: of(setup("setup.sh")) }))).toBe("It runs its setup.sh.");
      expect(trustText(card({ groups: of(setup("npm, uv, setup.sh")) }), "claude", "shop")).toBe("shop installs its packages (npm, uv) and runs its setup.sh.");
      expect(trustText(card({ groups: of(HOOK, setup("npm")) }))).toBe("It installs its packages (npm). It can run commands: 1 hook (Stop).");
    });

    it("joins the line of the values, and is no change of a folder's files", () => {
      const VALUES = { group: "values", count: 1, names: ["6 values in 1 file"] };
      const values: TrustCardValues = { deviceId: "dev_1", root: "shop", files: 1, names: 6, ready: true, signIns: [] };
      expect(trustText(card({ groups: of(VALUES, setup("npm")), values }), "claude", "shop")).toBe("shop installs its packages (npm).");
      const changes = [{ group: "setup", name: "npm", change: "added" }, { group: "hooks", name: "Stop", change: "added" }] as unknown as TrustCard["changes"];
      expect(trustText(card({ groups: of(HOOK, setup("npm")), changes }))).toBe("It installs its packages (npm). New: 1 hook (Stop).");
      expect(trustText(card({ groups: of(setup("npm")), changes: changes.slice(0, 1) }))).toBe("It installs its packages (npm).");
    });
  });

  it("names the agent that would run them", () => {
    expect(trustTitle(card(), spaces, "codex")).toBe("Trust projects/app for Codex?");
    expect(trustText(card({ groups: [{ group: "skills", count: 1, names: ["deploy"] }] }), "codex")).toBe("It lets Codex act without asking you: 1 skill (deploy).");
  });

  it("asks about the agent itself where nobody knows what a project makes it run", () => {
    const of = (name: string) => card({ groups: [{ group: "approvals", count: 1, names: [name] }] });
    for (const a of listFile.agents) expect(trustText(of(`${a.name}: ${a.kind} acp`), a.kind)).toBe(`${agentName(a.kind)} can read and change this project.`);
    expect(trustText(of("Goose: goose acp"), "goose", "shop")).toBe("Goose can read and change shop.");
    // One of his own file: what it starts is his to look at.
    expect(trustText(of("Tester: /opt/tester/run acp"), "mytester")).toMatch(/ can read and change this project\. It runs \/opt\/tester\/run acp\.$/);
    // An agent whose files are known has items of its own.
    expect(trustText(of("permission.bash"), "opencode")).toBe("It lets OpenCode act without asking you: 1 tool approval (permission.bash).");
  });

  it("has the values, the packages and the agent itself on one card, for an agent of the list too", () => {
    const groups = [
      { group: "approvals", count: 1, names: ["Goose: goose acp"] },
      { group: "values", count: 1, names: ["6 values in 1 file"] },
      { group: "setup", count: 1, names: ["npm, uv"] },
    ] as unknown as TrustCard["groups"];
    const values: TrustCardValues = { deviceId: "dev_1", root: "shop", files: 1, names: 6, ready: true, signIns: [] };
    const all = card({ groups, values });
    expect(trustText(all, "goose", "shop")).toBe("shop installs its packages (npm, uv). Goose can read and change shop.");
    expect(trustText(all, "goose")).toBe("It installs its packages (npm, uv). Goose can read and change this project.");
    const { before, count, after } = valuesText(values, "shop", "gpu-box", "goose");
    expect(`${before} ${count} ${after}`).toBe("shop gets the 6 values from its .env file. Everything that runs on gpu-box can read them.");
  });
});
