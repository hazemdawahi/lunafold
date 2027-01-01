// What setup says of the agents on this computer, and an agent's own sign-in. Lunafold signs nobody in: it starts the
// agent's own program in this terminal, unchanged, and reads nothing of it. Only sessions of our own need it (D-1090).
import { type Ctx, sessionsOn } from "../context.ts";
import { AGENT_PROFILES, type FirstLook, type LookAgent } from "../contract.ts";
import type { Io, SystemInfo } from "../io/types.ts";
import { hasWsl } from "../io/windows.ts";
import { pathOf } from "../lib/clean-path.ts";
import { asCommand, typed } from "../lib/shell-path.ts";
import { onWindows, pathEntries } from "../lib/windows.ts";
import { platformOf } from "../platform/index.ts";
import { within } from "./folder.ts";

/** The first that Lunafold shows: setup names it where there is none, and it is the one that gets hooks. */
export const FIRST_AGENT = AGENT_PROFILES.find((p) => p.shown) as (typeof AGENT_PROFILES)[number];
export const FIRST_COMMAND = FIRST_AGENT.find.commands[0] as string;

/** Its own sign-in, as it is typed. On a PC its installer can leave its folder out of `Path` (D-862): then with that folder. */
export function signInOf({ command, signIn }: LookAgent, { env, home }: Pick<SystemInfo, "env" | "home">): string {
  const { program = "", args = [] } = signIn ?? {};
  // npm keeps the program itself below the folder that is on `Path`.
  const known = !onWindows() || program === "" || pathEntries(pathOf(env)).some((dir) => dir !== "" && within(dir, program));
  return `\`${[known ? command : asCommand(home, program), ...args].join(" ")}\``;
}

/**
 * What the person types to start an agent whose command is `command`. On a PC where this window does not know it, Lunafold
 * starts Claude Code all the same, in a window that opens after setup.
 */
export async function agentStart({ io, paths, state }: Pick<Ctx, "io" | "paths" | "state">, command: string): Promise<{ type: string; newWindow: boolean }> {
  if (platformOf(io).os !== "windows" || (await io.exec.which(command)) !== null) return { type: command, newWindow: false };
  const ours = state.noModifyPath === true ? asCommand(io.sys.home, paths.bin) : "lunafold";
  return { type: command === FIRST_COMMAND ? `${ours} ${command}` : command, newWindow: true };
}

/** Setup asks without the person's keys (io/exec.ts), so an agent that would use one of them cannot say that it is signed out. */
export const withKeys = (look: FirstLook | null, env: SystemInfo["env"]): FirstLook | null =>
  look && {
    ...look,
    agents: look.agents.map((a) =>
      a.state === "signed_out" && AGENT_PROFILES.find((p) => p.kind === a.kind)?.signIn.secretEnv.some((name) => env[name]) ? { ...a, state: "unknown" } : a,
    ),
  };

/** In WSL2 a program of Windows: its settings lie there, where no path of this computer leads anywhere. */
const OF_WINDOWS = /^\/mnt\/[a-z]\//;

/**
 * One line for each agent of config.md §7 that this window finds: how the person gives it Lunafold's tools, or takes them away.
 * None is started.
 */
export async function toolLines({ io, paths }: Pick<Ctx, "io" | "paths">, way: "add" | "remove", but: string[] = []): Promise<string[]> {
  const lines: string[] = [];
  for (const { name, find, toolServer } of AGENT_PROFILES) {
    const command = find.commands[0] as string;
    if (toolServer === undefined || but.includes(name)) continue;
    const at = await io.exec.which(command);
    if (at === null || OF_WINDOWS.test(at)) continue;
    const line = [command, ...toolServer[way], "lunafold"].join(" ");
    lines.push(
      way === "add"
        ? `Let ${name} use your other machines: \`${line} -- ${typed(io.sys.home, paths.bin)} mcp\``
        : `If you gave ${name} Lunafold's tools, take them away: \`${line}\``,
    );
  }
  return lines;
}

/** The agent whose own sign-in opens: the first that is signed out, when no other is signed in. One that does not say may be. */
export const signedOutOf = (look: FirstLook | null): LookAgent | null => {
  const agents = look?.agents ?? [];
  if (agents.some((a) => a.state === "signed_in" || a.state === "unknown")) return null;
  return agents.find((a) => a.state === "signed_out") ?? null;
};

/**
 * One line for each agent, but for the one whose own sign-in opens now, which is the answer (`agentSignIn` says it). Without
 * an answer of the first look nothing is known, and nothing is said.
 */
export function agentLines(look: FirstLook | null, { out, sys }: Pick<Io, "out" | "sys">): LookAgent | null {
  if (!sessionsOn({ io: { sys } })) return null;
  const agents = look?.agents ?? [];
  if (look?.complete === true && agents.length === 0) {
    const { name, install } = FIRST_AGENT;
    out.info(`${name} is not here yet. Install it (${install.laptop.docs}): Lunafold finds it by itself.`);
    return null;
  }
  const opens = signedOutOf(look);
  for (const a of agents) {
    if (a === opens) continue;
    if (a.state === "signed_in") out.success(`${a.name}, signed in`);
    else if (a.state === "unknown") out.success(a.name);
    else if (a.state === "signed_out") out.info(`${a.name} is not signed in. When you want it: ${signInOf(a, sys)}`);
    else {
      const which = a.version === null ? a.name : `${a.name} ${a.version}`;
      out.warn(`${which} is too old: Lunafold needs ${a.minVersion ?? "a newer one"}. Update it, and your sessions show up.`);
    }
  }
  return opens;
}

/** On a PC without an agent: the person may work in WSL, where Lunafold is not set up and whose folders it does not sync. */
export async function sayWsl({ io }: Pick<Ctx, "io">, look: FirstLook | null): Promise<void> {
  if (platformOf(io).os !== "windows" || look?.complete !== true || look.agents.length > 0) return;
  if (await hasWsl({ exec: io.exec, env: io.sys.env })) io.out.info("Lunafold does not sync folders in WSL. Are your projects there? Move them to a folder on this PC's own drive, such as C:\\Users\\you\\dev.");
}

/**
 * The agent's own sign-in, once, as if the person had typed it. true: he is signed in now. When he ends it, setup goes on.
 * Without a terminal nobody can sign in, so only the way to do it later is said.
 */
export async function agentSignIn(ctx: Ctx, agent: LookAgent): Promise<boolean> {
  if (!sessionsOn(ctx)) return false;
  const { io } = ctx;
  if (agent.signIn !== undefined && io.prompt.interactive) {
    io.out.warn(`${agent.name} is not signed in yet. Its own sign-in opens here now.`);
    const { code } = await io.exec.run(agent.signIn.program, agent.signIn.args, { inherit: true });
    if (code === 0) {
      io.out.success(`${agent.name}, signed in`);
      return true;
    }
  }
  io.out.warn(`${agent.name} is not signed in yet. Sign in later: ${signInOf(agent, io.sys)}`);
  return false;
}
