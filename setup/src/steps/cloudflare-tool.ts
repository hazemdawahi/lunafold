// Cloudflare's tool, wrangler (config.md §7, "Cloudflare's tool"; D-917 to D-921). It is not in setup's package, so that the
// first line comes at once: a run that needs Cloudflare installs it behind the screen, once for each version.
import { createHash } from "node:crypto";
import { join } from "node:path";
import { type Ctx, persist, wranglerJs } from "../context.ts";
import { DEFAULTS } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { appControlOn } from "../io/windows.ts";
import { INSTALL_MARKER, InstallError, installCause, isVersionName, removeLeftovers, treeKey } from "../lib/adapter.ts";
import { npmSettings } from "../lib/npm-settings.ts";
import { tilde } from "../lib/shell-path.ts";
import { platformOf } from "../platform/index.ts";
import type { Background, Job } from "../run/background.ts";
import { cleaned } from "../ui/look.ts";
import { making } from "./laptop.ts";
import { installTree, type NpmTree, partOf } from "./npm-tree.ts";

const VERSION = DEFAULTS.wranglerVersion;
/** What setup/wrangler/ holds (scripts/lock-wrangler.mjs), packed as assets/wrangler/. */
const FILES = ["package.json", "package-lock.json", "workerd/package.json", "workerd/index.js", "sharp/package.json"];
/** With what npm loads for this `wranglerVersion`: a new one has another size. */
const GETTING = "Getting Cloudflare's sign-in ready (17 MB)";
const NOT_LOADED = "Cloudflare's sign-in could not be loaded.";
const AGAIN = "run the same command again.";
/** npm itself lets 10 and then 60 seconds pass before it asks again. */
const PAUSES = `fetch-retry-mintimeout=${DEFAULTS.reconnectBaseMs}\nfetch-retry-factor=${DEFAULTS.reconnectFactor}\n`;

const rootOf = ({ paths }: Pick<Ctx, "paths">): string => join(paths.toolsDir, "wrangler");

/** The record alone says it, before anything is asked: no hub is made from here yet, or `--recover` takes one back. */
export const needsCloudflare = ({ opts, state }: Ctx): boolean => opts.recover || state.bootstrap === undefined || state.done.keychain === undefined;

/** Starts the load, or answers the one that runs. `cloudflareSignIn` waits for it, and all other calls come after that. */
export const loadTool = (behind: Background): Job<void> => behind.start("Cloudflare's tool", NOT_LOADED, cloudflareTool);

/** The load is over. A line says that it goes on, and none when it is over already. */
export async function toolLoaded({ io, session }: Ctx, load: Job<void>): Promise<void> {
  if (load.state() === "done") return load.result();
  const line = (session.toolLine = io.out.wait(session.toolWords ?? GETTING));
  await load.result().finally(() => {
    line.clear();
    delete session.toolLine;
  });
}

/** This version is there, whole. It is not asked whether it starts. */
export const toolIsHere = async ({ io, paths }: Pick<Ctx, "io" | "paths">): Promise<boolean> =>
  (await treeKey(io.fs, join(rootOf({ paths }), VERSION))) !== "";

/** This version in its place, and it starts: the one that is there, or a new one. Older versions go then. */
export async function cloudflareTool(ctx: Ctx): Promise<void> {
  const { io, session, state } = ctx;
  const root = rootOf(ctx);
  const dir = join(root, VERSION);
  const shown = tilde(io.sys.home, dir);
  const starts = async () => (await io.wrangler({ apiToken: null, accountId: null, home: null }).version()) === VERSION;
  let registry = "";
  try {
    const { files, key } = await source(ctx);
    if ((await treeKey(io.fs, dir)) !== key || (!ctx.dryRun && !(await starts()))) {
      if (ctx.dryRun) return io.out.info(`[dry run] would install Cloudflare's tool (wrangler ${VERSION}) with npm into ${shown}`);
      if ((await io.npm.which()) === null) {
        throw new InstallError("npm is not on your PATH.", "other", `install Node from nodejs.org, it comes with npm. Then ${AGAIN}`);
      }
      const settings = await npmSettings(io.fs, io.sys.env, io.sys.home);
      registry = settings.registry;
      io.out.info(`Installing Cloudflare's tool (wrangler ${VERSION}) into ${shown}.`);
      const tree: NpmTree = {
        root,
        version: VERSION,
        files,
        key,
        optional: true,
        settings: { ...settings, npmrc: `${PAUSES}${settings.npmrc}` },
        timeoutMs: DEFAULTS.setupToolTimeoutMs,
        silent(is) {
          session.toolWords = is ? `${GETTING}. ${registry} does not answer yet` : GETTING;
          session.toolLine?.say(session.toolWords);
        },
        // Each run that needs it asks whether it starts, and a flush takes as long as the install (D-921).
        flush: false,
        async problem(at) {
          if ((await io.fs.stat(wranglerJs(ctx.paths, at)))?.isFile !== true) return "wrangler is missing";
          // An optional package that npm cannot load is left out, and npm ends well: esbuild's program for this computer.
          return (await io.fs.readdir(join(at, "node_modules", "@esbuild"))).length > 0 ? null : "esbuild's program is missing";
        },
      };
      await making(ctx, "tool", () => installTree(ctx, tree));
      if (!(await starts())) {
        if (platformOf(io).os === "windows" && (await appControlOn({ exec: io.exec, env: io.sys.env }))) {
          // One of its programs carries no signature. The line that the dashboard shows needs none of them.
          const line = "set up Lunafold on another computer first. Then open your dashboard and choose Add a computer: it shows a line to type here.";
          throw new InstallError("Smart App Control of Windows is on and blocks a part of it.", "other", line);
        }
        throw new Error("it does not start on this computer.");
      }
    }
  } catch (e) {
    await io.fs.remove(partOf(root, VERSION).staging).catch(() => undefined);
    io.out.warn((e as Error).message);
    throw new SetupError("cloudflare_tool_missing", NOT_LOADED, ...helpFor(e, registry));
  }
  if (ctx.dryRun) return;
  if (state.tool !== VERSION) {
    state.tool = VERSION;
    await persist(ctx);
  }
  await removeOthers(ctx, root);
}

