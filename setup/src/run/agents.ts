// What setup says of the agents on this computer, and an agent's own sign-in. Lunafold signs nobody in: it starts the
// agent's own program in this terminal, unchanged, and reads nothing of it.
import type { Ctx } from "../context.ts";
import { AGENT_PROFILES, type FirstLook, type LookAgent } from "../contract.ts";
import type { Output, SystemInfo } from "../io/types.ts";

/** The first that Lunafold shows: setup names it where there is none, and it is the one that gets hooks. */
export const FIRST_AGENT = AGENT_PROFILES.find((p) => p.shown) as (typeof AGENT_PROFILES)[number];

/** Its own sign-in, as it is typed. */
export const signInOf = (agent: LookAgent): string => `\`${[agent.command, ...(agent.signIn?.args ?? [])].join(" ")}\``;

/** Setup asks without the person's keys (io/exec.ts), so an agent that would use one of them cannot say that it is signed out. */
export const withKeys = (look: FirstLook | null, env: SystemInfo["env"]): FirstLook | null =>
  look && {
    ...look,
    agents: look.agents.map((a) =>
      a.state === "signed_out" && AGENT_PROFILES.find((p) => p.kind === a.kind)?.signIn.secretEnv.some((name) => env[name]) ? { ...a, state: "unknown" } : a,
    ),
  };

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
export function agentLines(look: FirstLook | null, out: Output): LookAgent | null {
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
    else if (a.state === "signed_out") out.info(`${a.name} is not signed in. When you want it: ${signInOf(a)}`);
    else {
      const which = a.version === null ? a.name : `${a.name} ${a.version}`;
      out.warn(`${which} is too old: Lunafold needs ${a.minVersion ?? "a newer one"}. Update it, and your sessions show up.`);
    }
  }
  return opens;
}

/**
 * The agent's own sign-in, once, as if the person had typed it. true: he is signed in now. When he ends it, setup goes on.
 * Without a terminal nobody can sign in, so only the way to do it later is said.
 */
export async function agentSignIn(ctx: Ctx, agent: LookAgent): Promise<boolean> {
  const { io } = ctx;
  if (agent.signIn !== undefined && io.prompt.interactive) {
    io.out.warn(`${agent.name} is not signed in yet. Its own sign-in opens here now.`);
    const { code } = await io.exec.run(agent.signIn.program, agent.signIn.args, { inherit: true });
    if (code === 0) {
      io.out.success(`${agent.name}, signed in`);
      return true;
    }
  }
  io.out.warn(`${agent.name} is not signed in yet. Sign in later: ${signInOf(agent)}`);
  return false;
}
