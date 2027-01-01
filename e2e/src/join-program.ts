// Setup as `npx lunafold` starts it, on a computer of the harness (new-computer.ts). Everything that it does on this
// computer is real. It cannot reach the owner's launchd, systemd, Cloudflare or npm: those calls go to the test instead.
import { execFileSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { connect } from "node:net";
import { dirname, join } from "node:path";
import { createInterface } from "node:readline";
import { pathToFileURL } from "node:url";
import { REPO } from "../../setup/src/constants.ts";
import { pathsFor, wranglerJs } from "../../setup/src/context.ts";
import { DEFAULTS, MACHINE_IMAGE } from "../../setup/src/contract.ts";
import type { CloudflareApi, Io, IoOptions, SignInOptions, Wrangler } from "../../setup/src/io/types.ts";
import { ACP_PACKAGE_DIR, ACP_VERSION } from "../../setup/src/lib/adapter.ts";
import { realIo } from "../../setup/src/io/real.ts";
import { archiveName, imageReference, RELEASE_TARGETS, SIGNED_TARGETS } from "../../setup/src/lib/release.ts";
import { sha256Hex } from "../../setup/src/lib/tokens.ts";
import { main } from "../../setup/src/main.ts";
import { packageRoot, packageVersion } from "../../setup/src/open-run.ts";
import { program, WINDOWS } from "./paths.ts";

const { npm, lunafold, routerUrl, origin, hubHost, asks: person, place, hostname, release, systemStartsIt } = JSON.parse(process.env.LUNAFOLD_E2E_JOIN ?? "") as {
  npm: string;
  lunafold: string;
  routerUrl: string;
  origin: string;
  /** The hub's own host with its port: the program signs for that one. */
  hubHost: string;
  /** The test itself answers what the program asks (NewComputer.person). */
  asks: boolean;
  /** Where the first computer's folder lies in its home folder (new-computer.ts). */
  place: string;
  hostname: string;
  /** A packed release (release.ts): its package runs, and its archive is what setup downloads. */
  release?: { root: string; archive: string };
  /** This machine is thrown away, and its own launchd or systemd runs the background program (service/computer.ts). */
  systemStartsIt: boolean;
};

/** The published package as npx has it, and the archive of the release that it names, with the program under test. */
const root = release?.root ?? join(npm, "package");
const archive = release?.archive ?? join(npm, "release.tar.gz");
function pack(): void {
  const version = packageVersion(packageRoot());
  rmSync(npm, { recursive: true, force: true });
  mkdirSync(join(root, "assets"), { recursive: true });
  cpSync(join(packageRoot(), "..", "machine", "acp"), join(root, "assets", "acp"), { recursive: true });
  cpSync(join(packageRoot(), "wrangler"), join(root, "assets", "wrangler"), { recursive: true });
  // On Windows a second one lies beside it: the same program without a console, for the start at sign-in.
  const programs = WINDOWS ? ["lunafold.exe", "lunafoldw.exe"] : ["lunafold"];
  for (const name of programs) cpSync(join(dirname(lunafold), name), join(npm, "bin", name));
  // Setup reads plain entries only: without that format and that variable the tar of macOS adds some of its own.
  const tar = WINDOWS ? join(process.env.SystemRoot ?? "C:\\Windows", "System32", "tar.exe") : "tar";
  execFileSync(tar, ["--format=ustar", "-czf", archive, "-C", join(npm, "bin"), ...programs], { env: { ...(WINDOWS ? process.env : { PATH: "/usr/bin:/bin" }), COPYFILE_DISABLE: "1" } });
  const sum = sha256Hex(readFileSync(archive));
  const digest = `sha256:${"0".repeat(64)}`; // no server is set up from it
  const digests = {
    schemaVersion: 1,
    version,
    repository: REPO,
    archives: Object.fromEntries([...RELEASE_TARGETS, ...SIGNED_TARGETS].map((t) => [archiveName(version, t.os, t.arch), sum])),
    image: { repository: MACHINE_IMAGE, tag: version, digest, reference: imageReference(version, digest) },
  };
  writeFileSync(join(root, "package.json"), JSON.stringify({ name: "lunafold", version }));
  writeFileSync(join(root, "release-digests.json"), JSON.stringify(digests));
}

let asked = 0;
const waiting = new Map<number, { resolve: (v: unknown) => void; reject: (e: Error) => void }>();
const answered = (m: { id: number; value?: unknown; error?: string }): void => {
  const it = waiting.get(m.id);
  waiting.delete(m.id);
  if (m.error === undefined) it?.resolve(m.value);
  else it?.reject(new Error(m.error));
};
/** In a console of Windows this program has no channel of node's: terminal-windows.ts has a line for it. */
const line = process.env.LUNAFOLD_E2E_LINE === undefined ? null : connect(Number(process.env.LUNAFOLD_E2E_LINE), "127.0.0.1");
if (line === null) process.on("message", answered);
else createInterface({ input: line }).on("line", (m) => answered(JSON.parse(m)));
/** The answer of the test. */
const outside = <T>(what: string, ...args: unknown[]): Promise<T> =>
  new Promise<T>((resolve, reject) => {
    const id = ++asked;
    waiting.set(id, { resolve: resolve as (v: unknown) => void, reject });
    if (line === null) process.send?.({ id, what, args });
    else line.write(`${JSON.stringify({ id, what, args })}\n`);
  });
/** Every method of `part` is one that the test answers. */
const outsideAll = <T extends object>(part: string): T =>
  new Proxy({} as T, { get: (_, name) => (...args: unknown[]) => outside(`${part}.${String(name)}`, ...args) });

/** Only `uninstall` asks something, whether to remove Lunafold, and the test means it. */
const leaves = process.argv[2] === "uninstall";
const question = (): Promise<never> => Promise.reject(new Error("join asked a question"));

function makeIo(version: string, options: IoOptions): Io {
  const io = realIo(version, options);
  const { exec, fs, sys } = io;
  const installed = join(sys.home, ".lunafold", "bin", program("lunafold"));
  const trust: Io["lunafold"]["trust"] = async (bin, call, asks) => {
    const said = await io.lunafold.trust(bin, call, "host" in asks ? { ...asks, host: hubHost } : asks);
    // The program reads the place from the first computer's folder on the signed list, /Users/ana/dev or /home/ana/dev. The
    // homes of the harness lie deep in the run's folder, so it cannot tell: this says it (app/internal/runtime/joining has a test).
    return call === "join" && said.ok && said.place === null ? { ...said, place } : said;
  };
  // The program asks the hub itself, and the address of the harness has a port that setup does not write (new-computer.ts, launch).
  const { config } = pathsFor(sys.home);
  const withPort = (): void => {
    if (existsSync(config)) writeFileSync(config, readFileSync(config, "utf8").replace(JSON.stringify(origin), JSON.stringify(routerUrl)));
  };
  const room: Io["look"]["room"] = async (bin, folder) => {
    const was = readFileSync(config, "utf8");
    withPort();
    return io.look.room(bin, folder).finally(() => writeFileSync(config, was));
  };
  return {
    ...io,
    look: { ...io.look, room },
    sys: { ...sys, hostname },
    // This disk can be nearly full, and `join` keeps a part of a disk free.
    fs: { ...fs, space: async () => ({ total: 1e12, free: 5e11 }) } as Io["fs"],
    exec: {
      ...exec,
      async run(cmd, args, opts) {
        // On a PC the program writes its start itself and Windows starts it: all of it is real there (D-860).
        if (WINDOWS || systemStartsIt) {
          if (/(^|\/)systemctl$/.test(cmd) || args[0] === "daemon") withPort(); // the system starts it, and no launch() of the test
          return exec.run(cmd, args, opts);
        }
        // Linux without a user manager: `lunafold daemon start` starts it.
        if (/(^|\/)(systemctl|loginctl|launchctl)$/.test(cmd)) return { code: 1, stdout: "", stderr: "" };
        if (cmd !== installed || args[0] !== "daemon") return exec.run(cmd, args, opts);
        await outside(`daemon.${args[1]}`);
        return { code: 0, stdout: "", stderr: "" };
      },
    },
    launchd: systemStartsIt ? { ...io.launchd, bootstrap: (plist) => (withPort(), io.launchd.bootstrap(plist)) } : {
      isLoaded: () => outside("daemon.running"),
      runs: () => outside("daemon.running"),
      bootstrap: () => outside("daemon.start"),
      bootout: () => outside("daemon.stop"),
    },
    // Two of the arguments of its sign-in are no data.
    wrangler: () => ({ ...outsideWrangler, version: async () => DEFAULTS.wranglerVersion, login: ({ permissions, way }: SignInOptions) => outside("wrangler.login", { permissions, way }) }),
    cloudflare: () => outsideAll<CloudflareApi>("cloudflare"),
    router: (url) => io.router(url === origin ? routerUrl : url),
    // The person of the test answers in a terminal of his own there (trust.ts), or in this one.
    lunafold: person ? { ...io.lunafold, trust: (_bin, call, asks) => outside("lunafold.trust", call, asks), waiting: async () => {} } : { ...io.lunafold, trust },
    downloader: { download: async () => new Uint8Array(readFileSync(archive)) },
    gh: { ...io.gh, available: async () => false },
    npm: {
      which: async () => "/npm-of-the-harness",
      // What `npm ci` leaves of Cloudflare's tool, which the test answers for, and of Claude's adapter. The sessions run the fake agent.
      async run(_args, { cwd }) {
        const { toolsDir } = pathsFor(sys.home);
        if (cwd.startsWith(toolsDir)) {
          const tool = wranglerJs({ toolsDir }, cwd);
          for (const dir of [dirname(tool), join(cwd, "node_modules", "@esbuild", "here")]) mkdirSync(dir, { recursive: true });
          writeFileSync(tool, "");
          return { code: 0, stdout: "", stderr: "" };
        }
        const dir = join(cwd, ACP_PACKAGE_DIR);
        mkdirSync(join(dir, "dist"), { recursive: true });
        writeFileSync(join(dir, "package.json"), JSON.stringify({ name: "@agentclientprotocol/claude-agent-acp", version: ACP_VERSION }));
        writeFileSync(join(dir, "dist", "index.js"), "");
        return { code: 0, stdout: "", stderr: "" };
      },
    },
    browser: { here: true, open: async () => false, openSecret: async () => false },
    // Somebody sits there, and `join` asks him nothing.
    prompt: { interactive: true, text: question, secret: question, confirm: leaves ? async () => true : question, select: question, pause: question },
  };
}
const outsideWrangler = Object.fromEntries(
  (["whoami", "logout", "authToken", "putSecrets", "deploy"] as const).map((name) => [name, (...args: unknown[]) => outside(`wrangler.${name}`, ...args)]),
) as unknown as Omit<Wrangler, "login" | "version">;

if (release === undefined) pack();
const setup = release === undefined ? main : ((await import(pathToFileURL(join(root, "dist", "main.js")).href)) as { main: typeof main }).main;
process.exit(await setup(process.argv.slice(2), { root, makeIo }));
