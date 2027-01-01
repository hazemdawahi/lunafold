// The laptop binary (architecture.md §4.2): this computer's archive from the GitHub Release, checked against the SHA-256
// in release-digests.json (shipped in this package, SEC-13) and with `gh attestation verify` when gh is installed;
// installed as ~/.lunafold/bin/lunafold (0755), on Windows as two programs (D-864). Dev mode builds it from a checkout.
import { join } from "node:path";
import { PROJECT_URL_ISSUES, REPO } from "../constants.ts";
import { DEFAULTS } from "../contract.ts";
import { type Ctx, persist } from "../context.ts";
import { SetupError } from "../errors.ts";
import { appControlOn, placeProgram } from "../io/windows.ts";
import { archiveUrl } from "../lib/release.ts";
import { withRetry } from "../lib/retry.ts";
import { extractFiles } from "../lib/tar.ts";
import { TEMP_PREFIXES, withTempDir } from "../lib/temp.ts";
import { sha256Hex } from "../lib/tokens.ts";
import { APP_CONTROL, carriesSignature, noRelease, started } from "../lib/windows.ts";
import { platformOf } from "../platform/index.ts";
import type { Background, Job } from "../run/background.ts";
import { laptopArch } from "./common.ts";
import { making } from "./laptop.ts";

/** Puts the programs in their places, the command last: a run that is cut in between does not take the new version for installed. */
async function place(ctx: Ctx, files: Readonly<Record<string, Uint8Array>>): Promise<void> {
  const { io, paths } = ctx;
  const windows = platformOf(io).os === "windows";
  if (windows && !Object.values(files).every(carriesSignature) && (await appControlOn({ exec: io.exec, env: io.sys.env }))) {
    throw new SetupError("app_control", APP_CONTROL.what, APP_CONTROL.fix);
  }
  await making(ctx, "program", async () => {
    for (const [name, bytes] of Object.entries(files).reverse()) {
      const path = join(paths.binDir, name);
      if (windows) await placeProgram(io.fs, io.clock, path, bytes);
      else await io.fs.writeFileAtomic(path, bytes, 0o755);
    }
  });
}

/** `silent`: called when the place that the program comes from did not answer, before it is asked again. */
export async function installBinary(ctx: Ctx, silent?: () => void): Promise<void> {
  await inItsPlace(ctx, silent);
  if (ctx.dryRun || platformOf(ctx.io).os !== "windows") return;
  // Better known now than after a hub was made for it.
  started(await ctx.io.exec.run(ctx.paths.bin, ["version"], { timeoutMs: DEFAULTS.setupWindowsAskMs }));
}

