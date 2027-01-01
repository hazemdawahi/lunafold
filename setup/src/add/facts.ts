// What install.sh is sent over SSH, and what it answers (machine.md §6.1, §6.2). A server can answer anything: what is
// not in the tables is no answer, no line grows without a bound, and no text of a server reaches the screen as it came.
import { stripVTControlCharacters } from "node:util";
import { DEFAULTS } from "./io.ts";
import { DIR, ENDS, OUTCOMES, type Outcome } from "./words.ts";

// ---- what is sent -------------------------------------------------------------------------------------------------

/** A value inside single quotes. The rules of install.sh are narrower: this one only keeps a value a value. */
function quoted(value: string): string {
  if (!/^[A-Za-z0-9._:/@=-]+$/.test(value)) throw new Error("a value for the server has a character that no such value has");
  return `'${value}'`;
}

/** A script for `sh -s`: install.sh, which then only defines itself, and one line. A line that was cut off runs nothing. */
const withInstaller = (script: string, line: string): string => `LUNAFOLD_INSTALL_DEFER=1\n${script.trimEnd()}\n{ ${line}; }\n`;

export const lookScript = (script: string, hub: string, image: string): string =>
  withInstaller(script, `lunafold_install --check --router-url ${quoted(hub)} --image ${quoted(image)}`);

export interface Install {
  script: string;
  image: string;
  /** `KEY=VALUE`, secrets among them. */
  settings: string[];
  /** The owner agreed: install.sh may install or start Docker. */
  docker: boolean;
  /** `--gpu`: he agreed to NVIDIA's driver, or typed it. `--no-gpu`: the server's GPU is left alone (machine.md §7.9). */
  gpu?: boolean;
  /** Where sudo asks for a password: the agent whose sign-in opens in the same call, since sudo knows only its terminal. */
  signIn?: string;
  /** This computer is on the server's own network (machine.md §6.9). */
  atHome: boolean;
}
const options = ({ image, docker, gpu, atHome, signIn }: Install): string =>
  `--image ${quoted(image)} --env-stdin --report${docker ? " --install-docker" : ""}${gpu === undefined ? "" : gpu ? " --gpu" : " --no-gpu"}${atHome ? " --at-home" : ""}${signIn === undefined ? "" : ` --sign-in ${quoted(signIn)}`}`;
/** `printf` is a part of the shell, so the settings stand in no list of processes. */
const print = ({ settings }: Install): string => `printf '%s\\n' ${settings.map(quoted).join(" ")}`;

export const installScript = (i: Install): string => withInstaller(i.script, `${print(i)} | lunafold_install ${options(i)}`);

/** For a server whose sudo asks for a password: install.sh and the settings as files there, for `installCommand`. */
export function filesScript(i: Install): string {
  const end = "LUNAFOLD_INSTALL_SH";
  return [
    "umask 077",
    `mkdir -p ${DIR} && rm -f ${DIR}/install.sh ${DIR}/install.env && cat > ${DIR}/install.sh << '${end}' && ${print(i)} > ${DIR}/install.env`,
    i.script.trimEnd(),
    end,
    "",
  ].join("\n");
}
/** The file with the settings is gone before anything is asked. */
export const installCommand = (i: Install): string =>
  `sh -c '{ rm -f ${DIR}/install.env; sh ${DIR}/install.sh ${options(i).replaceAll("'", "")}; } < ${DIR}/install.env'`;

// ---- what comes back ----------------------------------------------------------------------------------------------

