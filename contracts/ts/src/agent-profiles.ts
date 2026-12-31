// Agent profiles (contracts/agent-profiles.md): what Lunafold knows about each agent as data. The values are the files of
// contracts/agent-profiles/ themselves. This is a module of its own, so only what reads the profiles carries them.
import type { AcpContentBlock, AcpSessionUpdate, AgentKind, DeviceKind, Semver, Sha256, TimestampMs, TrustGroup } from "./index.ts";
import claude from "../../agent-profiles/claude.json" with { type: "json" };
import codex from "../../agent-profiles/codex.json" with { type: "json" };
import gemini from "../../agent-profiles/gemini.json" with { type: "json" };
import opencode from "../../agent-profiles/opencode.json" with { type: "json" };

/** full: Lunafold moves the agent's own session files; basic: its own record of a session, moved as text (§3). */
export type AgentLevel = "full" | "basic";

/** What an agent asks the owner before, in one of its modes (§4). In `model` a model answers, in `never` nothing asks. */
export type ModeAsks = "changes" | "commands" | "sandbox" | "plan" | "model" | "never";

export interface ProfileMode {
  id: string;
  name: string;
  asks: ModeAsks;
}

export interface NpmPin {
  package: string;
  version: Semver;
  integrity: string;
  /** The file that is started, relative to the package's folder. */
  entry: string;
  /** The folder of the repository whose lockfile holds the same version; absent until it is committed. */
  lockfile?: string;
}

export interface ArchivePin {
  url: string;
  sha256: Sha256;
  entry: string;
}

/** `own_login` has `args`, `api_key` has `env`. A way that a profile does not list is not offered. */
export interface SignInWay {
  way: "own_login" | "api_key";
  on: DeviceKind[];
  args?: string[];
  env?: string;
  prefix?: string;
  refuse?: string[];
  /** What the person must know before he signs in like this, shown beside it. */
  note?: string;
  terms: string;
}

export interface DeviceSettings {
  env?: string;
  homeEnv?: string;
  file?: string;
  /** Where `settings.rules` goes, named like `file`. */
  rulesFile?: string;
  links?: string[];
  /** Variables that name a file of the agent's own in Lunafold's folder for it. */
  stateEnv?: Record<string, string>;
  add?: Record<string, unknown>;
}

export interface TrustFiles {
  paths: string[];
  up?: true;
  group?: TrustGroup;
  keys?: Record<string, TrustGroup>;
  skip?: string[];
  env?: true;
}

export interface ProfileSource {
  fields: string[];
  url: string;
  read: string;
  how: "docs" | "code" | "run";
}

export interface ProfileGap {
  field: string;
  check: string;
}

