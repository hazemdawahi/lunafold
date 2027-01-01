// `npx lunafold` for the own-server test (machine/test/imagetest/ownserver_test.go): setup's own code for an own
// machine (machine.md §6), run the way init and uninstall run it, on a computer whose home is a test directory.
//
//   node --experimental-transform-types machine/test/serverbox/setup.ts <request.json>
//
// (setup's sources use TypeScript parameter properties, which node only runs with that flag.)
//
// Real: the argument parser, the check of release-digests.json, setup's state file, the steps machineChoice,
// agentCredential, ownMachine and serverSignIn (or all of uninstall), the prompts (answers come from stdin, as typed at
// a terminal), the output, the file system, ssh, found on the request's PATH, setup's router client with the admin token
// of the router's bootstrap, which mints enrollment codes, and this computer's lunafold (the request's `lunafold`) for
// `lunafold agent login claude --on <host>`, for `lunafold data-link`, which gives a computer that is connected to the hub
// its way for big files, and for the question before an uninstall (`lunafold __running`).
// Stood in for: what init does before and around those steps. The request gives the router's host (init records it
// when it deploys the router), the admin token and the first enrollment code (both come with the router's bootstrap
// answer). The router's host is a name only the boxes resolve: the router client reaches the same router at the
// request's routerUrl, which this computer reaches (NODE_EXTRA_CA_CERTS names its certificate authority). Setup asks
// what the hub shows of its servers through this computer's lunafold, which has no device token here: the admin token
// asks for the same (GET /v1/status).
// With clockSpeed the run's clock goes that many times faster, so that a wait that ends at its limit takes less time.
// Never run: launchd, any other lunafold command and the claude CLI. Any other part of setup's Io fails when it is used.
//
// The result goes to the request's `result` file as JSON, {"ok": true, "calls": [...]} or {"error": {code, message,
// hint}, "calls": [...]}; the exit status is setup's own: 0, 1 for a failure, 2 for bad arguments.
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { hostname, release } from "node:os";
import { join } from "node:path";
import { writeHeapSnapshot } from "node:v8";
import { parseOptions, type Options } from "../../../setup/src/args.ts";
import { type Ctx, pathsFor } from "../../../setup/src/context.ts";
import { ApiError, report, SetupError } from "../../../setup/src/errors.ts";
import { nodeExec } from "../../../setup/src/io/exec.ts";
import { nodeFs } from "../../../setup/src/io/fs.ts";
import { consoleOutput } from "../../../setup/src/io/output.ts";
import { ttyPrompter } from "../../../setup/src/io/prompt.ts";
import { routerClient } from "../../../setup/src/io/router-client.ts";
import { lunafoldCli, ssh } from "../../../setup/src/io/tools.ts";
import type { Io } from "../../../setup/src/io/types.ts";
import { parseReleaseDigests } from "../../../setup/src/lib/release.ts";
import { loadState } from "../../../setup/src/state.ts";
import { agentCredential, machineChoice } from "../../../setup/src/steps/machine-choice.ts";
import { ownMachine, serverSignIn } from "../../../setup/src/steps/own-machine.ts";
import { runUninstall } from "../../../setup/src/steps/uninstall.ts";

interface Request {
  /** The home of "this computer": setup's state is `<home>/.lunafold/setup-state.json`. */
  home: string;
  /** The package root as the release job packs it: package.json, assets/deploy/install.sh, release-digests.json. */
  pkgRoot: string;
  /** The arguments after `npx lunafold`, e.g. ["init", "--machine", "own", "--own-host", "owner@serverbox"]. */
  argv: string[];
  /** The router's host, as init records it when it deploys the router. */
  routerHost: string;
  /** The same router as this computer reaches it (https://localhost:<port>). */
  routerUrl: string;
  /** The admin token of the router's bootstrap answer. */
  adminToken: string;
  /** The enrollment code of the router's bootstrap answer: used by a first install only. */
  enrollment?: { code: string; expiresAt: number };
  /** How many times faster than real time the run's clock goes (default 1). */
  clockSpeed?: number;
  /** The whole environment of the commands setup starts (ssh, lunafold). */
  env: Record<string, string>;
  /** The lunafold binary of this computer. */
  lunafold: string;
  /** Where to write what this process holds in memory at the end of its run (a V8 heap snapshot). */
  memory?: string;
  result: string;
}

