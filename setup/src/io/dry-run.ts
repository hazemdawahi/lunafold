// `--dry-run`: every effect is printed instead of done, every remote answer is a placeholder, prompts take their
// defaults. Local reads (setup-state.json, config.json, PATH lookups) stay real so a dry re-run shows what would change.
import { DEFAULTS, type MachineStatus, type SetupMachine } from "../contract.ts";
import { ApiError } from "../errors.ts";
import type { Io, Output, Prompter } from "./types.ts";

const DRY_ACCOUNT = "0".repeat(32);
/** Of the form install.sh takes (auth.md §1), which setup checks before it sends one. */
const DRY_ENROLL_CODE = `lfe_${"0".repeat(43)}`;

/** What a dry run's router says of an own machine: online, so the dry run goes on as a real one would. */
const dryRunMachine: MachineStatus = {
  provider: "own",
  state: "ready",
  size: null,
  region: null,
  deviceId: "dev_dryrunmachine",
  image: null,
  claudeCodeVersion: null,
  startedAt: null,
  lastError: null,
  retry: null,
  alwaysOn: true,
};

function dryPrompter(out: Output): Prompter {
  const note = (q: string, a: string) => out.info(`[dry run] ${q} → ${a}`);
  return {
    interactive: false,
    async text(q, opts = {}) {
      const a = opts.default ?? "dry-run";
      note(q, a);
      return a;
    },
    async secret(q, opts = {}) {
      if (opts.validate?.("") === null) {
        note(q, "(Enter)");
        return "";
      }
      note(q, "(placeholder secret)");
      return "dry-run-placeholder-secret-value";
    },
    async confirm(q, def) {
      note(q, def ? "yes" : "no");
      return def;
    },
    async select(q, choices, def) {
      const c = choices.find((x) => x.value === def) ?? choices[0];
      if (c === undefined) throw new Error("internal: select without choices");
      note(q, c.label);
      return c.value;
    },
    async pause(m) {
      note(m, "(continue)");
    },
  };
}

