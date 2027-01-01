// This computer: what differs between macOS and Linux, behind one interface. A step asks it and never the system's
// name. The one of Windows is in io/windows.ts, with what else setup asks there.
import type { Ctx, Paths } from "../context.ts";
import type { Arch, Os } from "../contract.ts";
import type { Exec, Fs, Io, Problem, Service, SystemInfo } from "../io/types.ts";
import { darwin } from "./darwin.ts";
import { linux } from "./linux.ts";
import { win32 } from "../io/windows.ts";

export interface Platform {
  /** Its name in a release archive, and in what this computer says of itself to the hub. */
  readonly os: Os;
  readonly thisComputer: "this Mac" | "this computer";
  /** Where this computer's key lies, as in "this computer's key in the Keychain". */
  readonly tokenPlace: "the Keychain" | "~/.lunafold" | "Windows Credential Manager";
  /** "This Mac: macOS 26.1, Apple silicon" */
  line(io: Io): Promise<string>;
  /** Why this computer cannot be set up; null: it can. */
  setsUp(sys: SystemInfo): Problem | null;
  /** The release archive that holds its program. */
  archive(version: string, arch: Arch): string;
  /** The files in that archive, and in ~/.lunafold/bin: the first is the command. */
  readonly programs: readonly [string, ...string[]];
  /** Whether it shows pages to the person at it. */
  display(env: SystemInfo["env"]): boolean;
  /** Opens a link in the person's browser; false: nothing took it. */
  open(exec: Exec, link: string): Promise<boolean>;
  /** The same without the link among a program's arguments, which every user of a computer can read while it runs. */
  openSecret(io: { exec: Exec; fs: Fs; home: string }, link: string): Promise<boolean>;
  /** The file that starts the background program. */
  startsIt(sys: SystemInfo, paths: Paths): string;
  /** The background program. On Linux it asks first whether the systemd user manager answers. */
  service(ctx: Ctx): Promise<Service>;
  /** What a first setup says under its last lines: when the background program does not run by itself. */
  lastWords(ctx: Ctx): Promise<void>;
  /** What uninstall says of this computer's key, which it leaves; `purged`: ~/.lunafold is gone. `agents`: they may have keys too. */
  keyStays(purged: boolean, agents: boolean): string[];
  /**
   * Warns when `folder` holds more folders than this computer may watch, with the one command that helps. `gets`: they are
   * still to come, and `n` is how many files there will be.
   */
  watches(io: Io, folder: string, n: number, how?: "has" | "gets"): Promise<void>;
}

/** Any other system is refused before something is asked of it (`checkPlatform`). */
export const platformOf = (io: { sys: Pick<SystemInfo, "platform"> }): Platform =>
  io.sys.platform === "darwin" ? darwin : io.sys.platform === "win32" ? win32 : linux;
