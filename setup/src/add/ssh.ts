// The one SSH connection of an add (machine.md §6.7). The first call opens it, and only there ssh may ask for a password
// or a passphrase. Every later call goes through it and can ask nothing.
import { hostOf } from "./args.ts";
import { type AddIo, DEFAULTS, type SshCall, type SshEnd } from "./io.ts";

const seconds = (ms: number): number => ms / 1000;

/** The server gets no agent, no key and no port of this computer, and a password for sudo can start with a `~`. */
const ALWAYS = [
  "-a",
  "-k",
  "-x",
  "-o",
  "ClearAllForwardings=yes",
  "-o",
  "RemoteCommand=none",
  "-o",
  `ConnectTimeout=${seconds(DEFAULTS.addConnectTimeoutMs)}`,
  "-o",
  `ServerAliveInterval=${seconds(DEFAULTS.addConnectTimeoutMs)}`,
  "-o",
  `ServerAliveCountMax=${DEFAULTS.addReconnectMax}`,
  "-o",
  "EscapeChar=none",
  "-o",
  "LogLevel=ERROR",
];
/** Below this a socket's path fits into the system's own field for it; ssh adds 17 characters while it makes the socket. */
const socketMax = (platform: string): number => (platform === "darwin" ? 103 : 107) - 17;

export type Opened = "open" | "no_ssh" | "other_key";
export interface Target {
  /** The host that ssh's configuration names for the address. */
  host: string;
  /** What the server's key is saved under: `[host]:port` for another port than 22. */
  known: string;
}

/** `heard` gets what ssh itself said, call by call. */
export function connection(io: AddIo, address: string, heard: (errors: string) => void) {
  let socket: string | null = null;
  /** A new server's key is saved without a question, but not where the owner's own configuration forbids it. */
  let newKeys = ["-o", "StrictHostKeyChecking=accept-new"];
  const shared = (path: string): string[] => ["-o", `ControlPath="${path.replaceAll("%", "%%")}"`];

  /** `asks`: the call that may ask on the owner's terminal. */
  async function call(command: string, { asks = false, ...how }: Omit<SshCall, "args"> & { asks?: boolean }): Promise<SshEnd> {
    const share = socket === null ? [] : ["-o", "ControlMaster=auto", "-o", `ControlPersist=${seconds(DEFAULTS.addShareIdleMs)}`, ...shared(socket)];
    const args = [how.terminal && !asks ? "-tt" : "-T", ...ALWAYS, ...newKeys, ...(asks ? [] : ["-o", "BatchMode=yes"]), ...share, "--", address, command];
    const end = await io.ssh({ ...how, args });
    heard(end.errors);
    return end;
  }

  return {
    async target(): Promise<Target> {
      const said = new Map<string, string>();
      let text = "";
      const read = (more: string) => ((text += more), text.length > DEFAULTS.addReplyMaxBytes);
      await io.ssh({ args: ["-G", "--", address], limitMs: DEFAULTS.addConnectTimeoutMs, onOutput: read });
      for (const line of text.split("\n")) said.set(line.split(" ", 1)[0] ?? "", line.slice(line.indexOf(" ") + 1).trim());
      const host = said.get("hostname") || hostOf(address);
      const port = said.get("port") ?? "22";
      if (said.get("stricthostkeychecking") === "true") newKeys = [];
      return { host, known: said.get("hostkeyalias") || (port === "22" ? host : `[${host}]:${port}`) };
    },

    /**
     * Without a question first, so that the screen can go on meanwhile; `asks` hears that ssh asks now, on the terminal.
     * A connection to share needs a path that fits: where it does not, each call has one of its own.
     */
    async open(asks: () => void): Promise<Opened> {
      const path = `${await io.sockets()}/${io.clock.now().toString(36)}`;
      if (Buffer.byteLength(path) <= socketMax(io.platform) && !/["\\]/.test(path)) socket = path;
      const quietly = () => call("true", { limitMs: DEFAULTS.addLookTimeoutMs });
      let end = await quietly();
      // Its limit was over: a night in between, for ssh has a shorter one of its own.
      if (end.status === null) end = await quietly();
      // Of a jump host that asked for something it says nothing at all.
      const mayAsk = end.errors.includes("Permission denied") || end.errors.trim() === "";
      if (end.status === 255 && mayAsk && io.terminal && socket !== null) {
        asks();
        end = await call("true", { asks: true, terminal: true, limitMs: DEFAULTS.addShareIdleMs });
      }
      // A key that the owner does not let in unknown is no other one than last time.
      const unknown = end.errors.includes("host key is known for");
      if (!unknown && /IDENTIFICATION HAS CHANGED|Host key verification failed/.test(end.errors)) return "other_key";
      return end.status === null || end.status === 255 ? "no_ssh" : "open";
    },

    call: (command: string, how: Omit<SshCall, "args">): Promise<SshEnd> => call(command, how),

    async close(): Promise<void> {
      if (socket !== null) await io.ssh({ args: ["-O", "exit", ...shared(socket), "--", address], limitMs: DEFAULTS.addLookAgainMs });
    },
  };
}
export type Connection = ReturnType<typeof connection>;
