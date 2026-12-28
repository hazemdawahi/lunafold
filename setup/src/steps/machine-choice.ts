// The server of a hub from before, or one that was named with a flag (machine.md §3, §6), and how Claude signs in there.
import { type Ctx, persist, sessionsOn } from "../context.ts";
import { SetupError } from "../errors.ts";
import { validateSshHost } from "../io/tools.ts";
import { apiKeyProblem } from "../lib/remote-script.ts";
import { knownServers } from "../lib/which-server.ts";
import type { MachineChoice } from "../state.ts";
import { machineName, need, serverName } from "./common.ts";

/** `init` installs a server only while it makes the hub: later `add` does. Asked before the first step (machine.md §6.7). */
export function serverComesByAdd({ opts, state }: Ctx): void {
  const { machine, own } = state;
  if (machine?.provider === "own" && state.done.machineSecrets !== undefined && !opts.recover && opts.ownHost !== undefined && opts.ownHost !== own?.host) {
    throw new SetupError(
      "server_by_add",
      `This computer updates ${own?.host ?? machine.name}, and \`--own-host\` does not change that.`,
      `for ${opts.ownHost}: \`npx lunafold add ${opts.ownHost}\``,
    );
  }
  if (state.bootstrap === undefined || machine?.provider !== "none" || opts.machine !== "own") return;
  throw new SetupError(
    "hub_without_server",
    "Your hub was made without a server.",
    `add yours to it: \`npx lunafold add ${opts.ownHost ?? "user@server"}\``,
  );
}

/**
 * The server of this hub: the one that is there from before, or `--machine own` for whoever types it (D-647). Nobody is
 * asked for one, and nothing new is made at Fly.
 */
export async function machineChoice(ctx: Ctx): Promise<void> {
  const { io, opts, state } = ctx;
  const before = state.machine?.provider;
  let wanted = opts.machine;
  if (wanted === "fly" && before !== "fly") {
    io.out.info("Lunafold sets up no Fly server any more. Setup goes on without one.");
    wanted = undefined;
  }
  if (before !== undefined && state.bootstrap !== undefined && wanted !== undefined && wanted !== before) {
    if (before !== "own" || wanted !== "none") {
      const what = `Your hub was set up ${before === "none" ? "without a server" : "with a server"}, and setup does not change that.`;
      throw new SetupError("machine_change_unsupported", what, "leave `--machine` and `--own-host` out.");
    }
    // `--machine none` makes no server, and one that was added since then stays (machine.md §6.7).
    wanted = undefined;
  }
  const provider: MachineChoice = wanted ?? before ?? "none";
  // A server that was added has a name of its own.
  if (before !== provider) state.machine = { provider, name: provider === "none" ? "No machine" : machineName(provider) };
  // A recovery installs an own server again.
  if (provider === "own" && (opts.recover || state.done.machineSecrets === undefined)) {
    const mode =
      opts.ownOneLiner ? "oneliner" : opts.ownHost !== undefined ? "ssh" : state.own?.mode ??
      // A server that this computer never saw: its owner knows where it is, and pastes the line there.
      (opts.recover ? "oneliner" : undefined) ??
      (await io.prompt.select<"ssh" | "oneliner">(
        "How should setup install the machine?",
        [
          { value: "ssh", label: "Over SSH from this Mac (Docker must be installed on the host)" },
          { value: "oneliner", label: "Print a command to paste on the machine" },
        ],
        "ssh",
      ));
    const host =
      mode === "ssh"
        ? opts.ownHost ??
          state.own?.host ??
          (await io.prompt.text("SSH host ([user@]host or an ~/.ssh/config alias)", { validate: validateSshHost }))
        : undefined;
    if (host !== undefined) {
      const err = validateSshHost(host);
      if (err) throw new SetupError("usage", `SSH host "${host}": ${err}.`);
      if (host !== state.own?.host) {
        // Another server: how the first one signs in to Claude says nothing about it.
        delete state.own?.signIn;
        delete state.credential;
      }
    }
    if (host !== state.own?.host || opts.ownOneLiner) {
      // Another address is another server until an id says something else, and the one before stays known (auth.md §6).
      const known = knownServers(state);
      if (known.length > 0) state.servers = known;
      state.own = { ...state.own, mode, deviceId: known.find((s) => s.host === host)?.deviceId, host };
      delete state.machine?.bySetup;
    }
    state.own = { ...state.own, mode };
  }
  await persist(ctx);
}

/**
 * How Claude signs in on the machine (D-355), for sessions of our own. On an own server Enter is the owner's Claude plan, whose sign-in
 * Claude itself does there at the end (serverSignIn), and a paste is an API key; Fly takes a key. The key is never
 * echoed and lives in memory until it is written into the machine's secrets (D-25). The question comes once: a server
 * whose answer setup knows keeps what it has, in a recovery too.
 */
export async function agentCredential(ctx: Ctx): Promise<void> {
  if (!sessionsOn(ctx)) return;
  const { io, state, session, opts } = ctx;
  const provider = state.machine?.provider;
  if (provider === undefined || provider === "none" || session.apiKey !== undefined) return;
  if (provider === "own" && state.own?.mode === "oneliner") return; // asked on the host
  const own = provider === "own";
  if (own && (state.own?.signIn !== undefined || state.credential !== undefined)) return;
  // Recovery keeps the Fly secret as it is, and installs an own server again.
  if (opts.recover ? !own : state.done.machineSecrets !== undefined) return;
  const key = await io.prompt.secret(
    own
      ? `Sign in to Claude on ${serverName(need(state.own?.host, "SSH host"))}.\n` +
          "Press Enter to use your Claude plan: Claude's own sign-in opens at the end.\n" +
          "Or paste an Anthropic API key (it stays hidden)"
      : "Paste an Anthropic API key for Claude on the cloud machine (it stays hidden)",
    { validate: (v) => (own && v === "" ? null : apiKeyProblem(v)) },
  );
  if (key === "") {
    session.claudePlan = true;
    // The answer is kept, so a run after an install that failed does not ask again.
    state.own = { ...need(state.own, "own machine settings"), signIn: "wanted" };
    await persist(ctx);
    return;
  }
  session.apiKey = key;
  io.out.info("An API key bills every token the machine uses to your Anthropic API account, separately from any Claude plan.");
}
