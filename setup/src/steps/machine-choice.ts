// Step 3a: where sessions continue while the Mac sleeps (machine.md §3, §6), and the agent credential (step 4).
import { type Ctx, persist } from "../context.ts";
import { SetupError } from "../errors.ts";
import { validateSshHost } from "../io/tools.ts";
import type { CredentialKind, MachineChoice } from "../state.ts";
import { machineName } from "./common.ts";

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
        opts.recover ? "Which cloud machine does this deployment use?" : "Where should sessions continue while this Mac sleeps?",
        [
          { value: "fly", label: "A Fly.io machine, started only when needed (about $0.04 per running hour)" },
          { value: "own", label: "My own always-on Linux machine with Docker" },
          { value: "none", label: "No cloud machine: sessions pause while the Mac sleeps" },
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
    }
    state.own = { ...state.own, mode, ...(host !== undefined ? { host } : {}) };
  }
  await persist(ctx);
}

/** Step 4: the credential lives in memory until it is written into the machine's secrets (D-25). */
export async function agentCredential(ctx: Ctx): Promise<void> {
  const { state, session } = ctx;
  const provider = state.machine?.provider;
  if (provider === undefined || provider === "none" || session.agentCredential !== undefined) return;
  if (provider === "own" && state.own?.mode === "oneliner") return; // typed on the host
  // Recovery keeps the Fly secret as it is; an SSH reinstall rewrites the whole machine.env.
  if (ctx.opts.recover ? provider === "fly" : state.done.machineSecrets !== undefined) return;
  session.agentCredential = await askAgentCredential(ctx);
}

/** Asks how the machine signs in to Claude, then for the token or key (never echoed, never stored here). */
export async function askAgentCredential(ctx: Ctx): Promise<{ kind: CredentialKind; value: string }> {
  const { io } = ctx;
  const kind = await io.prompt.select<CredentialKind>(
    "How should the cloud machine sign in to Claude?",
    [
      { value: "oauth", label: "With my Claude subscription (a token from `claude setup-token`)" },
      { value: "api_key", label: "With an Anthropic API key (billed per token)" },
    ],
    "oauth",
  );
  if (kind === "oauth") {
    if (await io.claude.available()) {
      if (await io.prompt.confirm("Run `claude setup-token` now? It opens the browser and prints a token.", true)) {
        await io.claude.setupToken();
      }
    } else {
      io.out.info("Run `claude setup-token` on a computer with Claude Code and copy the token it prints.");
    }
  } else {
    io.out.warn(
      "An API key bills every token the cloud machine uses to your Anthropic API account, separately from any Claude subscription.",
    );
  }
  const value = await io.prompt.secret(kind === "oauth" ? "Paste the token" : "Paste the API key", {
    validate: (v) => (/^[\x21-\x7e]{20,}$/.test(v) ? null : "that does not look like a token"),
  });
  return { kind, value };
}
