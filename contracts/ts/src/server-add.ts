// Adding a server: what the owner agrees to before anything of his server changes, and the line for a server without SSH
// (machine.md §6.6, §6.8). Setup prints the same words that the web app shows. A module of its own: only what adds a
// server carries it.
import { PROJECT_URL, type EnrollmentCode, type Semver, type Sha256 } from "./index.ts";
import { MACHINE_IMAGE_REF } from "./machine-provider.ts";

/**
 * What of the server itself changes: Docker is installed, a Docker that stands still is started, or NVIDIA's driver is
 * installed. Lunafold's own folder and container are no part: where only they come, nobody is asked. The line of the web
 * app names all three, since nobody has looked at that server yet.
 */
export type AgreementPart = "docker_install" | "docker_start" | "gpu_driver";

export interface Agreement {
  /** What stands in front of the owner: at most `agreementWordsMax` words for every list of parts. */
  sentence: string;
  /** Behind `?`: every change, a line each. */
  changes: string[];
}

/**
 * The one agreement of an add, or null when the server itself does not change. `server` is its name; null for the line of
 * the web app, which nobody has pasted yet. `address` is the one ssh connects to: a machine in a private network has no
 * bill.
 */
export function agreement(parts: readonly AgreementPart[], server: string | null, address?: string): Agreement | null {
  const install = parts.includes("docker_install");
  const start = parts.includes("docker_start");
  const driver = parts.includes("gpu_driver");
  if (!install && !start && !driver) return null;
  const missing = driver ? ", and NVIDIA's driver if its GPU has none" : "";
  const does = install
    ? server === null
      ? `Lunafold sets up Docker on your server if it is missing${start ? " or stopped" : ""}${missing}.`
      : `Lunafold sets up Docker${driver ? " and NVIDIA's driver" : ""} on ${server}.`
    : start
      ? server !== null && driver
        ? `Lunafold starts Docker and adds NVIDIA's driver on ${server}.`
        : `Lunafold starts Docker on ${server ?? "your server"}, now and at every boot${missing}.`
      : `Lunafold sets up NVIDIA's driver on ${server ?? "your server if its GPU has none"}.`;
  const license = driver ? " You accept NVIDIA's license, and one restart if needed." : "";
  const bill = address !== undefined && isPrivateAddress(address) ? "" : ` Your provider bills ${server === null ? "that" : "this"} server.`;
  return {
    sentence: does + license + bill,
    changes: [
      ...(install
        ? [
            "Docker comes from the system's own packages (docker.io and what it needs), never from a script or another source.",
            "Docker starts at every boot and adds its own rules to the server's firewall.",
          ]
        : []),
      ...(start ? [`${install ? "A Docker that is there already" : "Docker is there already. It"} starts now, and at every boot from now on.`] : []),
      ...(driver
        ? [
            "NVIDIA's driver comes signed from Ubuntu, with a newer Ubuntu kernel if it needs one, and NVIDIA's Container Toolkit from NVIDIA.",
            "Lunafold restarts the server by itself only while it is new and nothing else runs there. Else you pick the moment.",
            "The driver and the toolkit stay when Lunafold goes. /var/lib/lunafold/gpu/changes.txt on the server says how to undo them.",
          ]
        : []),
      "Lunafold runs inside Docker, with its settings in ~/.lunafold and its data in three Docker volumes.",
      "No user of the server gets new rights: nobody joins the docker group.",
      "When Lunafold goes, Docker stays.",
      "Lunafold never creates, resizes or deletes a server.",
    ],
  };
}

export { SERVER_ADDRESS } from "./index.ts";

/** Whether `[user@]host` is a machine in a private network or at home, which nobody bills. */
export function isPrivateAddress(address: string): boolean {
  const host = address
    .slice(address.lastIndexOf("@") + 1)
    .replace(/^\[(.*)\]$/, "$1")
    .replace(/%.*$/, "")
    .toLowerCase();
  if (host.includes(":")) return host === "::1" || /^f[cd][0-9a-f]{2}:/.test(host) || /^fe[89ab][0-9a-f]:/.test(host);
  const ip = /^(\d{1,3})\.(\d{1,3})\.\d{1,3}\.\d{1,3}$/.exec(host);
  if (ip === null) return host === "localhost" || /\.(local|lan|home\.arpa)$/.test(host);
  const [a, b] = [Number(ip[1]), Number(ip[2])];
  if (a === 172) return b >= 16 && b <= 31;
  if (a === 100) return b >= 64 && b <= 127;
  return a === 10 || a === 127 || (a === 192 && b === 168) || (a === 169 && b === 254);
}

export interface PastedLineArgs {
  /** The release whose install.sh the line downloads; a hub from a checkout has none. */
  version: Semver;
  /** SHA-256 of that install.sh (`LUNAFOLD_INSTALL_SHA256`). */
  sha256: Sha256 | undefined;
  /** The hub's origin. */
  hub: string;
  /** `LUNAFOLD_MACHINE_IMAGE`. */
  image: string | undefined;
  code: EnrollmentCode;
}

const RELEASE = /^(?!0\.0\.0(?:-|$))\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/;

/**
 * The line that a person pastes on the server, or null when this hub cannot offer one: a value that is missing or does
 * not have its form gives no line at all. The line downloads install.sh of that release from GitHub, runs it only when
 * its SHA-256 is the right one, and hands the code over in the environment of that script alone, where no list of
 * processes shows it. All of it runs in `sh`, because the person's own shell can be another one, such as fish.
 */
export function pastedLine(a: PastedLineArgs): string | null {
  if (!RELEASE.test(a.version) || a.sha256 === undefined || !/^[0-9a-f]{64}$/.test(a.sha256)) return null;
  if (a.image === undefined || !MACHINE_IMAGE_REF.test(a.image) || !/^[A-Za-z0-9._/:@-]+$/.test(a.image)) return null;
  if (!/^https:\/\/[a-z0-9.-]+$/.test(a.hub) || !/^lfe_[A-Za-z0-9_-]{43}$/.test(a.code)) return null;
  const url = `${PROJECT_URL.replace("//github.com/", "//raw.githubusercontent.com/")}/v${a.version}/deploy/install.sh`;
  return (
    `LUNAFOLD_ENROLL_CODE=${a.code} sh -c 'c=$LUNAFOLD_ENROLL_CODE; unset LUNAFOLD_ENROLL_CODE; ` +
    `f=$(mktemp) && u=${url} && { curl -fsSL "$u" -o "$f" || wget -qO "$f" "$u"; } 2>/dev/null; ` +
    `if [ "$(sha256sum "$f" | cut -d" " -f1)" = "${a.sha256}" ]; ` +
    `then trap : 1 2; LUNAFOLD_ENROLL_CODE=$c sh "$f" --router-url ${a.hub} --image "${a.image}" --install-docker --gpu; ` +
    `else echo "x   install.sh did not arrive whole. This server needs curl and the internet." >&2; fi; rm -f "$f"'`
  );
}
