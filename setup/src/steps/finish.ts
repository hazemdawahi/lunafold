// The end of a run: the `lunafold` command on PATH, the last lines, and whether what they say is true.
import { DASHBOARD } from "../constants.ts";
import { awakeOn, type Ctx, persist, routerUrl, sessionsOn } from "../context.ts";
import { DEFAULTS, type FirstLook, type LookAgent } from "../contract.ts";
import { restsUntil } from "../errors.ts";
import { pathOf } from "../lib/clean-path.ts";
import {
  PATH_EXPORT,
  PATH_LINE,
  hasPathLine,
  loginProfile,
  onPath,
  pathLineCommentedOut,
  readProfile,
  tilde,
  typed,
  withPathLine,
  writeProfile,
} from "../lib/shell-path.ts";
import { platformOf } from "../platform/index.ts";
import { agentStart, FIRST_AGENT, FIRST_COMMAND, signInOf, toolLines } from "../run/agents.ts";
import { listed } from "../run/background.ts";
import { within } from "../run/folder.ts";
import { need, ours, routerFor } from "./common.ts";
import { agentsWithTools, takesCommands } from "./laptop.ts";

// ---- the `lunafold` command -------------------------------------------------------------------------------------------

/**
 * The `lunafold` command on PATH: unless ~/.lunafold/bin is on PATH already, adds one marked line to the login
 * shell's profile (lib/shell-path.ts) without asking (D-126), which uninstall removes; the last lines name it.
 * `--no-modify-path` (kept in setup-state.json for later runs), or a shell setup does not write, gets the line to add by
 * hand. A profile setup cannot read or write (EACCES, a directory) gets the same: it must not fail a run that set
 * everything up. A marked line the owner commented out is the owner's choice: setup adds nothing.
 */
export async function commandOnPath(ctx: Ctx): Promise<void> {
  const { io, opts, paths, state } = ctx;
  if (!opts.modifyPath && state.noModifyPath !== true) {
    state.noModifyPath = true;
    await persist(ctx);
  }
  if (onPath(pathOf(io.sys.env), paths.binDir)) return;
  // `lunafold startup add` has done it (D-861).
  if (platformOf(io).os === "windows") {
    if (state.noModifyPath) io.out.info(`To use the \`lunafold\` command, add this folder to your \`Path\` in Windows' settings:\n  ${paths.binDir}`);
    return;
  }
  const byHand = (where: string) => io.out.info(`To use the \`lunafold\` command, add this line to ${where}:\n  ${PATH_EXPORT}`);
  const why = (e: unknown) => io.out.program("setup", (e as Error).message);
  let profile: string | null = null;
  let text: string | null;
  try {
    profile = await loginProfile(io.fs, io.sys.home, io.sys.env, platformOf(io).os);
    if (profile === null) return io.out.info("To use the `lunafold` command, add ~/.lunafold/bin to the PATH in your shell's startup file.");
    text = await readProfile(io.fs, profile);
  } catch (e) {
    why(e);
    return byHand(profile === null ? "your shell's profile" : tilde(io.sys.home, profile));
  }
  if (text !== null && (hasPathLine(text) || pathLineCommentedOut(text))) return;
  const shown = tilde(io.sys.home, profile);
  if (state.noModifyPath === true) return byHand(shown);
  if (ctx.dryRun) return io.out.info(`Would add this line to ${shown}:\n  ${PATH_LINE}`);
  ctx.made?.add("profile_line");
  try {
    await writeProfile(io.fs, profile, withPathLine(text));
  } catch (e) {
    ctx.made?.delete("profile_line");
    why(e);
    return byHand(shown);
  }
  state.pathLine = { profile, created: text === null };
  await persist(ctx);
}

// ---- the last lines (config.md §7) ------------------------------------------------------------------------------------

/** Whether the hub shows this computer online. `until`: it answers nobody today, and goes on then. */
export type Online = boolean | { until: string };

/** What a run knows at its end. That a passkey exists goes without saying: without one it ends in another way. */
export interface LastFacts {
  look: FirstLook | null;
  /** The agent that was signed out has signed in since. */
  signedIn: boolean;
  /** Claude's part for the sessions that the dashboard starts; "no npm": there is no npm that could install it. */
  adapter: boolean | "no npm";
  hooks: boolean;
  online: Online;
  /** The linked folder is where it was; "no right": the program says that it may not read it. */
  folder: boolean | "no right";
  /** The project that the person starts in when he stands outside the linked folder. */
  here: string;
  /** The agents that have Lunafold's tools. */
  tools: string[];
  /** Whether this computer takes commands of the others; null: nobody knows. */
  commands: boolean | null;
}

