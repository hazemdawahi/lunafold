// Every word that `npx lunafold add` says. The tables are those of machine.md §6.3, §6.4 and §6.7, word for word, and a
// test compares them.
import type { Look } from "./facts.ts";
import { DEFAULTS } from "./io.ts";

/** Where install.sh keeps its files, for the shell of the server. */
export const DIR = "~/.lunafold";

/** `{name}` and its like are filled in by `fill`. */
export interface Row {
  line: string;
  /** Stands alone on the line under it. */
  command?: string;
}

/** What follows from the look. `next`: `stop` ends the add, `wait` looks again, `sign-in` has nothing to install. */
export const OUTCOMES = {
  not_linux: { line: "This is not a Linux server. Take one with Linux and a 64 bit x86 or ARM processor.", next: "stop" },
  wrong_cpu: {
    line: "This system is not a 64 bit x86 or ARM one. Put a 64 bit system on the server, or take another server.",
    next: "stop",
  },
  busy: { line: "A setup is still at work on this server. This one waits for it.", next: "wait" },
  other_hub: {
    line: "This server belongs to another hub, {hub_there}. To move it to yours, run this first. It deletes the Lunafold there, with its files and sign-ins:",
    command: "sudo docker stop -t 30 {container}; sudo docker rm {container}; sudo docker volume rm -f {volumes}; rm {dir}/machine.env {dir}/compose.yaml",
    next: "stop",
  },
  connected: { line: "Lunafold runs here and is connected to your hub.", next: "sign-in" },
  docker_impossible: {
    line: "This server shares its system with others, so Docker cannot run on it. Take a server with a Linux system of its own.",
    next: "stop",
  },
  docker_snap: {
    line: "Docker is here as a snap, which cannot read Lunafold's settings. Add the server again after this, which removes that Docker and everything in it:",
    command: "sudo snap remove docker",
    next: "stop",
  },
  docker_rootless: {
    line: "This user's Docker runs without root and can end when the user signs out. Add the server with another user, such as root.",
    next: "stop",
  },
  docker_podman: {
    line: "The docker command here is Podman's, which does not start Lunafold again after a restart. Remove the package podman-docker, then add the server again.",
    next: "stop",
  },
  docker_desktop: {
    line: "Docker Desktop ends when its user signs out. Put Docker Engine on this server instead, then add it again:",
    command: "https://docs.docker.com/engine/install/",
    next: "stop",
  },
  no_root: {
    line: "This user may not use Docker here and cannot become root. Add the server with root, or with a user who may use sudo.",
    next: "stop",
  },
  clock_wrong: {
    line: "This server's clock is wrong, so its secure connections fail. Set it with this, then add the server again:",
    command: "sudo timedatectl set-ntp true",
    next: "stop",
  },
  no_hub: { line: "This server cannot reach your hub, {hub}. Let it open connections to port 443, then add it again.", next: "stop" },
  no_registry: {
    line: "This server cannot reach {registry}, where Lunafold comes from. It needs an IPv4 address and port 443.",
    next: "stop",
  },
  disk_full: {
    line: "Only {disk} GB are free on this server, and Lunafold needs {min}. Free some space or take a bigger disk, then add it again.",
    next: "stop",
  },
  other_user: { line: "Another user of this server set up Lunafold here. Add the server with that user.", next: "stop" },
  leftover: {
    line: "This server has the files and sign-ins of an earlier Lunafold, and nothing says of which hub. Add the server again after this, which deletes them:",
    command: "sudo docker volume rm -f {volumes}",
    next: "stop",
  },
  docker_missing: { line: "Docker is missing.", next: "install" },
  docker_by_hand: { line: "Docker is missing. This installs it:", next: "wait" },
  docker_stopped: { line: "Docker is here but does not run.", next: "install" },
  docker_password: { line: "Docker is here. sudo asks for your password to use it.", next: "install" },
  older: { line: "Lunafold here is an older version.", next: "install" },
  stopped: { line: "Lunafold is here but does not run.", next: "install" },
  not_connected: { line: "Lunafold is here. This connects it to your hub.", next: "install" },
  ready: { line: "Ready for Lunafold.", next: "install" },
} satisfies Record<string, Row & { next: "stop" | "wait" | "install" | "sign-in" }>;
export type Outcome = keyof typeof OUTCOMES;

