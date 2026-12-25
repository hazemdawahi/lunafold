// Agent-namespace layout (state.md §13.2) and sync classes (§13.1).
import { FIRST_AGENT } from "../settings.ts";

export type SyncClass = "session" | "shared" | "config" | "conflicts";

export interface AgentPathInfo {
  cls: SyncClass;
  /** May be a file or symlink. */
  fileOk: boolean;
  /** May be a directory. */
  dirOk: boolean;
  /** `<sid>` for `sessions/<sid>/…`. */
  sessionId: string | null;
  /** `<deviceId>` for `config/devices/<deviceId>…`: only that computer writes there (§13.7). */
  deviceId?: string;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const DEVICE_ID = /^dev_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const DEVICE_LISTS = new Set(["manifest.json", "redactions.json", "skipped.json"]);
const SPACE_ID = /^spc_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const SESSION_DIR_KIDS = new Set(["tool-results", "subagents", "workflows", "mcp-tasks"]);
const SESSION_TREES = new Set(["file-history", "uploads", "scratchpad", "dev-mods"]);
const CONFIG_FILES = new Set(["CLAUDE.md", "settings.json", "claude.json", "redactions.json", "skipped.json"]);
const CONFIG_TREES = new Set(["rules", "skills", "commands", "agents", "output-styles", "workflows", "hooks"]);
const PLUGIN_FILES = new Set(["installed_plugins.json", "known_marketplaces.json"]);
const PLUGIN_TREES = new Set(["cache", "marketplaces"]);

const dir = (cls: SyncClass, sessionId: string | null = null): AgentPathInfo => ({ cls, fileOk: false, dirOk: true, sessionId });
const file = (cls: SyncClass, sessionId: string | null = null): AgentPathInfo => ({ cls, fileOk: true, dirOk: false, sessionId });
const any = (cls: SyncClass, sessionId: string | null = null): AgentPathInfo => ({ cls, fileOk: true, dirOk: true, sessionId });

/**
 * Classifies a logical path of an agent's namespace; null = outside the layout (`422 invalid_agent_path`). Claude's has all
 * of it. Any other agent's has its sessions' records and the copies of a conflict (agent-profiles.md §6).
 */
export function classifyAgentPath(ns: string, path: string): AgentPathInfo | null {
  const s = path.split("/");
  const n = s.length;
  if (ns !== `agt_${FIRST_AGENT}` && !(s[0] === "conflicts" || (s[0] === "sessions" && (n < 3 || s[2] === "transcript.jsonl")))) return null;
  switch (s[0]) {
    case "sessions": {
      if (n === 1) return dir("session");
      const sid = s[1]!;
      if (!UUID.test(sid)) return null;
      if (n === 2) return dir("session", sid);
      const kind = s[2]!;
      if (kind === "transcript.jsonl") return n === 3 ? file("session", sid) : null;
      if (kind === "dir") {
        if (n === 3) return dir("session", sid);
        if (!SESSION_DIR_KIDS.has(s[3]!)) return null;
        return n === 4 ? dir("session", sid) : any("session", sid);
      }
      if (SESSION_TREES.has(kind)) return n === 3 ? dir("session", sid) : any("session", sid);
      return null;
    }
    case "memory": {
      if (n === 1) return dir("shared");
      if (!SPACE_ID.test(s[1]!)) return null;
      if (n <= 3) return dir("shared");
      return any("shared");
    }
    case "agent-memory":
    case "plans":
      return n === 1 ? dir("shared") : any("shared");
    case "tasks":
      return n <= 2 ? dir("shared") : any("shared");
    case "history":
      if (n === 1) return dir("shared");
      return n === 2 && s[1] === "history.jsonl" ? file("shared") : null;
    case "config": {
      if (n === 1) return dir("config");
      const k = s[1]!;
      if (CONFIG_FILES.has(k)) return n === 2 ? file("config") : null;
      if (CONFIG_TREES.has(k)) return n === 2 ? dir("config") : any("config");
      if (k === "devices") {
        if (n === 2) return dir("config");
        if (!DEVICE_ID.test(s[2]!)) return null;
        if (n === 3) return { ...dir("config"), deviceId: s[2]! };
        return n === 4 && DEVICE_LISTS.has(s[3]!) ? { ...file("config"), deviceId: s[2]! } : null;
      }
      if (k === "plugins") {
        if (n === 2) return dir("config");
        if (PLUGIN_FILES.has(s[2]!)) return n === 3 ? file("config") : null;
        if (PLUGIN_TREES.has(s[2]!)) return n === 3 ? dir("config") : any("config");
      }
      return null;
    }
    case "tooling":
      if (n === 1) return dir("config");
      return n === 2 && (s[1] === "manifest.json" || s[1] === "machine-setup.sh") ? file("config") : null;
    case "conflicts":
      return n === 1 ? dir("conflicts") : any("conflicts");
    default:
      return null;
  }
}