export function dryRunIo(real: Io): Io {
  const out = real.out;
  let last = "";
  /** A poll says the same again and again: it prints once. */
  const would = (what: string) => {
    if (what !== last) out.info(`[dry run] would ${what}`);
    last = what;
  };
  // A sleep takes no time but counts, so that a wait for a time to pass ends.
  let slept = 0;
  const now = () => real.clock.now() + slept;
  const dryFly: { app: string | undefined; machine: SetupMachine | null } = { app: undefined, machine: null };
  return {
    ...real,
    exec: {
      ...real.exec,
      run: async (cmd, args, opts) =>
        opts?.reads === true
          ? real.exec.run(cmd, args, opts)
          : (would(`run \`${[cmd, ...args].join(" ")}\``), { code: 0, stdout: "", stderr: "" }),
    },
    fs: {
      readText: (p) => real.fs.readText(p),
      readBytes: (p) => real.fs.readBytes(p),
      stat: (p) => real.fs.stat(p),
      lstat: (p) => real.fs.lstat(p),
      readdir: (p) => real.fs.readdir(p),
      space: (p) => real.fs.space(p),
      async writeFileAtomic(path, _data, mode) {
        would(`write ${path} (mode ${mode.toString(8)})`);
      },
      async writeInPlace(path) {
        would(`write ${path}`);
      },
      async createExclusive(path) {
        would(`create ${path}`);
        return true;
      },
      async mkdir(path, mode) {
        would(`create folder ${path}${mode === undefined ? "" : ` (mode ${mode.toString(8)})`}`);
      },
      async remove(path) {
        would(`remove ${path}`);
      },
      removeEmpty: async () => undefined,
      async mkdtemp(prefix) {
        const dir = `${prefix}DRYRUN`;
        would(`create temporary folder ${dir} (mode 700)`);
        return dir;
      },
      async copyDir(src, dst) {
        would(`copy ${src} to ${dst}`);
      },
      async rename(from, to) {
        would(`rename ${from} to ${to}`);
      },
      async syncDir() {
        // Nothing was renamed.
      },
      async syncTree() {
        // Nothing was written.
      },
    },
    wrangler: () => ({
      version: async () => null,
      whoami: async () => ({ loggedIn: true, email: "you@example.com", accounts: [{ id: DRY_ACCOUNT, name: "Your account" }] }),
      login: async () => (would("run `wrangler login` (browser)"), { end: "signed_in" }),
      logout: async () => would("run `wrangler logout`"),
      authToken: async () => "dry-run-cloudflare-token",
      async deploy(a) {
        would(`run \`wrangler deploy --config ${a.configPath}${a.secretsFile ? ` --secrets-file ${a.secretsFile}` : ""}${a.upgrade ? " --durable-objects-code-update-mode immediate" : ""}\``);
        return { targets: [], versionId: null };
      },
      async putSecrets(a) {
        would(`set Worker secrets ${Object.keys(a.secrets).join(", ")} on ${a.workerName} (wrangler secret bulk, values on stdin)`);
      },
    }),
    cloudflare: () => ({
      reached: async () => undefined,
      listWorkers: async () => [],
      workerSettings: async () => null,
      getWorkersSubdomain: async () => "your-subdomain",
      subdomainAvailable: async () => true,
      createWorkersSubdomain: async (_a, n) => would(`register ${n}.workers.dev`),
      workerExists: async () => false,
      deleteWorker: async (_a, n) => would(`delete the Worker ${n}`),
      workerStorage: async () => null,
      async listBuckets() {
        would("ask Cloudflare whether R2 is on: then your hub keeps its files there, else in its own storage");
        throw new ApiError("cloudflare", 0, null, "a dry run asks nobody", false);
      },
      createBucket: async (_a, n) => (would(`create R2 bucket ${n}`), "created"),
      getBucket: async () => null,
      getManagedDomain: async () => ({ enabled: false, domain: null }),
      setManagedDomain: async (_a, b) => would(`turn off the r2.dev URL of ${b}`),
      listBucketCustomDomains: async () => [],
      findZone: async (_a, host) => ({ id: "dry-run-zone", name: host.split(".").slice(-2).join(".") }),
      getAlwaysUseHttps: async () => true,
      setAlwaysUseHttps: async () => would('turn on "Always Use HTTPS" for the zone'),
    }),
    fly: (config) => {
      // One machine for the whole dry run: flySecrets builds a second provider and must find what flyResources "made".
      let app = config.app ?? dryFly.app;
      const status = async () => ({
        state: "stopped" as const, providerState: "stopped", region: dryFly.machine?.region ?? null, size: null,
        image: dryFly.machine?.image ?? null, updatedAt: now(), lastExit: null,
      });
      return {
        kind: "fly" as const,
        status,
        start: async () => would("start the Fly machine"),
        stop: async () => would("stop the Fly machine (SIGTERM)"),
        resize: async (size) => would(`resize the Fly machine to ${size}`),
        sizes: async () => [],
        orgs: async () => [{ slug: "personal", name: "Personal" }],
        regions: async () => [
          { code: "iad", name: "Ashburn, Virginia (US)", priceMultiplier: 1 },
          { code: "fra", name: "Frankfurt, Germany", priceMultiplier: 1.154 },
        ],
        findApps: async () => [],
        async createApp(o) {
          would(`create Fly app ${o.name} in organization ${o.orgSlug}`);
          app = dryFly.app = o.name;
          return { appName: o.name };
        },
        async createVolume(o) {
          would(`create Fly volume lunafold_data (${o.sizeGb} GB, encrypted) in ${o.region}${app ? ` for ${app}` : ""}`);
          return { volumeId: "vol_dryrun" };
        },
        deleteVolume: async (id) => would(`delete Fly volume ${id}`),
        async createMachine(o) {
          would(`create Fly machine lunafold-runner in ${o.region} with image ${o.image} (skip_launch)`);
          dryFly.machine = { machineId: "dryrunmachine", region: o.region, image: o.image, volumeId: o.volumeId, state: "stopped" };
          return { machineId: "dryrunmachine" };
        },
        findMachine: async () => (dryFly.machine === null ? null : { ...dryFly.machine }),
        async updateImage(image) {
          would(`set the Fly machine's image to ${image}`);
          if (dryFly.machine !== null) dryFly.machine.image = image;
        },
        setSecrets: async (v) => (would(`set Fly secrets ${Object.keys(v).join(", ")}`), { version: 1 }),
        updateForSecrets: async (v, image) => would(`update the Fly machine with min_secrets_version ${v} and image ${image}`),
        mintDeployToken: async (o) => (would(`mint a deploy token for ${app ?? "the app"} (expiry ${o.expiryHours}h)`), { token: "FlyV1 dry-run" }),
        destroy: async () => would("destroy the Fly app"),
      };
    },
    flyctl: {
      available: async () => false,
      loginState: async () => "signed-out",
      login: async () => would("run `fly auth login` (browser)"),
      logout: async () => would("run `fly auth logout`"),
      createOrgToken: async () => "FlyV1 dry-run",
      brewAvailable: async () => false,
      install: async () => would("run `brew install flyctl`"),
    },
    router: (url) => ({
      health: async () => true,
      clock: async () => now(),
      version: async () => null,
      async bootstrap(_t, req) {
        would(`POST ${url}/v1/bootstrap${req.recover ? " (recover)" : ""}`);
        const device = (kind: "laptop" | "machine", name: string) => ({
          deviceId: `dev_dryrun${kind}`,
          kind,
          name,
          primary: kind === "laptop",
          createdAt: now(),
          lastSeenAt: null,
          presence: "offline" as const,
          appVersion: null,
          os: null,
          arch: null,
          agents: [],
          claudeCodeVersion: null,
          revokedAt: null,
        });
        const provider = req.machine?.provider;
        return {
          deploymentId: "dep_dryrun",
          laptop: { device: device("laptop", req.laptop.name), token: "lfd_dryrunlaptop" },
          admin: { token: "lfa_dryrun" },
          machine:
            req.recover || provider === undefined || provider === "none"
              ? null
              : provider === "fly"
                ? { device: device("machine", req.machine?.name ?? "machine"), token: "lfd_dryrunmachine" }
                : { enrollmentCode: DRY_ENROLL_CODE, expiresAt: now() + DEFAULTS.enrollmentCodeTtlMs },
          space: {
            spaceId: "spc_dryrun",
            name: req.space?.name ?? "space",
            davName: "space",
            caseInsensitive: req.space?.caseInsensitive ?? true,
            createdAt: now(),
            headSeq: 0,
            trackedFiles: 0,
            totalBytes: 0,
          },
        };
      },
      createSetupCode: async () => ({ code: "lfs_dryrun", url: `${url}/setup#code=lfs_dryrun`, expiresAt: now() + DEFAULTS.setupCodeTtlMs }),
      listPasskeys: async () => [],
      listDevices: async () => [],
      createDevice: async (_a, r) => (would(`create machine device "${r.name}"`), { device: { deviceId: "dev_dryrunmachine" } as never, token: "lfd_dryrunmachine" }),
      rotateDeviceToken: async (_a, id) => (would(`rotate the token of device ${id}`), "lfd_dryrunmachine"),
      createEnrollmentCode: async () => ({ code: DRY_ENROLL_CODE, expiresAt: now() + DEFAULTS.enrollmentCodeTtlMs }),
      stopMachine: async () => would("ask the router to stop the machine"),
      status: async () => ({ deploymentId: "dep_dryrun", devices: [], spaces: [], machine: dryRunMachine }) as never,
      renameSpace: async (_a, spaceId, name) => (would(`name the workspace ${name}`), { spaceId, name } as never),
      call: async (method, path) => (would(`${method} ${url}${path}`), {}),
    }),
    lunafold: {
      keychainSetDeviceToken: async () => would("run `lunafold keychain set device-token` (token on stdin)"),
      trust: async (_bin, call) => (would(`run \`lunafold trust ${call}\``), { ok: true }),
      waiting: async () => undefined,
      keepHere: async (_bin, path) => would(`run \`lunafold projects --keep-here ${path}\``),
      hooksInstall: async () => (would("run `lunafold hooks install`"), []),
      hooksUninstall: async () => (would("run `lunafold hooks uninstall`"), []),
      running: (bin) => real.lunafold.running(bin),
      mayNotRead: (bin, folder) => real.lunafold.mayNotRead(bin, folder),
      atHome: async () => false,
      agentLogin: async (_bin, host, ifNeeded) => (would(`run \`lunafold agent login claude --on ${host}${ifNeeded ? " --if-needed" : ""}\``), true),
      openDataWay: async (_bin, _script, { host }) => (would(`put Lunafold's key for big files on ${host}`), ""),
      closeDataWays: async () => (would("take Lunafold's keys for big files off your servers"), []),
    },
    launchd: {
      isLoaded: async () => false,
      runs: async () => false,
      bootout: async (l) => would(`launchctl bootout ${l}`),
      bootstrap: async (p) => would(`launchctl bootstrap ${p}`),
    },
    ssh: { look: async () => "", runScript: async (h, s) => (would(`run the install script on ${h} over SSH (${s.split("\n").length} lines on stdin)`), { code: 0, stdout: "", stderr: "" }) },
    gh: { available: async () => false, authenticated: async () => false, attestationVerify: async () => ({ ok: true, output: "" }) },
    npm: {
      which: () => real.npm.which(),
      run: async (args) => (would(`run \`npm ${args.join(" ")}\``), { code: 0, stdout: "", stderr: "" }),
    },
    go: { buildLaptopBinary: async (r) => would(`go build ./cmd/lunafold in ${r}/app`) },
    downloader: { download: async (u) => (would(`download ${u}`), new Uint8Array()) },
    prompt: dryPrompter(out),
    browser: { here: real.browser.here, open: async (u) => (would(`open ${u}`), true), openSecret: async (u) => (would(`open ${u}`), true) },
    clock: {
      now,
      sleep: async (ms) => {
        slept += ms;
      },
    },
  };
}