/** How a system gets Docker where install.sh does not install it. */
const FAMILIES: Record<string, string> = {
  apt: "sudo apt-get update && sudo apt-get install -y docker.io",
  fedora: "sudo dnf install -y moby-engine && sudo systemctl enable --now docker",
  amazon: "sudo yum install -y docker && sudo systemctl enable --now docker",
  redhat:
    "sudo dnf install -y dnf-plugins-core && sudo dnf config-manager --add-repo https://download.docker.com/linux/rhel/docker-ce.repo && sudo dnf install -y docker-ce && sudo systemctl enable --now docker",
  suse: "sudo zypper --non-interactive install docker && sudo systemctl enable --now docker",
  arch: "sudo pacman -S --noconfirm docker && sudo systemctl enable --now docker",
  alpine: "sudo setup-apkrepos -o; sudo apk add docker && sudo rc-update add docker default && sudo rc-service docker start",
  other: "https://docs.docker.com/engine/install/",
};

/** They stop nothing and are told once, before an install. */
const NOTES: Record<string, string> = {
  low_disk: "{disk} GB are free. That is enough to start, but little for big projects.",
  low_memory: "This server has {memory} GB of memory. Big jobs may need more.",
  sudo_password: "sudo on this server asks for your password.",
  docker_at_boot: "Docker does not start with this server, so Lunafold is away after a restart. As root, systemctl enable docker changes that.",
};

/** How an install ended. */
export const ENDS = {
  done: { line: "Lunafold runs on this server." },
  sudo_again: { line: "sudo on this server asks for the password each time, which this setup cannot answer. Add the server with root." },
  docker_conflict: {
    line: "Installing Docker would change other packages here, so nothing was installed. Install Docker yourself, then add the server again:",
    command: "https://docs.docker.com/engine/install/",
  },
  docker_failed: {
    line: "Docker could not be installed: {reason}. Try it yourself, then add the server again:",
    command: "sudo apt-get install docker.io",
  },
  docker_dead: { line: "Docker is installed but does not start. This shows why:", command: "sudo journalctl -u docker -n 20 --no-pager" },
  image_failed: { line: "The download of Lunafold stopped: {reason}. Add the server again to go on." },
  files_failed: { line: "Lunafold cannot write its settings to {dir}: {reason}. Repair that, then add the server again." },
  start_failed: { line: "Lunafold did not start: {reason}. This shows more:", command: "sudo docker logs --tail 20 {container}" },
  line_over: { line: "This line does not work any more. To add this server, type on your computer:", command: "npx lunafold add user@server" },
  refused: { line: "This server was not let in. To try again, type on your computer:", command: "npx lunafold add user@server" },
  expired: { line: "The hour of this line is over. To add this server, type on your computer:", command: "npx lunafold add user@server" },
  job_runs: {
    line: "A job runs or waits on this server, and an update would end it. Add the server again when it has ended. This shows your jobs, on your computer:",
    command: "lunafold jobs",
  },
  old_work: {
    line: "This server has the early version of Lunafold, and an update would delete its folder /work. Nothing changed. Add the server again after this, which saves that folder and takes the early version away:",
    command: "sudo docker stop -t 30 {container} && sudo docker cp {container}:/work old-work && sudo docker rm {container}",
  },
} satisfies Record<string, Row>;