const TEXT = /^[A-Za-z0-9 ._()/+:@-]*$/;
const NO_TEXT = /[^A-Za-z0-9 ._()/+:@-]/g;
const NUMBER = /^\d{0,15}$/;
/** These two stand inside a sentence of ours, so they have no blank. */
const NAME = new RegExp(`^[A-Za-z0-9_-]{0,${DEFAULTS.deviceNameMaxChars}}$`);
const ADDRESS = /^[A-Za-z0-9._:/-]*$/;
/** The table of §6.2: what each key can be. An empty value means that the server does not know. */
const KEYS = {
  check: /^1$/,
  os: TEXT,
  arch: /^(amd64|arm64|other)?$/,
  system: TEXT,
  family: /^(apt|fedora|amazon|redhat|suse|arch|alpine|other)?$/,
  hostname: NAME,
  cpus: NUMBER,
  memory_mb: NUMBER,
  disk_free_mb: NUMBER,
  root: /^(yes|sudo|password|no)?$/,
  docker: /^(ok|sudo|refused|stopped|missing|impossible|snap|rootless|podman|desktop)?$/,
  hub: /^(yes|no|unknown)?$/,
  registry: /^(yes|no|unknown)?$/,
  clock_off_s: NUMBER,
  image: /^(yes|no|unknown)?$/,
  container: /^(running|older|stopped|none|unknown)?$/,
  files: /^(yes|no)?$/,
  volumes: /^(yes|no|unknown)?$/,
  version: TEXT,
  hub_there: ADDRESS,
  who: /^(connecting|waits|asks|connected|refused|expired)?$/,
  device: TEXT,
  busy: /^(yes|no)?$/,
  home_ip: ADDRESS,
  home_gateway: ADDRESS,
  at_home: /^(yes|no)?$/,
  notes: TEXT,
  outcome: TEXT,
  end: /^1$/,
} as const;
/** The answer to the look: every key of the table, empty where the server did not say it. */
export type Look = Record<Exclude<keyof typeof KEYS, "outcome">, string> & { outcome: Outcome };

/** Cuts what comes into lines. `rest` hears of the line that has not ended yet. */
function inLines(line: (line: string) => void, rest?: (line: string) => void): (text: string) => void {
  let open = "";
  return (text) => {
    const lines = (open + text).split("\n");
    open = (lines.pop() ?? "").slice(0, DEFAULTS.addLineMaxChars);
    for (const l of lines) line(l.slice(0, DEFAULTS.addLineMaxChars).replace(/\r$/, ""));
    if (open !== "") rest?.(open);
  };
}

/** Reads the answer to the look. */
export function lookReader(): { read(text: string): boolean; look(): Look | null } {
  const facts = new Map<string, string>();
  let size = 0;
  const line = inLines((l) => {
    const [, key, value] = /^([a-z_]+)=(.*)$/s.exec(l) ?? [];
    // A login may print text of its own before the first line.
    if (key === undefined || value === undefined || facts.has("end") || (!facts.has("check") && key !== "check")) return;
    if (!facts.has(key)) facts.set(key, value);
  });
  return {
    /** true: the answer is there, or it is none. */
    read(text) {
      size += Buffer.byteLength(text);
      line(text);
      return facts.has("end") || size > DEFAULTS.addReplyMaxBytes;
    },
    look() {
      if (!facts.has("end")) return null;
      const look: Record<string, string> = {};
      for (const [key, form] of Object.entries(KEYS)) {
        const value = facts.get(key) ?? "";
        if (value.length > DEFAULTS.serverTextMaxChars || !form.test(value)) return null;
        look[key] = value;
      }
      return Object.hasOwn(OUTCOMES, look.outcome ?? "") ? (look as Look) : null;
    },
  };
}

/** The command that reads gpu.sh from its stdin. gpu.sh runs from its last line, so one that was cut off runs nothing. */
export const GPU_LOOK = "sh -s -- look";
/** Of `gpu.sh look` (§7.1): whether there is a GPU, and whether NVIDIA's driver is what is missing. */
export interface Gpu {
  there: boolean;
  driver: boolean;
}

