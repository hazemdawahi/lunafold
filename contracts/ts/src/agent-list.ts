// The list of agents (contracts/agent-profiles.md §11): contracts/agent-list.json itself. A module of its own, like
// agent-profiles.ts, so only what shows the list carries it.
import type { AgentKind, Semver, Sha256 } from "./index.ts";
import type { ModeAsks } from "./agent-profiles.ts";
import list from "../../agent-list.json" with { type: "json" };

/** Linux is glibc. */
export type AgentSystem = "darwin-arm64" | "darwin-x64" | "linux-arm64" | "linux-x64" | "windows-arm64" | "windows-x64";

export interface ListedNpm {
  package: string;
  integrity: string;
  /** The file that is started, relative to the package's folder. */
  entry: string;
  /** The versions of Node.js that run it: `min` and later, before `before`. */
  node?: { min: Semver; before?: Semver };
}

export interface ListedArchive {
  url: string;
  sha256: Sha256;
  entry: string;
}

/** `asks` where the real job saw it with this version, or `commands`, `model` or `never` where somebody read that at the maker. */
export interface ListedMode {
  id: string;
  name: string;
  asks?: ModeAsks;
}

/** `agent`: ACP's `authenticate`. In a terminal, `terminal` adds `args` and `env` to its own, and `command` has `args` alone. */
export type ListedSignIn =
  | { id: string; name: string; type: "agent" }
  | { id: string; name: string; type: "terminal"; args?: string[]; env?: Record<string, string> }
  | { id: string; name: string; type: "command"; args: string[] };

/** One agent of the list, with `npm` or `archives`. */
export interface ListedAgent {
  kind: AgentKind;
  registryId: string;
  name: string;
  /** Its name in a list, where that is not `name`. */
  pickerName?: string;
  maker: string;
  about: string;
  page: string;
  license: string;
  terms: string;
  version: Semver;
  /** The version that the agent names at its hello, where that is another one. */
  says?: Semver;
  npm?: ListedNpm;
  archives?: Partial<Record<AgentSystem, ListedArchive>>;
  args: string[];
  env?: Record<string, string>;
  /** Where this version passed the test; none: known, and offered nowhere. */
  systems: AgentSystem[];
  /** The mode it starts in by itself first; none: it has no modes. */
  modes: ListedMode[];
  signIn: ListedSignIn[];
  job?: { day: string; version: Semver };
}

const known = list.agents as unknown as ListedAgent[];

/** The agents that passed the test on some system, in the order of lists. */
export const AGENT_LIST: readonly ListedAgent[] = known.filter((a) => a.systems.length > 0);

/** The agent of a kind, also one that passes the test nowhere now: its sessions keep their name. */
export const listedAgent = (kind: AgentKind): ListedAgent | undefined => known.find((a) => a.kind === kind);