/** contracts/agent-profiles/<kind>.json (§2). */
export interface AgentProfile {
  kind: AgentKind;
  /** Its name in a sentence. */
  name: string;
  /** Its name in a list of agents. */
  pickerName: string;
  maker: string;
  /** One line, in Lunafold's words. */
  about: string;
  page: string;
  /** Where it runs, as in the list; absent: on every system. */
  systems?: string[];
  /** One more line, for what a person has to know before he adds it. */
  note?: string;
  /** `maker`: with its maker's models alone, so its maker gets the conversation. `any`: with the one that the person chose in it. */
  models: "maker" | "any";
  order: number;
  level: AgentLevel;
  /** False: on no list and in no setup until it has worked through Lunafold (§9 step 5). */
  shown: boolean;
  /** `folders`: where the maker's own installer puts the program, looked in after the PATH. */
  find: { commands: string[]; folders?: string[]; versionArgs: string[]; minVersion: Semver; testedUpTo: Semver };
  acp: { args: string[]; adapter?: NpmPin; cliEnv?: string; env?: Record<string, string>; machineEnv?: Record<string, string>; neverSet?: string[] };
  install: {
    /** `archives`: Lunafold's own copy on a computer, by its system in the list; a Linux computer takes that of `machine`. */
    laptop: { unix: string; windows: string | null; docs: string; archives?: Record<string, ArchivePin> };
    machine: { version: "pinned" | "primary_laptop"; npm?: NpmPin; archives?: { amd64: ArchivePin; arm64: ArchivePin } };
  };
  signIn: { status: { args: string[]; signedIn: "exit_0" | "lists_model" } | null; ways: SignInWay[]; secretEnv: string[]; refusedProviders?: string[] };
  /** How its own command takes a tool server and gives it back: the words before the server's name (config.md §7). */
  toolServer?: { add: string[]; remove: string[] };
  home: { dir: string; dirEnv?: string; credentialFiles: string[] };
  /** `rules`: the text of a second file, what the agent asks before, in its own language. */
  settings?: { value: Record<string, unknown>; checkArgs?: string[]; rules?: string; laptop: DeviceSettings; machine: DeviceSettings };
  modes: ProfileMode[];
  /** The modes a page may start a session in or pick, per kind of device, the default first; empty: none from there. */
  phone: Record<DeviceKind, string[]>;
  sessions: { store: "file_per_session" | "database"; portable: boolean };
  instructions: { project: string[]; fallback?: string[]; user: string };
  skills: { project: string[]; user: string[] };
  readsMcpJson: boolean;
  projectFiles: { forceInclude: string[]; protect: string[] };
  /** `withoutItems`: how the agent starts in a folder whose files list nothing, reading none of the project's settings. */
  trust?: {
    files: TrustFiles[];
    withoutItems?: { env: Record<string, string>; instructions?: string; skills?: string };
    grant?: { env: string; value: string };
  };
  toolPathKeys: string[];
  cost: "reported" | "none";
  sources: ProfileSource[];
  notProved: ProfileGap[];
}

/** `~/.lunafold/agents/<name>.json`: an agent the person added on his laptop (§8). */
export interface OwnAgentProfile {
  name: string;
  command: string[];
  modesThatAsk: string[];
  login?: string[];
  env?: Record<string, string>;
  settingsFiles?: string[];
}

/** One line of a basic session's record, `sessions/<uuid>/transcript.jsonl` of `agt_<kind>` (§6.2). */
export type AgentRecordLine =
  | { type: "session"; at: TimestampMs; v: 1; agent: AgentKind; agentVersion?: string; cwd: string }
  | { type: "prompt"; at: TimestampMs; id: string; mode: string; from: "owner" | "lunafold"; content: AcpContentBlock[] }
  | { type: "update"; at: TimestampMs; id: string; update: AcpSessionUpdate }
  | { type: "end"; at: TimestampMs; id: string; stopReason: "end_turn" | "max_tokens" | "max_turn_requests" | "refusal" | "cancelled" | "error" }
  | { type: "handover"; at: TimestampMs; id: string; agent: AgentKind; form: "whole" | "digest"; bytes: number };

/** The profiles this release ships, in the order of lists. */
export const AGENT_PROFILES: readonly AgentProfile[] = ([claude, codex, opencode, gemini] as AgentProfile[]).sort((a, b) => a.order - b.order);

/** The kinds of agents the person added start with this and never meet a shipped one (§8). */
export const OWN_AGENT_PREFIX = "my";

export const agentProfile = (kind: AgentKind): AgentProfile | undefined => AGENT_PROFILES.find((p) => p.kind === kind);

/** An agent's name in a sentence; a kind this release does not know is its own name. */
export const agentName = (kind: AgentKind): string => agentProfile(kind)?.name ?? kind;

/**
 * The agents that every machine has without an Add (agent-profiles.md §1): a new server opens the sign-in of each, in this
 * order (machine.md §6.7).
 */
export const agentsOn = (): AgentProfile[] => AGENT_PROFILES.filter((p) => p.shown && p.level === "full");

/** Whether the owner answers what the agent asks in such a mode; an unknown value does not count. */
export const ownerAnswers = (asks: ModeAsks): boolean => (["changes", "commands", "sandbox", "plan"] as ModeAsks[]).includes(asks);