/** The files that npm installs from, and the marker of a tree that came from them. */
async function source({ io, opts, pkg }: Ctx): Promise<{ files: Record<string, Uint8Array>; key: string }> {
  const src = opts.dev !== undefined ? join(opts.dev, "setup", "wrangler") : join(pkg.root, "assets", "wrangler");
  const files: Record<string, Uint8Array> = {};
  const hash = createHash("sha256");
  for (const name of FILES) {
    const data = await io.fs.readBytes(join(src, name));
    if (data === null) {
      throw new InstallError(`${join(src, name)} is missing.`, "other", opts.dev !== undefined ? "pass the root of a Lunafold checkout to --dev." : `start the newest one: \`npx lunafold@latest\``);
    }
    files[name] = data;
    hash.update(`${name} ${data.length}\n`).update(data);
  }
  return { files, key: `files sha256:${hash.digest("hex")}` };
}

/** Why the load failed and what helps, in the words of a person. `--verbose` shows what npm said. */
function helpFor(e: unknown, registry: string): [fix: string, more: { why: string; cause: unknown }] {
  const said = (e as Error).message;
  const needs = e instanceof InstallError ? e.needs : installCause(`${(e as NodeJS.ErrnoException).code ?? ""} ${said}`);
  const code = /^npm (?:error|ERR!) code (\S+)/m.exec(said)?.[1] ?? "";
  const help = (why: string, first = ""): [string, { why: string; cause: unknown }] => [first === "" ? AGAIN : `${first}, then ${AGAIN}`, { why, cause: e }];
  if (e instanceof InstallError && e.fix !== undefined) return [e.fix, { why: said, cause: e }];
  if (needs === "space") return help("this computer's disk is full.", "make some room (it takes about 110 MB)");
  if (needs === "permission") return help("setup may not write in ~/.lunafold/tools.", "check that this folder and all in it is yours");
  if (code === "E401" || code === "E403") return help(`${registry} did not let npm in (${code}).`, "sign in there again with `npm login`");
  if (code === "E404" || code === "ETARGET") return help(`${registry} does not have all of it (${code}).`, "ask whoever runs that registry");
  if (/^E(?:429|5\d\d)$/.test(code)) return help(`${registry} cannot answer right now (${code}).`, "wait a few minutes");
  const sent = code === "EINTEGRITY" ? "sent another file than the one that belongs here" : said.startsWith("npm ci finished, but") ? "did not send all of it" : "";
  if (sent !== "") return [`${AGAIN} If it comes back, ask whoever runs that registry.`, { why: `${registry} ${sent}.`, cause: e }];
  if (code === "EUSAGE" || said.includes("are in sync")) return help("this npm is too old for it.", "install the newest Node from nodejs.org, npm comes with it");
  if (/CERT|SELF_SIGNED|LEAF_SIGNATURE/.test(said)) return help(`npm does not trust the certificate of ${registry}.`, "set NODE_EXTRA_CA_CERTS to the certificate of your company");
  if (said.includes("did not finish within")) return help(`${registry} took too long.`, "look at your network");
  if (needs === "network") return help(`npm could not reach ${registry}.`, "look at your network, and behind a proxy at npm's settings");
  // What npm warns of, such as an old package, is not why it ended, and these details say nothing to a person.
  const lines = cleaned(said).split("\n").filter((line) => !/^npm (?:ci failed|warn|(?:error|ERR!) (?:code|syscall|path|dest|errno)) /i.test(line));
  return help((lines.find((line) => /^npm (?:error|ERR!) /.test(line)) ?? lines[0] ?? said).replace(/^npm (?:error|ERR!) /, ""));
}

/** Older versions and what a run that was cut left behind. One that cannot go stops nothing: the next run tries again. */
async function removeOthers({ io }: Ctx, root: string): Promise<void> {
  try {
    for (const name of await io.fs.readdir(root)) {
      if (isVersionName(name) && name !== VERSION) await io.fs.rename(join(root, name), partOf(root, name).staging);
    }
    await removeLeftovers(io.fs, root);
  } catch (e) {
    io.out.warn(`An old copy of Cloudflare's tool was not removed: ${(e as Error).message}`);
  }
}