async function inItsPlace(ctx: Ctx, silent?: () => void): Promise<void> {
  const { io, pkg, paths, state, opts } = ctx;
  const { programs } = platformOf(io);
  const [command] = programs;
  await io.fs.mkdir(paths.binDir, 0o755);

  if (opts.dev !== undefined) {
    const repo = opts.dev;
    if (ctx.dryRun) {
      io.out.info(`[dry run] would build ./cmd/lunafold in ${repo}/app with go and install it as ${paths.bin} (0755)`);
      return;
    }
    await withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.download, async (dir) => {
      io.out.info(`Building the laptop binary from ${repo} (dev mode).`);
      const files: Record<string, Uint8Array> = {};
      for (const name of programs) {
        const out = join(dir, name);
        await io.go.buildLaptopBinary(repo, out);
        const bytes = await io.fs.readBytes(out);
        if (bytes === null) throw new SetupError("dev_build_failed", "go build produced no binary.");
        files[name] = bytes;
      }
      await place(ctx, files);
      state.binary = { version: pkg.version, sha256: sha256Hex(files[command] as Uint8Array), source: "dev", arch: laptopArch(ctx), installedAt: io.clock.now() };
    });
    await persist(ctx);
    io.out.success(`Installed ${paths.bin} (dev build).`);
    return;
  }

  const digests = pkg.digests;
  if (digests === null) {
    throw new SetupError(
      "release_digests_missing",
      "This copy of the package has no release-digests.json.",
      "Run a published version (`npx lunafold@<version> init`), or use --dev <repo> to build from a checkout.",
    );
  }
  const current = await io.fs.readBytes(paths.bin);
  const arch = laptopArch(ctx);
  const all = (await Promise.all(programs.map((name) => io.fs.stat(join(paths.binDir, name))))).every((file) => file !== null);
  const b = state.binary;
  if (current !== null && all && b !== undefined && b.source === "release" && b.version === pkg.version && (b.arch ?? arch) === arch && sha256Hex(current) === b.sha256) {
    io.out.info(`Laptop binary ${pkg.version} is installed.`);
    return;
  }

  const name = platformOf(io).archive(pkg.version, arch);
  const expected = digests.archives[name];
  if (expected === undefined && platformOf(io).os === "windows") {
    const { what, fix } = noRelease(current !== null);
    throw new SetupError("unsupported_platform", what, fix);
  }
  if (expected === undefined) throw new SetupError("release_digests_invalid", `release-digests.json has no entry for ${name}.`);
  const url = archiveUrl(pkg.version, name);
  if (ctx.dryRun) {
    io.out.info(
      `[dry run] would download ${url}, require SHA-256 ${expected}, run \`gh attestation verify --repo ${REPO}\` when gh is signed in, and install ${paths.bin} (0755)`,
    );
    return;
  }
  io.out.info(`Downloading ${url}`);
  const archive = await withRetry(io.clock, () => io.downloader.download(url, DEFAULTS.setupArchiveMaxBytes), { onRetry: silent });
  if (sha256Hex(archive) !== expected) {
    throw new SetupError(
      "digest_mismatch",
      `The SHA-256 of ${name} does not match release-digests.json. Nothing was installed.`,
      `Do not use this download; report it at ${PROJECT_URL_ISSUES}.`,
    );
  }
  io.out.success("SHA-256 matches release-digests.json.");
  await withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.download, async (dir) => {
    if (!(await io.gh.available())) {
      io.out.info("gh is not installed: skipping `gh attestation verify` (the SHA-256 check passed).");
    } else if (!(await io.gh.authenticated())) {
      io.out.warn("gh is installed but not signed in: skipping `gh attestation verify` (the SHA-256 check passed).");
    } else {
      const file = join(dir, name);
      await io.fs.writeFileAtomic(file, archive, 0o600);
      const v = await io.gh.attestationVerify(file, REPO);
      if (!v.ok) {
        throw new SetupError(
          "attestation_failed",
          `gh attestation verify rejected ${name}. Nothing was installed.\n${v.output}`,
          `Report it at ${PROJECT_URL_ISSUES}.`,
        );
      }
      io.out.success("GitHub artifact attestation verified.");
    }
  });
  const files = extractFiles(archive, programs, DEFAULTS.setupArchiveMaxBytes);
  await place(ctx, files);
  state.binary = { version: pkg.version, sha256: sha256Hex(files[command] as Uint8Array), source: "release", arch, installedAt: io.clock.now() };
  await persist(ctx);
  io.out.success(`Installed ${paths.bin} (${pkg.version}).`);
}

/** The same behind the screen, or the one that runs. */
export const loadProgram = (behind: Background, silent?: () => void): Job<void> =>
  behind.start("Lunafold's program", "Lunafold's program could not be installed.", (own) => installBinary(own, silent));

/** With the line that waits for it. */
export async function getProgram({ io }: Ctx, behind: Background): Promise<void> {
  const wait = io.out.wait("Getting Lunafold");
  await loadProgram(behind, () => wait.say("Getting Lunafold. github.com does not answer yet"))
    .result()
    .finally(() => wait.clear());
}
