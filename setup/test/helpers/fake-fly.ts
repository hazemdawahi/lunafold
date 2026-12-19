// Fake of providers/ FlyProvider as setup uses it (MachineProvider & MachineProviderSetup), with the semantics of
// contracts/ts/src/machine-provider.ts and machine.md §3.3: org tokens, apps, volumes, the runner machine, secrets
// and deploy tokens. One instance per `io.fly(config)`, bound to the app and machine like the real provider.
import { MACHINE_IMAGE_REF, ProviderError, type ProviderState, type SetupMachine } from "../../src/contract.ts";
import type { FlyProviderConfig, SetupFly } from "../../src/io/types.ts";

export interface FakeVolume {
  id: string;
  name: string;
  region: string;
  sizeGb: number;
  attachedMachineId: string | null;
}
export interface FakeMachine {
  id: string;
  name: string;
  region: string;
  state: ProviderState;
  /** `config.image`. */
  image: string;
  size: string;
  env: Record<string, string>;
  volumeId: string;
  /** `metadata.lunafold_version`: the image tag. */
  version: string;
}
export interface FakeApp {
  org: string;
  volumes: FakeVolume[];
  machines: FakeMachine[];
  secrets: Record<string, string>;
  secretsVersion: number;
  deployTokens: { token: string; expiryHours: number }[];
  /** Machine config updates in order: `updateImage` (minSecretsVersion null) and `updateForSecrets`. */
  updates: { id: string; minSecretsVersion: number | null; skipLaunch: boolean; image: string }[];
  /** `createMachine` arguments. */
  creates: { region: string; size: string; image: string; env: Record<string, string>; volumeId: string }[];
}

const CREDENTIALS = ["CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"];
const isDown = (s: ProviderState) => s === "stopped" || s === "failed";

export class FakeFly {
  /** Organization tokens and their organization. */
  orgTokens = new Map<string, string>([["FlyV1 fm2_orgtoken_for_tests", "personal"]]);
  /** App-scoped tokens: `orgs()` answers `[]`. */
  appTokens = new Set<string>();
  apps = new Map<string, FakeApp>();
  /** Names other organizations own. */
  takenNames = new Set<string>();
  /** Regions where `createMachine` fails with `machine_insufficient_capacity`. */
  capacityRegions = new Set<string>();
  /** What `regions()` answers: nearest first. */
  regionList = [
    { code: "iad", name: "Ashburn, Virginia (US)", priceMultiplier: 1 },
    { code: "fra", name: "Frankfurt, Germany", priceMultiplier: 1.154 },
    { code: "lhr", name: "London, United Kingdom", priceMultiplier: 1.135 },
  ];
  calls: string[] = [];
  /** What `start()` throws, when set. */
  startError: ProviderError | null = null;
  /** Deploy tokens come without their `FlyV1 ` scheme (the spec says they have it); Fly accepts them only with it. */
  deployTokenWithoutScheme = false;
  /** Fly refuses the deploy tokens it mints (HTTP 401). */
  deployTokensRefused = false;
  private seq = 0;

