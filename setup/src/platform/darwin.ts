// macOS: launchd runs the background program, and the Keychain holds this computer's key.
import { dirname, join } from "node:path";
import { LAUNCHD_LABEL } from "../constants.ts";
import { KEYCHAIN } from "../constants-keychain.ts";
import { agentDirs, buildPlist } from "../lib/launchd-plist.ts";
import { archiveName } from "../lib/release.ts";
import type { Platform } from "./index.ts";
import { quit } from "./linux.ts";

export const darwin: Platform = {
  os: "darwin",
  thisComputer: "this Mac",
  tokenPlace: "the Keychain",

  async line(io) {
    const { stdout } = await io.exec.run("/usr/bin/sw_vers", ["-productVersion"], { reads: true });
    return `This Mac: ${`macOS ${stdout}`.trim()}, ${io.sys.arch === "arm64" ? "Apple silicon" : "Intel"}`;
  },

  setsUp(sys) {
    // release.yml builds the laptop binary for macOS 13 (MACOSX_DEPLOYMENT_TARGET 13.0), which is Darwin 22.
    if (Number.parseInt(sys.osRelease, 10) >= 22) return null;
    return {
      what: `Lunafold needs macOS 13 (Ventura) or later; this Mac runs an older macOS (Darwin ${sys.osRelease}).`,
      fix: "Update macOS (Software Update), then run setup again.",
    };
  },

  archive: (version, arch) => archiveName(version, "darwin", arch),
  programs: ["lunafold"],

  display: () => true,
  open: async (exec, link) => (await exec.run("/usr/bin/open", [link])).code === 0,
  // `open` takes a link only as an argument. A string of JSON is one of AppleScript too.
  openSecret: async ({ exec }, link) => (await exec.run("/usr/bin/osascript", ["-"], { stdin: `open location ${JSON.stringify(link)}\n` })).code === 0,

  startsIt: (_, paths) => paths.plist,

  async service(ctx) {
    const { io, paths } = ctx;
    const running = () => io.launchd.runs(LAUNCHD_LABEL);
    // `lunafold daemon start` starts it without launchd where launchd does not take the order, and launchd does not end that one (D-1582).
    const stop = async (): Promise<void> => {
      await io.launchd.bootout(LAUNCHD_LABEL);
      if ((await io.fs.lstat(join(paths.dir, "run", "daemon.sock"))) !== null) await quit(ctx);
    };
    return {
      async install(path) {
        const plist = buildPlist({
          binary: paths.bin,
          logsDir: paths.logsDir,
          home: io.sys.home,
          path,
          env: agentDirs(io.sys.env),
        });
        await io.fs.mkdir(paths.logsDir, 0o700);
        await io.fs.mkdir(dirname(paths.plist));
        if ((await io.fs.readText(paths.plist)) === plist) return false;
        await io.fs.writeFileAtomic(paths.plist, plist, 0o644);
        return true;
      },
      async start() {
        if (!(await running())) await io.launchd.bootstrap(paths.plist);
      },
      async restart() {
        await stop();
        await io.launchd.bootstrap(paths.plist);
      },
      stop,
      async remove() {
        await stop();
        await io.fs.remove(paths.plist);
      },
      running,
      startsAtLogin: async () => true,
    };
  },

  async lastWords() {
    // launchd keeps it running.
  },

  keyStays: (_, agents) => [
    "This Mac's key stays in the Keychain. To delete it:",
    `  security delete-generic-password -s ${KEYCHAIN.service} -a ${KEYCHAIN.deviceTokenAccount}`,
    ...(agents ? [`Any key that you gave an agent is there too: in Keychain Access, delete the other entries named ${KEYCHAIN.service}.`] : []),
  ],

  async watches() {
    // FSEvents watches a whole tree at once.
  },
};
