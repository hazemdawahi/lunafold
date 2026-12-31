import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { gunzipSync, gzipSync } from "node:zlib";
import { afterEach, describe, expect, it } from "vitest";
import { nodeFs } from "../../src/io/fs.ts";
import { buildPlist, daemonPath } from "../../src/lib/launchd-plist.ts";
import { ACP_ADAPTER, mergeLaptopConfig } from "../../src/lib/laptop-config.ts";
import { deviceNameFromHostname, rand6, validateDeviceName, validateDisplayName, validateHost, validateWorkerName } from "../../src/lib/names.ts";
import { archiveName, archiveUrl, parseReleaseDigests } from "../../src/lib/release.ts";
import { apiKeyProblem, devInstallInstructions, machineEnvLines, oneLiner, sshInstallStream } from "../../src/lib/remote-script.ts";
import { backoffMs, withRetry } from "../../src/lib/retry.ts";
import { extractFiles } from "../../src/lib/tar.ts";
import { liveTempDirs, removeStaleTempDirs, withSecretsFile } from "../../src/lib/temp.ts";
import { newBootstrapToken } from "../../src/lib/tokens.ts";
import { DEFAULTS, ProviderError } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { emptyState, loadState, saveState } from "../../src/state.ts";
import { laptopConfigValidator } from "../helpers/schema.ts";
import { INSTALL_SH, tarGz, World } from "../helpers/world.ts";

const temps: string[] = [];
const tempDir = () => {
  const d = mkdtempSync(join(tmpdir(), "lunafold-c2-test-"));
  temps.push(d);
  return d;
};
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
});

describe("names", () => {
  it("rand6 is 6 chars [a-z0-9] and unbiased by construction", () => {
    let seed = 0;
    const bytes = (n: number) => new Uint8Array(n).map((_, i) => (seed++ * 37 + i) % 256);
    for (let i = 0; i < 50; i++) expect(rand6(bytes)).toMatch(/^[a-z0-9]{6}$/);
    expect(rand6(() => new Uint8Array(16).fill(255).map((v, i) => (i === 15 ? 0 : v)))).toBe("aaaaaa");
  });
  it("validates worker names, hosts, device and display names", () => {
    expect(validateWorkerName("lunafold")).toBeNull();
    expect(validateWorkerName("-x")).not.toBeNull();
    expect(validateWorkerName("a".repeat(64))).not.toBeNull();
    expect(validateHost("files.example.com")).toBeNull();
    expect(validateHost("localhost")).not.toBeNull();
    expect(validateHost("x.workers.dev")).not.toBeNull();
    expect(validateHost("a..b")).not.toBeNull();
    expect(validateDeviceName("My Mac_1-2")).toBeNull();
    expect(validateDeviceName("é")).not.toBeNull();
    expect(validateDeviceName("x".repeat(33))).not.toBeNull();
    expect(validateDisplayName("")).not.toBeNull();
    expect(validateDisplayName("a\nb")).not.toBeNull();
    expect(validateDisplayName("x".repeat(65))).not.toBeNull();
    expect(deviceNameFromHostname("Hazem’s-MacBook-Pro.local")).toBe("Hazem-s-MacBook-Pro");
    expect(deviceNameFromHostname("...")).toBe("Mac");
    expect(validateDeviceName(deviceNameFromHostname("x".repeat(80)))).toBeNull();
  });
});

describe("tokens", () => {
  it("bootstrap token: lfb_ + 43 base64url chars; the Worker gets its SHA-256", () => {
    const t = newBootstrapToken((n) => new Uint8Array(n).fill(7));
    expect(t.token).toMatch(/^lfb_[A-Za-z0-9_-]{43}$/);
    expect(t.sha256).toBe(createHash("sha256").update(t.token).digest("hex"));
  });
});

