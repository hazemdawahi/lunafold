// Own Linux machine through deploy/install.sh, the only installer (machine.md §6). Over SSH setup streams the packaged
// install.sh and a printf of the secrets piped into its `lunafold_install`: dash reads a script ahead, so they must be
// part of the script text, and a here-document can become a file in the server's /tmp (D-359). The one-liner downloads
// install.sh of the release, checks its SHA-256 and runs it, and holds no long-lived secret: how Claude signs in is
// asked on the host.
import { REPO } from "../constants.ts";
import { MACHINE_IMAGE_REF } from "../contract.ts";
import { SetupError } from "../errors.ts";

/** The packaged install.sh and its SHA-256 (hex). */
export interface Installer {
  text: string;
  sha256: string;
}

export interface MachineEnv {
  routerUrl: string;
  enrollmentCode: string;
  /** A new API key; install.sh dates it by the server's clock. Without one the server keeps what it has (D-355). */
  apiKey?: string;
}

// The rules install.sh applies, checked here so a bad value fails before anything reaches the host.
const ROUTER_URL = /^https:\/\/[a-z0-9.-]+$/;
const ENROLL_CODE = /^lfe_[A-Za-z0-9_-]{43}$/;
const API_KEY = /^sk-ant-api[A-Za-z0-9_-]{10,}$/;
/** As the values above, safe inside single quotes. */
const IMAGE_CHARS = /^[A-Za-z0-9._/:@-]+$/;
const SHA256_HEX = /^[0-9a-f]{64}$/;
const VERSION = /^[0-9A-Za-z.+-]+$/;

function check(ok: boolean, what: string): void {
  if (!ok) throw new SetupError("invalid_value", `Refusing to pass an unexpected ${what} to install.sh.`);
}

const checkImage = (image: string) => check(MACHINE_IMAGE_REF.test(image) && IMAGE_CHARS.test(image), "image reference");

/** Why `v` is no new Anthropic API key, or null: one rule for setup's question and for the send (machine.md §1.4). */
export function apiKeyProblem(v: string): string | null {
  if (v.startsWith("sk-ant-oat")) {
    return "that is a token from `claude setup-token`, and Anthropic does not let other programs collect or store one; an API key starts with sk-ant-api";
  }
  return API_KEY.test(v) ? null : "that does not look like an Anthropic API key; one starts with sk-ant-api";
}

/** KEY=VALUE lines for `--env-stdin`. */
export function machineEnvLines(e: MachineEnv): string[] {
  check(ROUTER_URL.test(e.routerUrl), "router URL");
  check(ENROLL_CODE.test(e.enrollmentCode), "enrollment code");
  const lines = [`LUNAFOLD_ROUTER_URL=${e.routerUrl}`, `LUNAFOLD_ENROLL_CODE=${e.enrollmentCode}`];
  if (e.apiKey === undefined) return lines;
  check(apiKeyProblem(e.apiKey) === null, "API key");
  return [...lines, `ANTHROPIC_API_KEY=${e.apiKey}`];
}

/**
 * The script piped to `ssh -T ... <host> sh -s`: install.sh verbatim, then `lunafold_install`. With `env` (a first
 * install) it holds the secrets and must only ever travel on stdin; without it (an upgrade) it passes only `--image`
 * and install.sh keeps everything else from the host's earlier install. `atHome`: this computer is on the server's own
 * network (machine.md §6.9).
 */
export function sshInstallStream(installer: Installer, image: string, env?: MachineEnv, atHome = false): string {
  checkImage(image);
  const script = installer.text.endsWith("\n") ? installer.text : `${installer.text}\n`;
  const call = `lunafold_install --image '${image}'${atHome ? " --at-home" : ""}`;
  const values = env === undefined ? [] : machineEnvLines(env).map((l) => `'${l}'`);
  return `LUNAFOLD_INSTALL_DEFER=1\n${script}${env === undefined ? call : `printf '%s\\n' ${values.join(" ")} | ${call} --env-stdin`}\n`;
}

export interface OneLinerArgs {
  /** Package version: install.sh is fetched from the tag `v<version>`. */
  version: string;
  sha256: string;
  image: string;
  /** Both given for a first install; neither for an upgrade (install.sh keeps them). */
  routerUrl?: string;
  enrollmentCode?: string;
}

function installArgs(a: Omit<OneLinerArgs, "version">): string {
  checkImage(a.image);
  check(SHA256_HEX.test(a.sha256), "install.sh digest");
  const args: string[] = [];
  if (a.routerUrl !== undefined || a.enrollmentCode !== undefined) {
    check(a.routerUrl !== undefined && ROUTER_URL.test(a.routerUrl), "router URL");
    check(a.enrollmentCode !== undefined && ENROLL_CODE.test(a.enrollmentCode), "enrollment code");
    args.push(`--router-url ${a.routerUrl}`, `--enroll-code ${a.enrollmentCode}`);
  }
  args.push(`--image '${a.image}'`);
  return args.join(" ");
}

export const installShUrl = (version: string): string => `https://raw.githubusercontent.com/${REPO}/v${version}/deploy/install.sh`;

/** machine.md §6: one line to paste on the host. */
export function oneLiner(a: OneLinerArgs): string {
  check(VERSION.test(a.version), "version");
  const args = installArgs(a);
  return (
    `f=$(mktemp) && curl -fsSL ${installShUrl(a.version)} -o "$f" && if [ "$(sha256sum "$f" | cut -d' ' -f1)" = "${a.sha256}" ]; ` +
    `then sh "$f" ${args}; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`
  );
}

const shQuote = (s: string): string => `'${s.replace(/'/g, `'\\''`)}'`;

/** Dev mode: no release tag holds this install.sh, so the owner copies the checkout's file to the host. */
export function devInstallInstructions(installShPath: string, a: Omit<OneLinerArgs, "version">): string {
  const args = installArgs(a);
  return [
    `Copy ${installShPath} to the machine, for example: scp ${shQuote(installShPath)} <machine>:lunafold-install.sh`,
    "Then run this on the machine, in the folder you copied it to:",
    `[ "$(sha256sum lunafold-install.sh | cut -d' ' -f1)" = "${a.sha256}" ] && sh lunafold-install.sh ${args}; rm -f lunafold-install.sh`,
  ].join("\n");
}