/** Reads the answer of `gpu.sh look`. `gpu_line` is its last line. */
export function gpuReader(): { read(text: string): boolean; gpu(): Gpu | null } {
  const facts = new Map<string, string>();
  let size = 0;
  const line = inLines((l) => {
    const [, key, value] = /^(gpu_state|gpu_needs|gpu_line)=(.*)$/s.exec(l) ?? [];
    if (key !== undefined && value !== undefined && !facts.has(key)) facts.set(key, value);
  });
  return {
    read(text) {
      size += Buffer.byteLength(text);
      line(text);
      return facts.has("gpu_line") || size > DEFAULTS.addReplyMaxBytes;
    },
    gpu() {
      const [state, needs] = [facts.get("gpu_state") ?? "", facts.get("gpu_needs") ?? ""];
      if (!facts.has("gpu_line") || !/^[a-z_]{1,40}$/.test(state) || !/^(driver|toolkit|driver toolkit)?$/.test(needs)) return null;
      return { there: state !== "none", driver: needs.startsWith("driver") };
    },
  };
}

export type End = keyof typeof ENDS | Outcome;
/** What `--report` says, as it comes. */
export interface Report {
  step(name: string): void;
  /** A line of another program. */
  program(text: string): void;
  /** Between `step=password` and the next step: what sudo asks, as it comes. */
  password(text: string): void;
  /** The server is in the hub as `device`, and its sign-in opens in this call. false: not on this one. */
  signIn(device: string): boolean;
  /** What that sign-in shows, as it is: it has the terminal until the call ends. */
  screen(text: string): void;
}

const OURS = ["step=", "device=", "who=", "reason=", "outcome=", "sign_in="];

/** Reads an install along. `opens`: a sign-in can follow its outcome. */
export function reportReader(tell: Report, secrets: string[], opens = false) {
  const said = { lines: 0, device: "", who: "", reason: "", end: undefined as End | undefined };
  let asks = false;
  let screen = false;
  /** How much of the line that has not ended was passed on. */
  let passed = 0;
  const pass = (line: string) => {
    tell.password(cleaned(line.slice(passed), secrets, /(?![\n\r\b])\p{C}/gu));
    passed = line.length;
  };
  const read = inLines(
    (line) => {
      if (screen) return tell.screen(`${line}\r\n`);
      const [, key, value = ""] = /^(step|device|who|reason|outcome|sign_in)=(.*)$/s.exec(line) ?? [];
      // While install.sh only looks, nothing goes on there without its caller.
      if (key === "step" ? value !== "look" : line.startsWith("> ")) said.lines++;
      if (key === "step") {
        asks = value === "password";
        tell.step(value);
      } else if (key === "device") said.device = value;
      else if (key === "who") said.who = value;
      else if (key === "reason") said.reason = reasonThere(value, secrets);
      else if (key === "outcome") {
        if (Object.hasOwn(ENDS, value) || Object.hasOwn(OUTCOMES, value)) said.end ??= value as End;
      } else if (key === "sign_in") opens = screen = opens && said.end !== undefined && tell.signIn(said.device);
      else if (asks) pass(`${line}\r\n`);
      else if (line.startsWith("> ")) tell.program(cleaned(line.slice(2), secrets));
      passed = 0;
    },
    (open) => {
      if (screen) return tell.screen(open);
      // What may become a line of ours waits for its end.
      if (asks && !OURS.some((word) => word.startsWith(open) || open.startsWith(word))) pass(open);
    },
  );
  return {
    said,
    /** true: the last word is there. */
    read(text: string): boolean {
      if (screen) tell.screen(text);
      else read(text);
      return said.end !== undefined && !opens;
    },
  };
}

/** One line of a server without anything that steers a terminal, and without a secret that it was sent. */
export function cleaned(text: string, secrets: string[] = [], steers = /\p{C}/gu): string {
  let shown = stripVTControlCharacters(text).replace(steers, "");
  for (const secret of secrets) shown = shown.replaceAll(secret, "(hidden)");
  return shown;
}

/** Words of a server or of a program inside a sentence of ours: cut, and without their full stop. */
export function plainWords(text: string, secrets: string[] = []): string {
  return cleaned(text.replace(/\s+/g, " "), secrets).trim().slice(0, DEFAULTS.serverTextMaxChars).replace(/[.\s]+$/, "");
}

/** Why something failed on the server, in its words: with the characters of §6.2 alone. */
export const reasonThere = (text: string, secrets: string[]): string => plainWords(cleaned(text).replace(NO_TEXT, ""), secrets);