describe("release digests", () => {
  const w = new World();
  it("accepts the release job's format for the package version", () => {
    expect(parseReleaseDigests(JSON.stringify(w.digests), "1.2.3").version).toBe("1.2.3");
    expect(archiveName("1.2.3", "darwin", "arm64")).toBe("lunafold-1.2.3-darwin-arm64.tar.gz");
    expect(archiveUrl("1.2.3", "x.tar.gz")).toBe("https://github.com/hazemdawahi/lunafold/releases/download/v1.2.3/x.tar.gz");
  });
  it("knows the archives of Windows, and is whole without them", () => {
    const [name, sum] = [archiveName("1.2.3", "windows", "arm64"), "a".repeat(64)];
    const read = (more: object) => parseReleaseDigests(JSON.stringify({ ...w.digests, archives: { ...w.digests.archives, ...more } }), "1.2.3");
    expect(name).toBe("lunafold-1.2.3-windows-arm64.tar.gz");
    expect(read({}).archives[name]).toBeUndefined();
    expect(read({ [name]: sum }).archives[name]).toBe(sum);
    for (const wrong of ["", "a", null, 1]) expect(() => read({ [name]: wrong })).toThrow(/release-digests.json is invalid/);
  });
  it.each([
    ["not JSON", "{"],
    ["another version", JSON.stringify({ ...w.digests, version: "1.2.4" })],
    ["missing archive", JSON.stringify({ ...w.digests, archives: {} })],
    ["bad digest", JSON.stringify({ ...w.digests, image: { ...w.digests.image, digest: "sha256:xyz" } })],
    ["reference mismatch", JSON.stringify({ ...w.digests, image: { ...w.digests.image, reference: "evil/image@sha256:1" } })],
    ["other repo", JSON.stringify({ ...w.digests, repository: "someone/else" })],
  ])("rejects %s", (_n, text) => {
    expect(() => parseReleaseDigests(text, "1.2.3")).toThrow(/release-digests.json is invalid/);
  });
});

describe("tar", () => {
  const one = (gz: Uint8Array): Uint8Array => extractFiles(gz, ["lunafold"], 100).lunafold as Uint8Array;

  it("rejects symlinks, hard links and every other non-regular entry type", () => {
    const withType = (type: string) => {
      const tar = Buffer.from(gunzipSync(tarGz({ lunafold: "bin" })));
      tar.write(type, 156);
      tar.write("        ", 148);
      let sum = 0;
      for (let i = 0; i < 512; i++) sum += tar[i] ?? 0;
      tar.write(`${sum.toString(8).padStart(6, "0")}\0 `, 148);
      return new Uint8Array(gzipSync(tar));
    };
    // The re-checksummed type "0" archive is accepted: below only the entry type differs.
    expect(new TextDecoder().decode(one(withType("0")))).toBe("bin");
    for (const t of ["1", "2", "3", "4", "6", "7", "g", "x", "L", "K"]) {
      expect(() => one(withType(t))).toThrow(`Unexpected entry type "${t}"`);
    }
  });

  it("extracts the single lunafold file", () => {
    expect(new TextDecoder().decode(one(tarGz({ lunafold: "bin" })))).toBe("bin");
    expect(new TextDecoder().decode(one(tarGz({ "./lunafold": "bin" })))).toBe("bin");
  });
  it("extracts both programs of Windows, and takes no archive with one of them or with one twice", () => {
    const [bin, quiet] = ["lunafold.exe", "lunafoldw.exe"];
    const both = extractFiles(tarGz({ [quiet]: "w", [bin]: "c" }), [bin, quiet], 100);
    expect(Object.entries(both).map(([name, bytes]) => [name, new TextDecoder().decode(bytes)])).toEqual([[bin, "c"], [quiet, "w"]]);
    expect(() => extractFiles(tarGz({ [bin]: "c" }), [bin, quiet], 100)).toThrow(/does not contain lunafoldw\.exe/);
    expect(() => extractFiles(tarGz({ [bin]: "a", [`./${bin}`]: "b", [quiet]: "w" }), [bin, quiet], 100)).toThrow(/Unexpected file/);
  });
  it("rejects extra files, missing file, oversize entries, bad checksums and non-gzip input", () => {
    expect(() => one(tarGz({ lunafold: "a", "../evil": "b" }))).toThrow(/Unexpected file/);
    expect(() => one(tarGz({ other: "a" }))).toThrow(/Unexpected file/);
    expect(() => one(tarGz({}))).toThrow(/does not contain/);
    expect(() => one(tarGz({ lunafold: "x".repeat(200) }))).toThrow();
    expect(() => one(new Uint8Array([1, 2, 3]))).toThrow(/not a valid gzip/);
    const real = tempDir();
    writeFileSync(join(real, "lunafold"), "real tar");
    const archive = join(real, "a.tar.gz");
    // Same flags as the release job: bsdtar on macOS, GNU tar on Linux.
    const bsd = spawnSync("tar", ["--version"], { encoding: "utf8" }).stdout.includes("bsdtar");
    const flags = bsd
      ? ["--format", "ustar", "--no-mac-metadata", "--uid", "0", "--gid", "0", "--uname", "root", "--gname", "root"]
      : ["--format=ustar", "--owner=0", "--group=0", "--numeric-owner"];
    execFileSync("tar", ["-czf", archive, ...flags, "-C", real, "lunafold"], { env: { ...process.env, COPYFILE_DISABLE: "1" } });
    const bytes = new Uint8Array(execFileSync("cat", [archive]));
    expect(new TextDecoder().decode(one(bytes))).toBe("real tar");
  });
});