/** `what`: a sentence with a small letter. `next`: the one way on. `reply`: after it the first message can be sent. */
interface Missing {
  what: string;
  next: string;
  reply?: true;
}

/** The agent that the person starts: one that is signed in, or that does not say whether it is. */
function agentThere({ look, signedIn }: Pick<LastFacts, "look" | "signedIn">): LookAgent | undefined {
  const agents = look?.agents ?? [];
  return (
    agents.find((a) => a.state === "signed_in" || a.state === "unknown") ?? (signedIn ? agents.find((a) => a.state === "signed_out") : undefined)
  );
}

/** What is missing while the hub does not show this computer; null: it does. */
export function unseen(ctx: Ctx, online: Online): Missing | null {
  if (online === true) return null;
  if (online !== false) return { what: "your hub rests: Cloudflare's limit for today is reached.", next: `wait until ${online.until}. It goes on by itself then.` };
  return { what: `your hub does not see ${platformOf(ctx.io).thisComputer} yet.`, next: `run ${ours(ctx, "doctor")}. It says what is wrong.` };
}

/** The program runs, and the system gives it nothing of the folder: then nothing syncs, whatever else is well. */
export function noRight({ io, state }: Ctx): Missing {
  const it = tilde(io.sys.home, state.folder?.path ?? "");
  if (platformOf(io).os !== "darwin") return { what: `Lunafold may not read your folder ${it}.`, next: "give your user the right to read and change it. Until then nothing syncs, and then it goes on by itself." };
  return { what: `macOS does not let Lunafold read your folder ${it}.`, next: "allow it: System Settings, Privacy & Security, Files and Folders. Until then nothing syncs, and then it goes on by itself." };
}

/** What sessions of our own need of the agent here. */
function agentMissing(ctx: Ctx, facts: Pick<LastFacts, "look" | "signedIn" | "adapter">): Missing | null {
  if (!sessionsOn(ctx)) return null;
  const { io } = ctx;
  const { look, adapter } = facts;
  const agents = look?.agents ?? [];
  if (agentThere(facts) === undefined) {
    const signedOut = agents.find((a) => a.state === "signed_out");
    if (signedOut !== undefined) return { what: `${signedOut.name} is not signed in yet.`, next: `run ${signInOf(signedOut, io.sys)}.`, reply: true };
    const [old] = agents;
    if (old !== undefined) return { what: `${old.name} is too old.`, next: `update ${old.name}${old.minVersion ? ` to ${old.minVersion} or later` : ""}.`, reply: true };
    // A look that was cut short says nothing about what it did not see.
    if (look?.complete === true) return { what: "a coding agent is missing.", next: `install ${FIRST_AGENT.name} (${FIRST_AGENT.install.laptop.docs}).`, reply: true };
  }
  if (adapter !== true) {
    const run = "`npx lunafold init --adapter`";
    return {
      what: `${FIRST_AGENT.name}'s part for sessions from your dashboard is missing.`,
      next: `${adapter === "no npm" ? `install Node from nodejs.org, it comes with npm. Then run ${run}.` : `run ${run}. It says what is in the way.`} Sessions that you start here show on your dashboard already.`,
    };
  }
  return null;
}

/** The first thing that is not as it has to be; null: all is. */
export function missingOf(ctx: Ctx, facts: Omit<LastFacts, "here" | "tools" | "commands">): Missing | null {
  const { io, state } = ctx;
  const { hooks, online } = facts;
  if (!facts.folder) return { what: `your folder ${tilde(io.sys.home, state.folder?.path ?? "")} is gone.`, next: "put it back. Until then nothing syncs." };
  if (facts.folder === "no right") return noRight(ctx);
  const agent = agentMissing(ctx, facts);
  if (agent !== null) return agent;
  if (!hooks && !awakeOn(ctx)("agent_state")) {
    return { what: `the hooks for ${FIRST_AGENT.name} of an earlier version are still there.`, next: `run ${ours(ctx, "hooks uninstall")}. It says what is in the way.` };
  }
  if (!hooks) {
    return { what: `the hooks for ${FIRST_AGENT.name} are missing.`, next: `run ${ours(ctx, "hooks install")}. It says what is in the way.` };
  }
  return unseen(ctx, online);
}

