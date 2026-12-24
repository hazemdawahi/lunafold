// Step 3a: the machine the owner can move a session to, where it goes on while the Mac sleeps (machine.md §3, §6), and
// how Claude signs in there (step 4).
import { type Ctx, persist } from "../context.ts";
import { SetupError } from "../errors.ts";
import { validateSshHost } from "../io/tools.ts";
import { apiKeyProblem } from "../lib/remote-script.ts";
import type { MachineChoice } from "../state.ts";
import { machineName, need, serverName } from "./common.ts";

export async function machineChoice(ctx: Ctx): Promise<void> {
  const { io, opts, state } = ctx;
  let provider = state.machine?.provider;
  if (provider !== undefined && state.bootstrap !== undefined) {
    if (opts.machine !== undefined && opts.machine !== provider) {
      throw new SetupError(
        "machine_change_unsupported",
        `This deployment uses ${provider === "none" ? "no cloud machine" : `the ${provider} machine`}; changing it is not supported by setup.`,
      );
    }
  } else {
    provider =
      opts.machine ??
      (await io.prompt.select<MachineChoice>(
        opts.recover ? "Which cloud machine does this deployment use?" : "Where should sessions continue when you move them off this Mac?",
        [
          { value: "fly", label: "A Fly.io machine, started only when needed (about $0.04 per running hour)" },
          { value: "own", label: "My own always-on Linux machine with Docker" },
          { value: "none", label: "No cloud machine: sessions wait while the Mac sleeps" },
        ],
        provider ?? "fly",
      ));
  }
  state.machine = { provider, name: provider === "none" ? "No machine" : machineName(provider) };
  if (provider === "own" && state.done.machineSecrets === undefined) {
    const mode =
      opts.ownOneLiner ? "oneliner" : opts.ownHost !== undefined ? "ssh" : state.own?.mode ??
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
    state.own = { ...state.own, mode, ...(host !== undefined ? { host } : {}) };
  }
  await persist(ctx);
}

/**
 * Step 4: how Claude signs in on the machine (D-355). On an own server Enter is the owner's Claude plan, whose sign-in
 * Claude itself does there at the end (claudeSignIn), and a paste is an API key; Fly takes a key. The key is never
 * echoed and lives in memory until it is written into the machine's secrets (D-25). The question comes once: a server
 * whose answer setup knows keeps what it has, in a recovery too.
 */
export async function agentCredential(ctx: Ctx): Promise<void> {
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