describe("launchd plist", () => {
  it("runs `lunafold daemon`, again after a crash and not after `lunafold daemon stop`, escapes values, and passes plutil", () => {
    const xml = buildPlist({
      binary: "/Users/o/.lunafold/bin/lunafold",
      logsDir: "/Users/o/.lunafold/logs",
      home: "/Users/o",
      path: daemonPath("/Users/o/.lunafold/bin", "/opt/homebrew/bin:/usr/bin:/opt/homebrew/bin"),
      env: { CLAUDE_CONFIG_DIR: "/Users/o/claude & co" },
    });
    expect(xml).toContain("<key>Label</key><string>com.github.hazemdawahi.lunafold</string>");
    expect(xml).toContain("<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>");
    expect(xml).toContain("<string>/Users/o/.lunafold/bin:/opt/homebrew/bin:/usr/bin</string>");
    expect(xml).toContain("<key>CLAUDE_CONFIG_DIR</key><string>/Users/o/claude &amp; co</string>");
    if (process.platform === "darwin") {
      const f = join(tempDir(), "x.plist");
      writeFileSync(f, xml);
      expect(spawnSync("/usr/bin/plutil", ["-lint", f]).status).toBe(0);
    }
  });

  it("the PATH that stays holds nothing of npx, of a project or of the linked folder, and the program's own folder once (D-641)", () => {
    const bin = "/Users/o/.lunafold/bin";
    const npx = "/Users/o/.npm/_npx/5b2f7c0a/node_modules/.bin:/Users/o/dev/app/node_modules/.bin:/Users/o/dev/app/bin";
    expect(daemonPath(bin, `${npx}:${bin}:/opt/homebrew/bin:/usr/bin`, "/Users/o/dev")).toBe(`${bin}:/opt/homebrew/bin:/usr/bin`);
    expect(daemonPath(bin, undefined)).toBe(`${bin}:/usr/bin:/bin:/usr/sbin:/sbin`);
  });
});

describe("laptop config", () => {
  const fields = {
    routerUrl: "https://lunafold.owner.workers.dev",
    deploymentId: "dep_01j00000000000000000000001",
    deviceId: "dev_01j00000000000000000000002",
    deviceName: "Mac",
    space: { spaceId: "spc_01j00000000000000000000003", path: "/Users/o/notes", name: "notes" },
    plan: "paid" as const,
    claudeConfigDir: "/Users/o/.claude-work",
  };
  it("writes a schema-valid config and keeps fields owned by others", () => {
    const prev = {
      version: 1,
      deploymentId: fields.deploymentId,
      spaces: [{ spaceId: fields.space.spaceId, path: "/old", name: "old", neverSyncOverrides: [".env"] }],
      hooks: { installed: true },
      overrides: { uploadConcurrency: 2 },
      logLevel: "debug",
      remoteSessionModes: ["default"],
      agents: { claude: { enabled: false, executable: "/opt/claude" } },
    };
    const next = mergeLaptopConfig(prev, fields);
    const validate = laptopConfigValidator();
    const ok = validate(next);
    expect(validate.errors ?? []).toEqual([]);
    expect(ok).toBe(true);
    // config.md: readers ignore unknown fields, so a field written by a newer version survives.
    expect(mergeLaptopConfig({ ...prev, futureField: { x: 1 } }, fields).futureField).toEqual({ x: 1 });
    expect(next).toMatchObject({
      hooks: { installed: true },
      overrides: { uploadConcurrency: 2 },
      logLevel: "debug",
      remoteSessionModes: ["default"],
      spaces: [{ spaceId: fields.space.spaceId, path: "/Users/o/notes", name: "notes", neverSyncOverrides: [".env"] }],
      agents: { claude: { enabled: false, executable: "/opt/claude", acpAdapter: ACP_ADAPTER, configDir: "/Users/o/.claude-work" } },
    });
  });
  it("drops spaces of another deployment", () => {
    const next = mergeLaptopConfig({ deploymentId: "dep_other", spaces: [{ spaceId: "spc_old" }] }, fields);
    expect(next.spaces).toEqual([fields.space]);
  });
});