  provider(config: FlyProviderConfig): SetupFly {
    const fake = this;
    let appName = config.app;
    let machineId = config.machineId;
    const log = (s: string) => fake.calls.push(s);
    const org = (): string => {
      const o = fake.orgTokens.get(config.token) ?? (fake.appTokens.has(config.token) ? "" : undefined);
      if (o === undefined) throw new ProviderError("provider_auth_failed", "Fly rejected the token (HTTP 401)", { providerStatus: 401 });
      return o;
    };
    const app = (what: string): FakeApp => {
      if (appName === undefined) throw new ProviderError("machine_not_found", `${what}: no Fly app is configured; create it first`);
      const a = fake.apps.get(appName);
      // A deploy token (the router's FLY_API_TOKEN) works for its own app, sent as minted, with its scheme.
      if (a !== undefined && a.deployTokens.some((t) => t.token === config.token)) {
        if (fake.deployTokensRefused) throw new ProviderError("provider_auth_failed", "Fly rejected the token (HTTP 401)", { providerStatus: 401 });
        return a;
      }
      if (a === undefined || a.org !== org()) throw new ProviderError("machine_not_found", `${what}: the app or machine does not exist (HTTP 404)`);
      return a;
    };
    const bound = (what: string): { a: FakeApp; m: FakeMachine } => {
      const a = app(what);
      const m = a.machines.find((x) => x.id === machineId);
      if (m === undefined || m.state === "destroyed") throw new ProviderError("machine_not_found", `${what}: no Fly machine is configured`);
      return { a, m };
    };
    const tagOf = (image: string): string => {
      const t = MACHINE_IMAGE_REF.exec(image)?.[1];
      if (t === undefined) throw new TypeError(`image ${image} is not <repository>:<version>@sha256:<digest>`);
      return t;
    };
    const view = (m: FakeMachine): SetupMachine => ({ machineId: m.id, region: m.region, image: m.image, volumeId: m.volumeId, state: m.state });

    return {
      kind: "fly",
      async status() {
        const { m } = bound("read the machine status");
        return { state: m.state, providerState: m.state, region: m.region, size: null, image: m.image, updatedAt: 0, lastExit: null };
      },
      async start() {
        log(`start ${machineId}`);
        if (fake.startError !== null) throw fake.startError;
        bound("start the machine").m.state = "started";
      },
      async stop(opts = {}) {
        log(`stop ${machineId}`);
        if (opts.timeoutS !== undefined && (!Number.isInteger(opts.timeoutS) || opts.timeoutS < 1 || opts.timeoutS > 300)) throw new RangeError("timeoutS");
        const { m } = bound("stop the machine");
        if (!isDown(m.state)) m.state = "stopped";
      },
      async resize() {
        throw new Error("fake Fly: setup never resizes");
      },
      async sizes() {
        return [];
      },
      async orgs() {
        log("orgs");
        const o = org();
        return o === "" ? [] : [{ slug: o, name: o }];
      },
      async regions() {
        log("regions");
        org();
        return fake.regionList.map((r) => ({ ...r }));
      },
      async findApps(orgSlug) {
        log(`findApps ${orgSlug}`);
        org();
        return [...fake.apps.entries()].filter(([n, a]) => a.org === orgSlug && n.startsWith("lunafold-")).map(([n]) => n);
      },
      async createApp({ orgSlug, name }) {
        log(`createApp ${name}`);
        if (org() !== orgSlug) throw new ProviderError("provider_auth_failed", `the token cannot create apps in ${orgSlug}`);
        const existing = fake.apps.get(name);
        if (fake.takenNames.has(name) || (existing !== undefined && existing.org !== orgSlug)) {
          throw new ProviderError("invalid_state", `create the app: the app name ${name} is taken; choose another`, { providerStatus: 422 });
        }
        if (existing === undefined) {
          fake.apps.set(name, { org: orgSlug, volumes: [], machines: [], secrets: {}, secretsVersion: 0, deployTokens: [], updates: [], creates: [] });
        }
        appName = name;
        machineId = undefined;
        return { appName: name };
      },
      async createVolume({ region, sizeGb }) {
        log(`createVolume ${region} ${sizeGb}`);
        const a = app("create the volume");
        const reuse = a.volumes.find((v) => v.region === region && v.attachedMachineId === null);
        if (reuse !== undefined) return { volumeId: reuse.id };
        const v: FakeVolume = { id: `vol_${++fake.seq}`, name: "lunafold_data", region, sizeGb, attachedMachineId: null };
        a.volumes.push(v);
        return { volumeId: v.id };
      },
      async deleteVolume(volumeId) {
        log(`deleteVolume ${volumeId}`);
        const a = app("delete the volume");
        a.volumes = a.volumes.filter((v) => v.id !== volumeId);
      },
      async createMachine({ region, size, image, env, volumeId }) {
        log(`createMachine ${region}`);
        const version = tagOf(image);
        if (Object.keys(env).some((k) => k !== "LUNAFOLD_ROUTER_URL")) throw new TypeError("env holds only LUNAFOLD_ROUTER_URL");
        const a = app("create the machine");
        const runner = a.machines.find((x) => x.name === "lunafold-runner" && x.state !== "destroyed");
        if (runner !== undefined) {
          if (runner.region !== region) throw new ProviderError("invalid_state", `lunafold-runner already exists in ${runner.region}`);
          machineId = runner.id;
          return { machineId: runner.id };
        }
        if (fake.capacityRegions.has(region)) {
          throw new ProviderError("machine_insufficient_capacity", `create the machine: insufficient resources in ${region}`, { providerStatus: 412 });
        }
        const vol = a.volumes.find((v) => v.id === volumeId);
        if (vol === undefined || vol.attachedMachineId !== null || vol.region !== region) throw new ProviderError("invalid_state", "create the machine: bad volume");
        const m: FakeMachine = { id: `m${++fake.seq}`, name: "lunafold-runner", region, state: "stopped", image, size, env: { ...env }, volumeId, version };
        vol.attachedMachineId = m.id;
        a.machines.push(m);
        a.creates.push({ region, size, image, env: { ...env }, volumeId });
        machineId = m.id;
        return { machineId: m.id };
      },
      async findMachine() {
        log("findMachine");
        const a = app("find the runner machine");
        const alive = a.machines.filter((x) => x.state !== "destroyed");
        const m = alive.find((x) => x.id === machineId) ?? alive.find((x) => x.name === "lunafold-runner");
        if (m === undefined) return null;
        machineId = m.id;
        return view(m);
      },
      async updateImage(image) {
        log(`updateImage ${image}`);
        const version = tagOf(image);
        const { a, m } = bound("update the machine image");
        if (!isDown(m.state)) throw new ProviderError("invalid_state", `update the machine image: the machine must be stopped first (it is ${m.state})`);
        if (m.image === image && m.version === version) return;
        a.updates.push({ id: m.id, minSecretsVersion: null, skipLaunch: true, image });
        m.image = image;
        m.version = version;
      },
      async setSecrets(values) {
        log(`setSecrets ${Object.keys(values).sort().join(",")}`);
        const a = app("set the app secrets");
        const given = Object.keys(values);
        if (given.some((k) => values[k] === "")) throw new TypeError("secret values are non-empty");
        const creds = given.filter((k) => CREDENTIALS.includes(k));
        if (creds.length > 1) throw new TypeError("at most one agent credential");
        for (const c of creds) for (const other of CREDENTIALS) if (other !== c) delete a.secrets[other];
        Object.assign(a.secrets, values);
        return { version: ++a.secretsVersion };
      },
      async updateForSecrets(version, image) {
        log(`updateForSecrets ${version}`);
        const tag = tagOf(image);
        const { a, m } = bound("apply the new secrets to the machine");
        if (version > a.secretsVersion) throw new ProviderError("provider_error", "min_secrets_version is newer than the app's secrets");
        const running = m.state === "started";
        if (!running && !isDown(m.state)) throw new ProviderError("invalid_state", `the machine is ${m.state}; retry once it is stopped`);
        a.updates.push({ id: m.id, minSecretsVersion: version, skipLaunch: !running, image });
        m.image = image;
        m.version = tag;
      },
      async mintDeployToken({ expiryHours }) {
        log("mintDeployToken");
        const a = app("mint the deploy token");
        const token = `FlyV1 fm2_deploy${++fake.seq}`;
        a.deployTokens.push({ token, expiryHours });
        return { token: fake.deployTokenWithoutScheme ? token.slice("FlyV1 ".length) : token };
      },
      async destroy() {
        log("destroy");
        app("destroy the app");
        if (appName !== undefined) fake.apps.delete(appName);
      },
    };
  }
}