/** The ends of an add where no outcome says more. */
export const STOPS = {
  not_set_up: { line: "This computer is not connected to a hub yet. Run this first:", command: "npx lunafold init" },
  old_program: {
    line: "Lunafold on this computer is an older version. Run this, then add the server again:",
    command: "npx lunafold init",
  },
  hub_too_old: { line: "Your hub is an older version. Run this, then add the server again:", command: "npx lunafold init" },
  hub_away: { line: "This computer cannot reach your hub. Check its internet, then add the server again." },
  hub_refused: { line: "Your hub did not take this server: {reason}." },
  key_lost: { line: "Your hub knows {server}, but this server lost its key. Remove it with `lunafold remove {quoted}`, then add it again." },
  no_name: { line: "There is no server named {typed}. Check the name, then add the server again." },
  no_reply: { line: "{typed} does not answer. Check that it is on and lets SSH in, then add it again." },
  ssh_closed: { line: "{typed} is on, but SSH does not run there. When this works, add the server again:", command: "ssh {address}" },
  not_let_in: { line: "{typed} does not let {user} in. When this works, add the server again:", command: "ssh {address}" },
  no_ssh: { line: "This computer cannot connect to {address}. When this works, add the server again:", command: "ssh {address}" },
  other_key: {
    line: "{address} shows another key than last time. If you made this server new, run this, then add it again:",
    command: "ssh-keygen -R '{host}'",
  },
  no_answer: { line: "{address} answers, but not as a server does. This must print Linux:", command: "ssh {address} uname" },
  lost: { line: "The connection to {name} was lost. The setup goes on there. Add the server again to see how it ended." },
  no_room: {
    line: "{name} has too little room: your projects are {size}, and it has {free} free, of which Lunafold fills at most {most} %. Free some space or take a bigger disk, then add it again.",
  },
  not_online: {
    line: "{name} is set up, but your hub does not show it yet. This shows why:",
    command: "ssh -t {address} 'sudo docker logs --tail 20 {container}'",
  },
  not_agreed: { line: "Nothing changed on {name}." },
  needs_yes: { line: "This needs your yes, and there is no terminal to say it on. Add --yes to the command." },
  setup_running: { line: "Another setup is at work in another window. Let it finish, then add the server again." },
  no_password: {
    line: "sudo on {name} asks for a password, and there is no terminal to type it on. Run this in a terminal, or add the server with root.",
  },
  half_way: { line: "The setup on {name} stopped half way. Add the server again to go on from there." },
  waited_long: { line: "This add waited an hour for {name} and ends here. Add the server again to go on from there." },
  no_key: { line: "There is no key in {env}, and no terminal to paste one on. Set {env}, then add the server again." },
  bad_key: { line: "{env} is not an API key from {maker}, which starts with {prefix}. Lunafold takes no token of a sign-in." },
  failed_here: { line: "This computer could not go on: {reason}. Repair that, then add the server again." },
} satisfies Record<string, Row>;
export type Stop = keyof typeof STOPS;

/** What goes on, and about how long it takes. A small window leaves out the second sentence. */
export const WAITS = {
  hub: "Asking your hub, a few seconds",
  connect: "Connecting to {name}, a few seconds",
  look: "Looking at {name}, a few seconds",
  busy: "Waiting for the setup on {name}. This takes about 2 min",
  docker_by_hand: "Waiting for Docker on {name}. This goes on by itself",
  prepare: "Preparing {name}, a few seconds",
  docker_install: "Setting up Docker on {name}. This takes about 1 min",
  docker_start: "Starting Docker on {name}, a few seconds",
  image: "Downloading Lunafold to {name}. This takes about 1 min",
  start: "Starting Lunafold on {name}, a few seconds",
  lost: "Reaching {name} again. The connection was lost",
  online: "Waiting for {name} in your hub. This takes about 1 min",
  sign_in: "Waiting for your hub to see the sign-in, a few seconds",
  gpu: "Setting up the GPU on {name}. This takes about 5 min",
  gpu_quiet: "The GPU on {name} works. Jobs get it once nothing runs there",
  gpu_restart: "Restarting {name} for its GPU. This takes about 2 min",
};

/** Ctrl-C: what is so on the server at that moment. */
export const LEFT = {
  untouched: "Stopped. Nothing changed on {name}. The same command starts again.",
  working: "Stopped here. What has begun on {name} goes on there. The same command shows how it ended.",
  installed: "Stopped. Lunafold runs on {name} and connects to your hub by itself. The same command goes on from there.",
  connected: "Stopped. {name} is connected to your hub. The same command does the rest.",
};

export const SAYS = {
  agree: "Press Enter to go on, or type ? to see every change.",
  agree_again: "Press Enter to go on, or type no to stop.",
  agree_driver: "Press Enter to go on, no to leave the GPU alone, or ? to see every change.",
  no_driver: "{name} is added without its GPU. To set that up later:",
  no_gpu: "{name} has no NVIDIA or AMD GPU.",
  gpu_goes_on: "The GPU on {name} is not ready yet. Its setup goes on there. This shows how far it is:",
  docker_runs: "Docker runs on {name}.",
  connected: "{name} is connected to your hub.",
  /** A server that was made new and comes from another computer than before, or another one of that name. */
  second_name: "Your hub has {wished} already, and it is offline. This one is {name}.",
  big_files_stay: "Big files stay on the computer they are on: this server is reached through another one.",
  sign_in: "Sign in to {agent} on {name}",
  key: "Paste an API key from {maker} for {agent} on {name}. It does not show.",
  bad_paste: "That is not an API key from {maker}, which starts with {prefix}. Lunafold takes no token of a sign-in.",
  uses_key: "{agent} on {name} uses the API key ending in {last}.",
  uses_env_key: "{agent} on {name} uses the API key from {env}, ending in {last}.",
  /** The screen puts "Full moon: " before the first three, and its like before the fourth. */
  full: "{name} is connected, in {time}.",
  full_later: "{name} is connected.",
  nothing: "{name} is connected, and nothing is missing.",
  almost: "{name} is connected. One thing is left, the sign-in to {agent}. This opens it:",
  projects: "Your projects are on their way there.",
  /** Its command is LIST. */
  next: "To see all your computers and servers:",
};