describe("own machine through install.sh (machine.md §6)", () => {
  const installer = { text: INSTALL_SH, sha256: createHash("sha256").update(INSTALL_SH).digest("hex") };
  const image = `ghcr.io/hazemdawahi/lunafold-machine:1.0.0@sha256:${"a".repeat(64)}`;
  const newImage = `ghcr.io/hazemdawahi/lunafold-machine:1.0.1@sha256:${"b".repeat(64)}`;
  const code = `lfe_${"C".repeat(43)}`;
  const apiKey = `sk-ant-api03-${"x".repeat(40)}`;
  const env = { routerUrl: "https://r.example.com", enrollmentCode: code, apiKey };
  const sh = existsSync("/bin/dash") ? "/bin/dash" : "sh";
  /** Lines a shell runs (comments of install.sh mention `docker rm -f` as what it never does). */
  const commands = (s: string) => s.split("\n").filter((l) => !l.trimStart().startsWith("#"));

  it("SSH stream: LUNAFOLD_INSTALL_DEFER=1, install.sh byte-exact, then lunafold_install with the secrets on stdin", () => {
    const stream = sshInstallStream(installer, image, env);
    expect(stream).toBe(
      `LUNAFOLD_INSTALL_DEFER=1\n${INSTALL_SH}printf '%s\\n' 'LUNAFOLD_ROUTER_URL=https://r.example.com' 'LUNAFOLD_ENROLL_CODE=${code}' ` +
        `'ANTHROPIC_API_KEY=${apiKey}' | lunafold_install --image '${image}' --env-stdin\n`,
    );
    // Never the server's own container: only one of a piece, which never ran, and one that Docker could not start.
    expect(commands(stream).filter((l) => /docker\s+rm\s+-f/.test(l)).map((l) => l.trim())).toEqual([
      expect.stringMatching(/^for id in \$\(docker ps -aq --filter "label=lunafold\.piece=\$name"\); do docker rm -fv "\$id"; done/),
      'docker rm -f "$name" > /dev/null 2>&1 || :',
    ]);
    execFileSync(sh, ["-n"], { input: stream });
    // An upgrade passes only the image: nothing secret travels.
    const upgrade = sshInstallStream(installer, newImage);
    expect(upgrade).toBe(`LUNAFOLD_INSTALL_DEFER=1\n${INSTALL_SH}lunafold_install --image '${newImage}'\n`);
    expect(machineEnvLines(env).map((l) => l.split("=")[0])).toEqual(["LUNAFOLD_ROUTER_URL", "LUNAFOLD_ENROLL_CODE", "ANTHROPIC_API_KEY"]);
    // The owner's Claude plan sends no credential line (D-355).
    expect(machineEnvLines({ ...env, apiKey: undefined }).map((l) => l.split("=")[0])).toEqual(["LUNAFOLD_ROUTER_URL", "LUNAFOLD_ENROLL_CODE"]);
  });

  it("one rule for a new API key, the same as install.sh's (machine.md §1.4)", () => {
    const h = host();
    for (const [value, good] of [
      [apiKey, true],
      ["sk-ant-api03-Az09_-Az09", true],
      ["sk-ant-api0123456789", true],
      ["sk-ant-api012345678", false],
      ["sk-ant-api", false],
      ["sk-ant-admin01-0123456789", false],
      ["sk-ant-oat01-0123456789", false],
      ["sk-ant-api03-012345678$", false],
      ["sk-ant-api03-0123 456789", false],
      ["sk-ant-api03-0123'456789", false],
      ["", false],
    ] as const) {
      expect(apiKeyProblem(value) === null, value).toBe(good);
      if (value === "") continue; // to install.sh no key at all
      const line = `LUNAFOLD_INSTALL_DEFER=1\n${INSTALL_SH}printf '%s\\n' "ANTHROPIC_API_KEY=${value.replace("$", "\\$")}" | lunafold_install --image '${image}' --router-url https://r.example.com --enroll-code ${code} --env-stdin\n`;
      expect(h.run(line).status, value).toBe(good ? 0 : 1);
    }
    expect(apiKeyProblem("sk-ant-oat01-0123456789")).toContain("Anthropic does not let other programs collect or store one");
  });

  it("refuses values install.sh would refuse or that could break the script", () => {
    expect(() => sshInstallStream(installer, "x'; rm -rf /", env)).toThrow(/image reference/);
    expect(() => sshInstallStream(installer, "ghcr.io/hazemdawahi/lunafold-machine:dev", env)).toThrow(/image reference/);
    for (const bad of [`${apiKey}\nLUNAFOLD_PATH_MODE=rewrite`, `${apiKey}'; id; '`, `sk-ant-oat01-${"x".repeat(40)}`, ""]) {
      expect(() => sshInstallStream(installer, image, { ...env, apiKey: bad })).toThrow("Refusing to pass an unexpected API key to install.sh.");
    }
    expect(() => sshInstallStream(installer, image, { ...env, enrollmentCode: "lfe_short" })).toThrow(/enrollment code/);
    expect(() => oneLiner({ version: "1.0.0", sha256: installer.sha256, image, routerUrl: "https://r.example.com", enrollmentCode: "lfe_$(x)" })).toThrow();
    expect(() => oneLiner({ version: "1.0.0", sha256: "abc", image })).toThrow(/install.sh digest/);
  });

  it("one-liner: exactly machine.md §6 with the release URL and the hash of the packaged install.sh, no credential", () => {
    const line = oneLiner({ version: "1.0.0", sha256: installer.sha256, image, routerUrl: "https://r.example.com", enrollmentCode: code });
    expect(line).toBe(
      `f=$(mktemp) && curl -fsSL https://raw.githubusercontent.com/hazemdawahi/lunafold/v1.0.0/deploy/install.sh -o "$f" && ` +
        `if [ "$(sha256sum "$f" | cut -d' ' -f1)" = "${installer.sha256}" ]; then sh "$f" --router-url https://r.example.com ` +
        `--enroll-code ${code} --image '${image}'; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`,
    );
    expect(line).not.toContain("sk-ant-");
    execFileSync(sh, ["-n", "-c", line]);
    const upgrade = oneLiner({ version: "1.0.1", sha256: installer.sha256, image: newImage });
    expect(upgrade).toContain(`then sh "$f" --image '${newImage}'; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`);
    expect(upgrade).not.toContain("--router-url");
    expect(upgrade).not.toContain("--enroll-code");
  });

  it("dev mode: copy instructions with the hash check instead of a release URL", () => {
    const text = devInstallInstructions("/src/lunafold/deploy/install.sh", { sha256: installer.sha256, image, routerUrl: "https://r.example.com", enrollmentCode: code });
    expect(text).toContain("scp '/src/lunafold/deploy/install.sh' <machine>:lunafold-install.sh");
    expect(text).toContain(`[ "$(sha256sum lunafold-install.sh | cut -d' ' -f1)" = "${installer.sha256}" ] && sh lunafold-install.sh --router-url https://r.example.com --enroll-code ${code} --image '${image}'`);
    expect(text).not.toContain("raw.githubusercontent.com");
  });

  /** What install.sh says once where it is not root (§6.9): all else works. */
  const NO_ROOT =
    "install.sh: without root Lunafold changes nothing on this server itself, so it cannot stop and start the server for you; everything else works\n";
  /** A host with a stub docker that records its arguments; the real install.sh runs under `sh -s`. */
  function host() {
    const home = tempDir();
    const bin = tempDir();
    const log = join(home, "docker.log");
    writeFileSync(
      join(bin, "docker"),
      `#!/bin/sh\nprintf '%s\\n' "$*" >> "${log}"\ncase "$1" in container | exec) exit 1 ;; esac\nexit 0\n`,
      { mode: 0o755 },
    );
    // Nobody here is root, not even on a computer whose sudo asks for nothing.
    writeFileSync(join(bin, "sudo"), "#!/bin/sh\nexit 1\n", { mode: 0o755 });
    const run = (stdin: string, args: string[] = ["-s"], extraPath = "") =>
      spawnSync(sh, args, { input: stdin, encoding: "utf8", env: { HOME: home, PATH: `${extraPath}${bin}:/usr/bin:/bin:/usr/sbin:/sbin`, LUNAFOLD_TEST_HOOKS: "1", LUNAFOLD_AWAKE: "all" } });
    const docker = () => (existsSync(log) ? readFileSync(log, "utf8") : "");
    return { home, bin, run, docker };
  }

  it("the SSH stream installs with the real install.sh; the upgrade stream only changes the image", () => {
    const h = host();
    const first = h.run(sshInstallStream(installer, image, env));
    expect(first.stderr).toBe(NO_ROOT);
    expect(first.status).toBe(0);
    const machineEnv = join(h.home, ".lunafold", "machine.env");
    const envText = readFileSync(machineEnv, "utf8");
    expect(envText).toContain(`LUNAFOLD_ENROLL_CODE=${code}\n`);
    expect(envText).toContain(`ANTHROPIC_API_KEY=${apiKey}\n`);
    expect(envText).toContain("LUNAFOLD_PROVIDER=own\n");
    // The date is the server's own (D-359).
    expect(Math.abs(Number(/^LUNAFOLD_AGENT_CREDENTIAL_SET_AT=(\d{13})$/m.exec(envText)?.[1]) - Date.now())).toBeLessThan(60_000);
    expect(statSync(machineEnv).mode & 0o777).toBe(0o600);
    expect(readFileSync(join(h.home, ".lunafold", "compose.yaml"), "utf8")).toContain(`image: ${image}`);
    expect(h.docker()).toContain(`pull ${image}`);
    expect(h.docker()).toContain("compose --project-directory");
    expect(h.docker()).not.toMatch(/rm -f/);

    const upgrade = h.run(sshInstallStream(installer, newImage));
    expect(upgrade.status).toBe(0);
    expect(readFileSync(machineEnv, "utf8")).toBe(envText);
    expect(readFileSync(join(h.home, ".lunafold", "compose.yaml"), "utf8")).toContain(`image: ${newImage}`);
    expect(h.docker()).toContain(`pull ${newImage}`);
  });

  it.skipIf(spawnSync("sh", ["-c", "command -v sha256sum"]).status !== 0)(
    "the one-liner runs install.sh only when the download has the published hash",
    () => {
      const h = host();
      const src = join(tempDir(), "install.sh");
      writeFileSync(src, INSTALL_SH);
      // curl stub: "downloads" the file given by the URL's last two path parts from the local copy.
      const curlBin = tempDir();
      writeFileSync(join(curlBin, "curl"), `#!/bin/sh\nwhile [ $# -gt 0 ]; do [ "$1" = -o ] && cp "${src}" "$2"; shift; done\n`, { mode: 0o755 });
      const args = { version: "1.0.0", image, routerUrl: "https://r.example.com", enrollmentCode: code };
      // Wrong hash: install.sh never runs and the line says why (it ends with `rm -f "$f"`, so its status is the cleanup's).
      const bad = h.run("", ["-c", oneLiner({ ...args, sha256: "0".repeat(64) })], `${curlBin}:`);
      expect(bad.stderr).toBe("install.sh: checksum mismatch\n");
      expect(bad.stdout).toBe("");
      expect(existsSync(join(h.home, ".lunafold"))).toBe(false);
      expect(h.docker()).toBe("");
      // Right hash: install.sh runs. Without a terminal for its question it installs a server that waits for Claude's own
      // sign-in (D-355), and machine.env has no credential.
      const ok = h.run("", ["-c", oneLiner({ ...args, sha256: installer.sha256 })], `${curlBin}:`);
      expect(ok.stderr).toBe(NO_ROOT);
      expect(h.docker()).toMatch(new RegExp(`^info\ncompose version\nps -a .*\ncontainer inspect .*\npull ${image}\n[^]*compose --project-directory \\S+ -f \\S+ up -d\n$`));
      expect(readFileSync(join(h.home, ".lunafold", "machine.env"), "utf8")).toBe(
        `LUNAFOLD_ROUTER_URL=https://r.example.com\nLUNAFOLD_ENROLL_CODE=${code}\nLUNAFOLD_PROVIDER=own\nLUNAFOLD_IDLE_EXIT=0\n`,
      );
    },
  );
});