interface Result {
  ok?: true;
  error?: { code: string; message: string; hint: string | null };
  /** What setup asked of the parts that are never run here. */
  calls: string[];
}

function makeIo(req: Request, calls: string[]): Io {
  const never = (what: string) => async (): Promise<never> => {
    throw new Error(`serverbox setup: ${what} is never run in this test`);
  };
  const speed = req.clockSpeed ?? 1;
  const began = Date.now();
  // Its secrets are in the test's home, never in a Keychain.
  const cli = lunafoldCli(nodeExec({ ...req.env, LUNAFOLD_TEST_HOOKS: "1", LUNAFOLD_TEST_SECRETS_DIR: join(req.home, "secrets"), LUNAFOLD_TEST_CA_FILE: process.env.NODE_EXTRA_CA_CERTS ?? "" }));
  // From a terminal node reads only while a question waits, but from a pipe it reads ahead, and would now and then take
  // the code that is typed for Claude's sign-in, the program that setup has started. So nothing ahead here either.
  (process.stdin as unknown as { _readableState: { highWaterMark: number } })._readableState.highWaterMark = 0;
  const router = (url: string) => routerClient((u, init) => fetch(u.startsWith(url) ? req.routerUrl + u.slice(url.length) : u, init), url, "lunafold-own-server-test");
  const real: Partial<Io> = {
    // No agent is on this computer, whatever the one that runs the test has. Nothing else asks here for a program by its name.
    exec: { run: never("a program"), which: async () => null, stopAll: async () => {} },
    fs: nodeFs(),
    ssh: ssh(nodeExec(req.env)),
    out: consoleOutput(process.stdout, process.stderr),
    // stdin is a pipe that a person's answers come through: interactive as a terminal is.
    prompt: { ...ttyPrompter({ input: process.stdin, output: process.stdout }), interactive: true },
    clock: { now: () => began + (Date.now() - began) * speed, sleep: (ms: number) => new Promise<void>((r) => setTimeout(r, ms / speed)) },
    router,
    lunafold: {
      keychainSetDeviceToken: never("lunafold keychain set"),
      trust: never("lunafold trust"), // the hub of this test has no list of machines
      waiting: never("lunafold yes"),
      keepHere: never("lunafold projects --keep-here"),
      hooksInstall: never("lunafold hooks install"),
      hooksUninstall: never("lunafold hooks uninstall"),
      running: () => cli.running(req.lunafold),
      mayNotRead: async () => false, // the folder of this test is its own
      atHome: async () => false, // no server of this test is on the network of the person who runs it
      agentLogin: (_bin, host, ifNeeded) => cli.agentLogin(req.lunafold, host, ifNeeded),
      openDataWay: (_bin, script, server) => cli.openDataWay(req.lunafold, script, server),
      closeDataWays: (_bin, script, server) => cli.closeDataWays(req.lunafold, script, server),
    },
    look: {
      first: never("lunafold first-look"),
      size: never("lunafold first-look --size"),
      projects: never("lunafold first-look --projects"),
      room: never("lunafold first-look --room"),
      // No device token is in this test's home, so uninstall cannot ask the hub what its server has at a provider.
      hub: async () => (req.argv[0] === "uninstall" ? "no_key" : router(req.routerUrl).status(req.adminToken)),
    },
    launchd: {
      isLoaded: async () => false,
      runs: async () => false,
      bootout: async (label) => void calls.push(`launchd bootout ${label}`),
      bootstrap: never("launchctl bootstrap"),
    },
    sys: {
      home: req.home,
      tmpdir: join(req.home, "tmp"),
      uid: process.getuid?.() ?? 0,
      // "This computer" stands for the owner's Mac wherever the test runs: setup refuses any other system.
      platform: "darwin",
      osRelease: release(),
      arch: process.arch === "x64" ? "amd64" : process.arch,
      hostname: hostname(),
      cwd: req.home,
      env: req.env,
      pid: process.pid,
      processAlive: () => false,
      bootedAt: 0,
    },
  };
  return new Proxy(real, {
    get(target, name) {
      if (name in target) return target[name as keyof Io];
      throw new Error(`serverbox setup: io.${String(name)} is not part of this test`);
    },
  }) as Io;
}

