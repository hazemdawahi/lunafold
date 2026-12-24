// The laptop binary (architecture.md §4.2): this computer's archive from the GitHub Release, checked against the SHA-256
// in release-digests.json (shipped in this package, SEC-13) and with `gh attestation verify` when gh is installed;
// installed as ~/.lunafold/bin/lunafold (0755). Dev mode builds it from a checkout.
import { join } from "node:path";
import { PROJECT_URL_ISSUES, REPO } from "../constants.ts";
import { DEFAULTS } from "../contract.ts";
import { type Ctx, persist } from "../context.ts";
import { SetupError } from "../errors.ts";
import { archiveUrl } from "../lib/release.ts";
import { withRetry } from "../lib/retry.ts";
import { extractSingleFile } from "../lib/tar.ts";
import { TEMP_PREFIXES, withTempDir } from "../lib/temp.ts";
import { sha256Hex } from "../lib/tokens.ts";
import { platformOf } from "../platform/index.ts";
import type { Background, Job } from "../run/background.ts";
import { laptopArch } from "./common.ts";
import { making } from "./laptop.ts";

/** `silent`: called when the place that the program comes from did not answer, before it is asked again. */
export async function installBinary(ctx: Ctx, silent?: () => void): Promise<void> {
  const { io, pkg, paths, state, opts } = ctx;
  await io.fs.mkdir(paths.binDir, 0o755);

  if (opts.dev !== undefined) {
    const repo = opts.dev;
    if (ctx.dryRun) {
      io.out.info(`[dry run] would build ./cmd/lunafold in ${repo}/app with go and install it as ${paths.bin} (0755)`);
      return;
    }
    await withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.download, async (dir) => {
      const out = join(dir, "lunafold");
      io.out.info(`Building the laptop binary from ${repo} (dev mode).`);
      await io.go.buildLaptopBinary(repo, out);
      const bytes = await io.fs.readBytes(out);
      if (bytes === null) throw new SetupError("dev_build_failed", "go build produced no binary.");
      await making(ctx, "program", () => io.fs.writeFileAtomic(paths.bin, bytes, 0o755));
      state.binary = { version: pkg.version, sha256: sha256Hex(bytes), source: "dev", installedAt: io.clock.now() };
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
  const b = state.binary;
  if (current !== null && b !== undefined && b.source === "release" && b.version === pkg.version && sha256Hex(current) === b.sha256) {
    io.out.info(`Laptop binary ${pkg.version} is installed.`);
    return;
  }

  const name = platformOf(io).archive(pkg.version, laptopArch(ctx));
  const expected = digests.archives[name];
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
  const binary = extractSingleFile(archive, "lunafold", DEFAULTS.setupArchiveMaxBytes);
  await making(ctx, "program", () => io.fs.writeFileAtomic(paths.bin, binary, 0o755));
  state.binary = { version: pkg.version, sha256: sha256Hex(binary), source: "release", installedAt: io.clock.now() };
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
