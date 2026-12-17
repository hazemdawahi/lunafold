// Own Linux machine through deploy/install.sh, the only installer (machine.md §6). Over SSH setup streams the packaged
// install.sh and a call of its `lunafold_install` with the secrets in a here-document (dash reads a script ahead, so
// they must be part of the script text); the one-liner downloads install.sh of the release, checks its SHA-256 and
// runs it, and holds no long-lived secret: the credential is typed at the script's prompt on the host.
import { REPO } from "../constants.ts";
import { MACHINE_IMAGE_REF } from "../contract.ts";
import { SetupError } from "../errors.ts";
import type { CredentialKind } from "../state.ts";

export const CREDENTIAL_ENV: Record<CredentialKind, string> = {
  oauth: "CLAUDE_CODE_OAUTH_TOKEN",
  api_key: "ANTHROPIC_API_KEY",
};

/** The packaged install.sh and its SHA-256 (hex). */
export interface Installer {
  text: string;
  sha256: string;
}

export interface MachineEnv {
  routerUrl: string;
  enrollmentCode: string;
  credential: { kind: CredentialKind; value: string };
  credentialSetAt: number;
}

// The rules install.sh applies, checked here so a bad value fails before anything reaches the host.
const ROUTER_URL = /^https:\/\/[a-z0-9.-]+$/;
const ENROLL_CODE = /^lfe_[A-Za-z0-9_-]{43}$/;
const CREDENTIAL = /^[A-Za-z0-9_-]{20,}$/;
/** Also safe inside single quotes. */
const IMAGE_CHARS = /^[A-Za-z0-9._/:@-]+$/;
const SHA256_HEX = /^[0-9a-f]{64}$/;
const VERSION = /^[0-9A-Za-z.+-]+$/;

function check(ok: boolean, what: string): void {
  if (!ok) throw new SetupError("invalid_value", `Refusing to pass an unexpected ${what} to install.sh.`);
}

const checkImage = (image: string) => check(MACHINE_IMAGE_REF.test(image) && IMAGE_CHARS.test(image), "image reference");

/** KEY=VALUE lines for `--env-stdin`. */
export function machineEnvLines(e: MachineEnv): string[] {
  check(ROUTER_URL.test(e.routerUrl), "router URL");
  check(ENROLL_CODE.test(e.enrollmentCode), "enrollment code");
  check(CREDENTIAL.test(e.credential.value), "agent credential");
  check(Number.isSafeInteger(e.credentialSetAt) && e.credentialSetAt > 0, "credential time");
  return [
    `LUNAFOLD_ROUTER_URL=${e.routerUrl}`,
    `LUNAFOLD_ENROLL_CODE=${e.enrollmentCode}`,
    `${CREDENTIAL_ENV[e.credential.kind]}=${e.credential.value}`,
    `LUNAFOLD_AGENT_CREDENTIAL_SET_AT=${e.credentialSetAt}`,
  ];
}

/**
 * The script piped to `ssh -T -- <host> sh -s`: install.sh verbatim, then `lunafold_install`. With `env` (a first
 * install) it holds the secrets and must only ever travel on stdin; without it (an upgrade) it passes only `--image`
 * and install.sh keeps everything else from the host's earlier install.
 */
export function sshInstallStream(installer: Installer, image: string, env?: MachineEnv): string {
  checkImage(image);
  const script = installer.text.endsWith("\n") ? installer.text : `${installer.text}\n`;
  const call = `lunafold_install --image '${image}'`;
  const tail = env === undefined ? [call] : [`${call} --env-stdin <<'LUNAFOLD_ENV'`, ...machineEnvLines(env), "LUNAFOLD_ENV"];
  return `LUNAFOLD_INSTALL_DEFER=1\n${script}${tail.join("\n")}\n`;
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