async function run(req: Request, opts: Options, calls: string[]): Promise<void> {
  // As main.ts builds the context.
  const version = (JSON.parse(readFileSync(join(req.pkgRoot, "package.json"), "utf8")) as { version: string }).version;
  const digestsPath = join(req.pkgRoot, "release-digests.json");
  const digests = opts.dev === undefined && existsSync(digestsPath) ? parseReleaseDigests(readFileSync(digestsPath, "utf8"), version) : null;
  const io = makeIo(req, calls);
  const paths = pathsFor(io.sys.home);
  const ctx: Ctx = {
    io,
    opts,
    pkg: { root: req.pkgRoot, version, digests },
    paths,
    session: {},
    state: await loadState(io.fs, paths.state),
    dryRun: opts.dryRun,
  };
  if (opts.command === "uninstall") return runUninstall(ctx);
  if (opts.command !== "init") throw new SetupError("usage", `serverbox setup runs init and uninstall, not ${opts.command}.`);

  // init's order (steps/init.ts): the router's host is known before the machine is chosen; the bootstrap, which
  // answers with the first enrollment code, comes before the own machine is installed, and Claude's sign-in is last.
  await io.fs.mkdir(paths.dir, 0o700);
  ctx.state.router ??= { workerName: "lunafold", host: req.routerHost, customDomain: false };
  io.out.step("3. Cloud machine");
  await machineChoice(ctx);
  await agentCredential(ctx);
  ctx.state.bootstrap ??= { deploymentId: "serverbox", laptopDeviceId: "", machineDeviceId: null, spaceId: "", spaceName: "", at: io.clock.now() };
  ctx.session.adminToken = req.adminToken;
  if (req.enrollment !== undefined && ctx.state.done.machineSecrets === undefined) ctx.session.enrollment = req.enrollment;
  io.out.step("This Mac and the machine");
  await ownMachine(ctx);
  await serverSignIn(ctx);
  if (req.memory !== undefined) {
    writeHeapSnapshot(req.memory);
    void ctx.session; // still in use, so all that setup kept of this run is in the snapshot
  }
}

async function main(): Promise<number> {
  const file = process.argv[2];
  if (file === undefined) throw new Error("usage: setup.ts <request.json>");
  const req = JSON.parse(readFileSync(file, "utf8")) as Request;
  const result: Result = { calls: [] };
  let code = 0;
  try {
    let opts: Options;
    try {
      opts = parseOptions(req.argv);
    } catch (e) {
      code = 2;
      throw e;
    }
    await run(req, opts, result.calls);
    result.ok = true;
  } catch (e) {
    // Setup's own words around a failure, as main.ts prints them.
    report(e, (s) => void process.stderr.write(s));
    if (e instanceof SetupError) {
      result.error = { code: e.code, message: e.message, hint: e.hint ?? null };
    } else if (e instanceof ApiError) {
      result.error = { code: e.code ?? "api_error", message: e.message, hint: null };
    } else {
      result.error = { code: "unexpected", message: e instanceof Error ? (e.stack ?? e.message) : String(e), hint: null };
    }
    code = code === 0 ? 1 : code;
  }
  writeFileSync(req.result, `${JSON.stringify(result)}\n`, { mode: 0o600 });
  return code;
}

main().then(
  (code) => process.exit(code),
  (err: unknown) => {
    process.stderr.write(`serverbox setup: ${err instanceof Error ? (err.stack ?? err.message) : String(err)}\n`);
    process.exit(1);
  },
);
