// How a server comes into the list of machines (contracts/trust.md §17): it says its keys over the add's own SSH, the
// installed program asks the owner on this computer and signs, and the server gets that list the same way. The hub has no
// part in it, and none of these texts is a secret.
import { DEFAULTS, type SshEnd } from "./io.ts";
import type { Look } from "./facts.ts";
import { DIR, type Row } from "./words.ts";

const RUNNER = "exec -i lunafold-machine lunafold runner";
/** The list on its way to a server whose sudo asks for a password: the terminal is taken then, so it goes as a file. */
const FILE = `${DIR}/trust.json`;

export const TRUST = {
  update: { line: "Lunafold on {name} is newer or older than on this computer. Update Lunafold here with this, then add the server again:", command: "npx lunafold@latest" },
  no_keys: { line: "Lunafold on {name} did not say its keys. Add the server again. If it says the same, this shows why:", command: "ssh -t {address} 'sudo docker logs --tail 20 lunafold-machine'" },
  not_taken: { line: "{name} did not take your yes. Add the server again to go on from there." },
  older: { line: "{name} has a newer list of your machines than this computer. Open Lunafold here, wait until it is in sync, and add it again." },
  dropped: {
    line: "{name} heard that {other} was removed, and here it is still on your list. Remove it here first:",
    command: 'lunafold remove "{other}"',
  },
  /** Its command is that of `OUTCOMES.other_hub`. */
  other_workspace: { line: "{name} belongs to another workspace of Lunafold. To move it to yours, run this first. It deletes the Lunafold there, with its files:" },
  no_files: { line: "{name} is added, but it gets none of your files." },
} satisfies Record<string, Row>;

/** As `lunafold runner keys` says them. Setup passes them on as they are. */
export interface RunnerKeys {
  v: 1;
  day: string;
  seal: string;
  hostname: string;
  workspace?: string;
  device?: string;
}

/** The last line that is a JSON object: a login may print lines of its own before it. */
function lastObject(text: string): Record<string, unknown> | null {
  for (const line of text.split(/\r?\n/).reverse()) {
    if (!line.trimStart().startsWith("{")) continue;
    try {
      return Object(JSON.parse(line));
    } catch {
      // no JSON
    }
  }
  return null;
}

/** `update`: it speaks another form, and nothing of it is read. null: no answer. */
export function runnerKeys(text: string): RunnerKeys | "update" | null {
  const said = lastObject(text);
  if (said === null || said.v === undefined) return null;
  if (said.v !== 1) return "update";
  return typeof said.day === "string" && typeof said.seal === "string" ? (said as unknown as RunnerKeys) : null;
}

export interface TrustCalls {
  call(command: string, how: { stdin?: string; terminal?: boolean; limitMs: number; onOutput(text: string): boolean }): Promise<SshEnd>;
  /** What sudo asks, on the owner's terminal. */
  raw(text: string): void;
}

/** One question to the runner in its container, and all that came back. `password`: only the owner's terminal opens Docker there. */
async function runner(io: TrustCalls, look: Look, password: boolean, what: "keys" | "keys --new" | "trust", stdin?: string): Promise<{ status: number | null; text: string }> {
  let text = "";
  const onOutput = (more: string) => {
    // The answer itself is for nobody's eyes.
    if (password && !text.includes("{")) io.raw(more.split("{", 1)[0] ?? "");
    text += more;
    return text.length > DEFAULTS.addReplyMaxBytes;
  };
  if (!password) {
    const docker = look.docker === "ok" || look.root === "yes" ? "docker" : "sudo -n docker";
    const { status } = await io.call(`${docker} ${RUNNER} ${what}`, { stdin: stdin ?? "", limitMs: DEFAULTS.addLookTimeoutMs, onOutput });
    return { status, text };
  }
  const how = { terminal: true, limitMs: DEFAULTS.enrollmentCodeTtlMs, onOutput };
  if (stdin === undefined) return { status: (await io.call(`sudo docker ${RUNNER} ${what} < /dev/null`, how)).status, text };
  const sent = await io.call(`sh -c 'umask 077 && mkdir -p ${DIR} && cat > ${FILE}'`, { stdin, limitMs: DEFAULTS.addLookTimeoutMs, onOutput: () => false });
  if (sent.status !== 0) return { status: sent.status, text: "" };
  // sudo asks on the terminal itself, not on its input.
  return { status: (await io.call(`sh -c 'sudo docker ${RUNNER} ${what} < ${FILE}; rm -f ${FILE}'`, how)).status, text };
}

/** `renew`: this computer removed the server, which has not heard of it, so it makes new keys. */
export async function askKeys(io: TrustCalls, look: Look, password: boolean, renew = false): Promise<{ status: number | null; keys: RunnerKeys | "update" | null }> {
  const { status, text } = await runner(io, look, password, renew ? "keys --new" : "keys");
  return { status, keys: runnerKeys(text) };
}

/**
 * Whether the server took it. `older`: it has a newer one, so this computer goes by an old state. `dropped`: the name of a
 * machine on it that the server saw taken off.
 */
export async function giveList(io: TrustCalls, look: Look, password: boolean, send: unknown): Promise<{ status: number | null; taken: boolean; older: boolean; dropped?: string }> {
  const { status, text } = await runner(io, look, password, "trust", `${JSON.stringify(send)}\n`);
  const said = lastObject(text);
  // The name comes from the server and goes into a command to copy, so only the form of a name counts (trust.md §3.1).
  const dropped = said?.reason === "dropped" && typeof said.name === "string" && /^[\w-]+( [\w-]+)*$/.test(said.name) ? said.name : undefined;
  return { status, taken: said?.ok === true, older: said?.reason === "older", ...(dropped !== undefined && { dropped }) };
}