describe("retry", () => {
  it("backs off with the reconnect schedule and stops on non-retryable errors", async () => {
    expect([1, 2, 3, 6, 10].map(backoffMs)).toEqual([1000, 2000, 4000, 30000, 30000]);
    const sleeps: number[] = [];
    const clock = { now: () => 0, sleep: async (ms: number) => void sleeps.push(ms) };
    let n = 0;
    const r = await withRetry(clock, async () => {
      if (++n < 3) throw new ApiError("fly", 503, null, "busy", true, 5000);
      return "ok";
    });
    expect(r).toBe("ok");
    expect(sleeps).toEqual([5000, 5000]);
    await expect(withRetry(clock, async () => Promise.reject(new ApiError("fly", 400, null, "bad", false)))).rejects.toThrow("bad");
    let m = 0;
    await expect(withRetry(clock, async () => Promise.reject(new ApiError("fly", 0, null, `net${++m}`, true)))).rejects.toThrow(
      `net${DEFAULTS.setupHttpAttempts}`,
    );
  });

  it("takes a hub's used-up day for an answer, and waits for no other day", async () => {
    const sleeps: number[] = [];
    const clock = { now: () => 0, sleep: async (ms: number) => void sleeps.push(ms) };
    const usedUp = new ApiError("router", 503, "platform_quota_exceeded", "used up", true, 70_000_000);
    await expect(withRetry(clock, async () => Promise.reject(usedUp))).rejects.toBe(usedUp);
    expect(sleeps).toEqual([]);
  });

  it("waits at least a provider's retryAfterMs (Fly 429)", async () => {
    const sleeps: number[] = [];
    const clock = { now: () => 0, sleep: async (ms: number) => void sleeps.push(ms) };
    let n = 0;
    const rateLimited = new ProviderError("provider_rate_limited", "rate limited (HTTP 429)", { retryAfterMs: 7000 });
    const r = await withRetry(
      clock,
      async () => {
        if (++n < 2) throw rateLimited;
        return "ok";
      },
      { retryIf: (e) => e instanceof ProviderError && e.retryable },
    );
    expect(r).toBe("ok");
    expect(sleeps).toEqual([7000]);
  });
});