/** What lists the person's computers and servers, and how far the GPU of one is. */
export const LIST = "lunafold machines";

export type Values = Record<string, string | undefined>;
/** A machine's name in a command that the person copies: no shell runs anything of it (D-1720). */
export const quoted = (name: string): string =>
  /^\w[\w.-]*$/.test(name) ? name : /^[^-"“”„'$\\!`%\p{C}][^"“”„'$\\!`%\p{C}]*$/u.test(name) ? `"${name}"` : "<machine>";

/** A value that nobody knows leaves its place, with the comma before it. */
export const fill = (text: string, values: Values): string =>
  text.replace(/(, )?\{(\w+)\}/g, (_, comma: string | undefined, key: string) => (values[key] ? `${comma ?? ""}${values[key]}` : ""));

const gb = (mb: string): number => Number(mb) / 1024;
/** What the lines of the tables name of a server. */
const ofServer = (look: Look | null): Values => ({
  dir: DIR,
  container: "lunafold-machine",
  volumes: "lunafold-data lunafold-home lunafold-users lunafold-work",
  min: String(DEFAULTS.serverDiskMinMb / 1024),
  ...(look !== null && { disk: String(Math.floor(gb(look.disk_free_mb))), memory: String(Math.ceil(gb(look.memory_mb))), hub_there: look.hub_there }),
});

/**
 * A row as it stands on the screen. Its command is one for the user of `address`: without `sudo` for root, and before
 * docker where Docker answers him. A command for the server (`there`) runs from the terminal that the owner is at; a link
 * and Lunafold's own commands are for this computer already.
 */
export function told(row: Row, values: Values, look: Look | null, there: boolean): Row {
  const all = { reason: "it gave no reason", ...ofServer(look), ...values };
  const line = fill(row.line, all);
  if (row.command === undefined) return { line };
  let command = fill(row.command, all);
  if (look?.root === "yes") command = command.replaceAll("sudo ", "");
  else if (look?.docker === "ok") command = command.replaceAll("sudo docker", "docker");
  return { line, command: there && !/^(https:\/\/|(npx )?lunafold )/.test(command) ? `ssh -t ${values.address} '${command}'` : command };
}

/** Docker is there and stands still, and nothing starts it but its owner. */
export const DOCKER_START = {
  line: "Docker is here but does not run. This starts it:",
  command: "sudo systemctl enable --now docker",
  alpine: "sudo rc-update add docker default && sudo rc-service docker start",
};

/** The row of an outcome; Docker by hand has the command of the server's own system. */
export function outcomeOf(look: Look, outcome: Outcome): Row & { next: string } {
  const row = OUTCOMES[outcome];
  if (outcome !== "docker_by_hand") return row;
  const { line, command, alpine } = DOCKER_START;
  if (look.docker === "stopped") return { ...row, line, command: look.family === "alpine" ? alpine : command };
  return { ...row, command: FAMILIES[look.family] ?? FAMILIES.other };
}

/** "build-box: Ubuntu 24.04, 4 CPUs, 8 GB memory.", without what the server did not say. */
export function serverLine(name: string, look: Look): string {
  const cpus = look.cpus === "" ? "" : `${look.cpus} ${look.cpus === "1" ? "CPU" : "CPUs"}`;
  const memory = look.memory_mb === "" ? "" : `${Math.ceil(gb(look.memory_mb))} GB memory`;
  const known = [look.system, cpus, memory].filter((part) => part !== "").join(", ");
  return known === "" ? `${name}:` : `${name}: ${known}.`;
}

export const notesOf = (look: Look): string[] =>
  look.notes.split(" ").flatMap((note) => (Object.hasOwn(NOTES, note) ? [fill(NOTES[note] ?? "", ofServer(look))] : []));

/** "2.1 GB", as the installed program says a size (statustext.Size). */
export function size(bytes: number): string {
  const mb = bytes / 1e6;
  if (mb < 999.5) return `${Math.max(Math.round(mb), 1)} MB`;
  const gb = mb / 1e3;
  return `${gb < 99.95 ? gb.toFixed(1) : Math.round(gb)} GB`;
}

/** "1 min 35 s" */
export function duration(ms: number): string {
  const s = Math.max(1, Math.round(ms / 1000));
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`;
}