/** "a program in the background, hooks for Claude Code and one line in ~/.zshrc": all that uninstall takes away again. */
function addedHere({ io, state }: Ctx, tools: string[]): string[] {
  const lines = [state.pathLine, state.startLine].flatMap((line) => (line === undefined ? [] : tilde(io.sys.home, line.profile)));
  const files = [...new Set(lines)].map((file) => `${lines.filter((f) => f === file).length === 1 ? "one line" : "two lines"} in ${file}`);
  return [
    ...(state.done.launchd === undefined ? [] : ["a program in the background"]),
    ...(state.done.hooks === undefined ? [] : [`hooks for ${FIRST_AGENT.name}`]),
    ...files,
    ...(platformOf(io).os === "windows" && state.done.launchd !== undefined && !state.noModifyPath ? ["one folder in your `Path`"] : []),
    ...(tools.length === 0 ? [] : [toolsOf(tools)]),
  ];
}

/** Lunafold's tools in the settings of these agents. */
export const toolsOf = (agents: string[]): string => `Lunafold's tools for ${listed(agents)}`;

/** Which agent did not get the tools and why, and whether the other computers can start commands here (config.md §1); null: not a word of that. */
export function sayTools(ctx: Ctx, on: boolean | null): void {
  const { io, session } = ctx;
  for (const line of session.toolNotes ?? []) io.out.warn(line);
  delete session.toolNotes;
  const sleeps = " While this PC sleeps they cannot. Set it to never sleep while plugged in: Settings, System, Power.";
  if (on === true) io.out.info(`Your other computers can run commands here.${platformOf(io).os === "windows" ? sleeps : ""}`);
  if (on === false) io.out.info(`Your other computers cannot run commands here. To allow it: ${ours(ctx, "jobs on")}`);
}

/** The window that ran setup read its PATH before the line was there. */
export function newWindow({ io, paths, state }: Ctx): void {
  if (state.noModifyPath !== true && !onPath(pathOf(io.sys.env), paths.binDir)) io.out.info("In a new terminal window: `lunafold status`");
}

/** What to do now that all is there: work as always, or the first message of sessions of our own. */
async function firstStep(ctx: Ctx, facts: LastFacts): Promise<string> {
  const { io, state } = ctx;
  const { cwd, home } = io.sys;
  const linked = state.folder?.path ?? facts.here;
  if (!sessionsOn(ctx)) return `work in ${tilde(home, linked)} as always. It syncs by itself.`;
  const { type, newWindow } = await agentStart(ctx, agentThere(facts)?.command ?? facts.look?.agents[0]?.command ?? FIRST_COMMAND);
  const inside = within(linked, cwd);
  const there = `run \`cd ${typed(home, inside ? cwd : facts.here)}\`, type \`${type}\` and ask something`;
  const start = newWindow ? `open a new window, ${there}` : inside ? `type \`${type}\` here and ask something` : there;
  return `${start}. Your dashboard shows the reply.`;
}

/** "Full moon" when nothing is missing, else the first thing that is; what was added here, and what comes next. */
async function lastLines(ctx: Ctx, facts: LastFacts): Promise<void> {
  const { io, state } = ctx;
  const missing = missingOf(ctx, facts);
  io.out.finish(missing === null, missing?.what ?? "setup is done.");
  const added = addedHere(ctx, facts.tools);
  // One line in one file is one thing, all else are several.
  const one = added.length === 1 && /^(?:a|one) /.test(added[0] ?? "");
  if (added.length > 0) io.out.info(`Added here: ${listed(added)}. \`npx lunafold uninstall\` removes ${one ? "it" : "them"}.`);

  sayTools(ctx, facts.commands);
  for (const line of await toolLines(ctx, "add", facts.tools)) io.out.info(line);
  newWindow(ctx);
  if (missing === null && ctx.opts.recover) io.out.info("Your files download in the background.");
  if (missing === null) io.out.info(`Next: ${await firstStep(ctx, facts)}`);
  else io.out.info(`Next: ${missing.next}${missing.reply ? ` Then ${await firstStep(ctx, facts)}` : ""}`);
  if (state.cloudflare?.plan === "paid") io.out.info(`Workers Paid bills by use. Set a limit for it:\n${DASHBOARD.spendLimitsGuide}`);
}