describe("temp folders (SEC-25)", () => {
  it("writes secrets in a 0700 folder as a 0600 JSON file and deletes it even when the command fails", async () => {
    const dir = tempDir();
    const fs = nodeFs();
    let seen = "";
    await expect(
      withSecretsFile(fs, dir, { A: "x$HOME" }, async (file) => {
        seen = file;
        expect(statSync(file).mode & 0o777).toBe(0o600);
        expect(statSync(join(file, "..")).mode & 0o777).toBe(0o700);
        expect(JSON.parse(await fs.readText(file) ?? "")).toEqual({ A: "x$HOME" });
        expect(liveTempDirs()).toContain(join(file, ".."));
        throw new Error("deploy failed");
      }),
    ).rejects.toThrow("deploy failed");
    expect(readdirSync(dir)).toEqual([]);
    expect(liveTempDirs()).not.toContain(join(seen, ".."));
  });
  it("removes stale lunafold temp folders only: real ones of this user with mode 0700", async () => {
    const dir = tempDir();
    const fs = nodeFs();
    const uid = process.getuid?.() ?? 0;
    for (const n of ["lunafold-secrets-abc", "lunafold-deploy-x", "other"]) execFileSync("mkdir", ["-m", "700", join(dir, n)]);
    execFileSync("mkdir", ["-m", "755", join(dir, "lunafold-secrets-open")]);
    writeFileSync(join(dir, "lunafold-npm-file"), "");
    symlinkSync(join(dir, "other"), join(dir, "lunafold-npm-link"));
    expect(await removeStaleTempDirs(fs, dir, uid + 1)).toEqual([]);
    expect((await removeStaleTempDirs(fs, dir, uid)).sort()).toEqual(["lunafold-deploy-x", "lunafold-secrets-abc"]);
    expect(readdirSync(dir).sort()).toEqual(["lunafold-npm-file", "lunafold-npm-link", "lunafold-secrets-open", "other"]);
  });
});

describe("state file", () => {
  it("round-trips atomically with mode 0600 and rejects garbage", async () => {
    const dir = tempDir();
    const fs = nodeFs();
    const path = join(dir, "setup-state.json");
    expect(await loadState(fs, path)).toEqual(emptyState());
    await saveState(fs, path, { ...emptyState(), deviceName: "Mac" });
    expect(statSync(path).mode & 0o777).toBe(0o600);
    expect((await loadState(fs, path)).deviceName).toBe("Mac");
    writeFileSync(path, "{");
    await expect(loadState(fs, path)).rejects.toMatchObject({ code: "state_invalid" });
    writeFileSync(path, '{"version":2}');
    await expect(loadState(fs, path)).rejects.toMatchObject({ code: "state_invalid" });
  });
});
