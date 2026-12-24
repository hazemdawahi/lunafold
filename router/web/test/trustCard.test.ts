import { describe, expect, it } from "vitest";
import type { Space, TrustCard } from "../src/contract.ts";
import { trustText, trustTitle } from "../src/state/trustCard.ts";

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

  it("names the agent that would run them", () => {
    expect(trustTitle(card(), spaces, "codex")).toBe("Trust projects/app for Codex?");
    expect(trustText(card({ groups: [{ group: "skills", count: 1, names: ["deploy"] }] }), "codex")).toBe("It lets Codex act without asking you: 1 skill (deploy).");
  });
});