/** Says them, once for each first setup: where they were due and a run was cut, the next one says them (`again`). */
export async function endOfSetup(ctx: Ctx, facts: Omit<LastFacts, "folder" | "here" | "tools" | "commands">): Promise<void> {
  const { io, state } = ctx;
  const { path } = need(state.folder, "folder");
  const here = facts.look?.folders.find((f) => f.path === path)?.lastProject ?? path;
  const more = { folder: await folderThere(ctx), here, tools: await agentsWithTools(ctx), commands: await takesCommands(ctx) };
  await lastLines(ctx, { ...facts, ...more });
  delete state.lastLines;
  await persist(ctx);
  await platformOf(io).lastWords(ctx);
}

/** The program is asked too: macOS gives a folder to this window and not to a program in the background. */
export async function folderThere({ dryRun, io, paths, state }: Ctx): Promise<LastFacts["folder"]> {
  const { path } = need(state.folder, "folder");
  if (dryRun) return true;
  if (await io.lunafold.mayNotRead(paths.bin, path)) return "no right";
  return (await io.fs.stat(path))?.isDirectory === true;
}

/** What an answer of the hub says of this computer. null: there was none, and no used-up day is why. */
export async function onlineIn(ctx: Ctx, status: Awaited<ReturnType<Ctx["io"]["look"]["hub"]>>): Promise<Online | null> {
  const { io, state } = ctx;
  if (status !== null) return typeof status !== "string" && status.devices.some((d) => d.deviceId === state.bootstrap?.laptopDeviceId && d.presence !== "offline");
  // The program says only that the hub gave no answer. A used-up day is one, and nothing here is wrong then.
  const until = await routerFor(ctx).health().then(() => null, (e: unknown) => restsUntil(e, io.clock.now()));
  return until === null ? null : { until };
}

/** Waits until the hub shows this computer online, for at most setupHelloWaitMs after its program was started. */
export async function helloOf(ctx: Ctx): Promise<Online> {
  const { io, paths } = ctx;
  if (ctx.dryRun) return true;
  const until = io.clock.now() + DEFAULTS.setupHelloWaitMs;
  const wait = io.out.wait(`Waiting for your hub to see ${platformOf(io).thisComputer}`);
  try {
    for (;;) {
      const status = await io.look.hub(paths.bin);
      const last = io.clock.now() >= until;
      const online = status === null && !last ? false : await onlineIn(ctx, status);
      if (online === true || last) return online ?? false;
      await io.clock.sleep(DEFAULTS.cliPollIntervalMs);
    }
  } finally {
    wait.clear();
  }
}

// ---- Fly, from a setup before ------------------------------------------------------------------------------------------

/**
 * D-130: a flyctl login setup made in this run ends with `fly auth logout` unless the owner keeps it; one from before
 * setup that setup used is kept unless the owner signs out. Asked once. flyctl keeps the login in ~/.fly, readable by any
 * program running as the owner.
 */
export async function flyLogout(ctx: Ctx): Promise<void> {
  const { io, session } = ctx;
  const bySetup = session.flyLoggedInBySetup === true;
  if (!bySetup && session.flyLoggedInBefore !== true) return;
  session.flyLoggedInBySetup = false;
  session.flyLoggedInBefore = false;
  const risk = "Any program running as you can read that login and use your Fly account (the machine and its secrets, and new machines on your bill).";
  const stay = bySetup
    ? await io.prompt.confirm(`Stay signed in to Fly with flyctl on ${platformOf(io).thisComputer}? ${risk}`, false)
    : await io.prompt.confirm(`Stay signed in to Fly with the flyctl login you had before setup? ${risk}`, true);
  if (stay) {
    io.out.info("flyctl keeps the login in ~/.fly. Sign out with `fly auth logout`.");
    return;
  }
  try {
    await io.flyctl.logout();
    io.out.success("Signed out of Fly (fly auth logout).");
  } catch (e) {
    io.out.warn(`${(e as Error).message}\nSign out with \`fly auth logout\`.`);
  }
}
