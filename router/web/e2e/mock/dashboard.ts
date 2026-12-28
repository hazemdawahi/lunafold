import { D, type Device, type DeviceSync, type GuardConfirmation, type JobView, type Project } from "../../src/contract.ts";
import type { Write } from "./home.ts";
import { close } from "./keep.ts";
import { setProjects } from "./projects.ts";
import { createState, type State } from "./state.ts";
import { devicesOf } from "./story.ts";
import { setValues } from "./values.ts";

// The first screen of the workspace, one scene for each thing that it can say: whole workspaces with machines, their files,
// projects and jobs, and no session. All of it is made up.

export const DASHBOARD_SCENES = [
  "well",
  "two-jobs",
  "asleep",
  "away-files",
  "folder-missing",
  "storage-full",
  "moving",
  "unknown",
  "one-computer",
  "empty",
  "many",
  "servers",
  "five-jobs",
  "jobs-over",
  "delete",
  "kept",
] as const;
export type DashboardScene = (typeof DASHBOARD_SCENES)[number];

const PC = "dev_01m6b1qk4t7zc2n8r5vw3xhj9c";
const RENDER = "dev_01m6b1qk4t7zc2n8r5vw3xhj9b";
const SPARE = "dev_01m6b1qk4t7zc2n8r5vw3xhj9d";
/** The server's key for values, as its hello brings it. */
const SEAL_KEY = `B${"C".repeat(86)}`;

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const GB = 1024 ** 3;

const files = (patch: Partial<DeviceSync> = {}): DeviceSync => ({ reportedAt: Date.now(), state: "in_sync", up: 0, down: 0, lastSyncAt: Date.now() - 20 * SECOND, ...patch });
const sleeps = (d: Device, sync: Partial<DeviceSync>) => Object.assign(d, { presence: "sleeping", lastSeenAt: Date.now() - 3 * HOUR, fileSync: files({ state: "behind", ...sync }) });

/** What he carries, his desktop with a card of its own, and a rented server with a bigger one: all are on and in sync. */
function machines(st: State, now: number): { mac: Device; pc: Device; box: Device } {
  const { home: mac, server: box } = devicesOf(st);
  const there: Partial<Device> = { presence: "online", lastSeenAt: now, agents: [], fileSync: files() };
  Object.assign(mac, there, { name: "MacBook Air" });
  const pc: Device = { ...structuredClone(mac), deviceId: PC, name: "My PC", primary: false, os: "linux", arch: "amd64", hardware: { cpus: 24, memoryBytes: 64 * GB, gpus: [{ model: "RTX 4090", vramBytes: 24 * GB }] } };
  Object.assign(box, there, { name: "gpu-box", os: "linux", arch: "amd64", appVersion: mac.appVersion, sealKey: SEAL_KEY, hardware: { cpus: 32, memoryBytes: 200 * GB, gpus: [{ model: "H100", vramBytes: 80 * GB }] } });
  st.devices = [mac, pc, box];
  Object.assign(st.status.machine, { state: "ready", startedAt: now - 130 * MINUTE, lastError: null, retry: null });
  st.status.settings.storageBudgetBytes = D.doRoomBytes;
  st.status.storage = { kind: "do", usedBytes: 0.4 * GB };
  return { mac, pc, box };
}

/** The one linked folder with these projects, and nothing else in it. */
function folder(st: State, write: Write, roots: readonly string[]): string {
  const [space, ...others] = st.status.spaces;
  const { spaceId } = Object.assign(space!, { name: "dev", davName: "dev" });
  st.status.spaces.splice(1);
  for (const s of others) st.ns.delete(s.spaceId);
  Object.assign(st.ns.get(spaceId)!, { files: new Map(), history: new Map(), deleted: new Map(), locks: [] });
  for (const root of roots) write(spaceId, `${root}/README.md`, `# ${root}\n`);
  return spaceId;
}

/** Names as people have them: very long ones, one without a place to break, and some that are read from the right. */
export const HARD_NAMES = [
  "the-new-website-of-the-bakery-on-the-corner-with-orders-and-a-calendar",
  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "متجر-الكتب",
  "חנות-הספרים-2",
  "مشروع-تدريب-النموذج-الكبير-للبحث-في-كل-المستندات",
  "書店のウェブサイト",
];

/** A job as the hub will say it in the status: with no session, and with what it waits for. */
function job(spaceId: string, cwd: string, n: number, ago: number, more: Partial<JobView> & Pick<JobView, "name" | "deviceId">): JobView {
  const now = Date.now();
  return { jobId: `job_01m9${String(n).padStart(22, "0")}`, spaceId, cwd, startedAt: now - ago, endedAt: null, asOf: now, ...more };
}

function jobsIn(scene: DashboardScene, ns: string, now: number, { pc, box }: { pc: Device; box: Device }): JobView[] {
  const train = job(ns, "ml-training", 1, 128 * MINUTE, { name: "python train.py", deviceId: pc.deviceId, done: 64, total: 100 });
  const tests = job(ns, "backend", 2, 3 * MINUTE, { name: "pytest", deviceId: box.deviceId });
  if (scene === "two-jobs") return [train, tests];
  if (scene === "five-jobs")
    return [
      train,
      tests,
      job(ns, "website", 3, 9 * MINUTE, { name: "npm run build", deviceId: pc.deviceId }),
      job(ns, "backend", 4, 40 * MINUTE, { name: "npm run migrate", deviceId: pc.deviceId, endedAt: now - 38 * MINUTE, failed: true }),
      job(ns, "dashboard", 5, 2 * MINUTE, { name: "npm run import", deviceId: box.deviceId, waits: "env" }),
    ];
  return [
    { ...tests, startedAt: now - 40 * MINUTE, endedAt: now - 31 * MINUTE },
    { ...train, startedAt: now - 5 * HOUR, endedAt: now - HOUR },
  ];
}

/** Puts a scene in place. The server tells the pages that are open. */
export function setDashboard(st: State, write: Write, scene: DashboardScene): void {
  const now = Date.now();
  // One scene can follow another: each begins with the machines of the seed.
  const { status: seed, guards: [heldDelete] } = createState();
  st.devices = seed.devices;
  st.status.machine = seed.machine;
  const m = machines(st, now);
  st.guards = [];
  st.status.warnings = [];
  for (const seeded of [st.sessions, st.events, st.requests, st.retainedFrom]) seeded.clear();
  let roots = ["ml-training", "backend", "dashboard", "website"];
  st.kept = [];
  delete st.keepSays;
  if (scene === "empty") roots = [];
  if (scene === "many") roots = [...HARD_NAMES, ...Array.from({ length: 54 }, (_, i) => `project-${String(i + 1).padStart(2, "0")}`)];
  const ns = folder(st, write, roots);
  // The server has what ran there (server-projects.md §6): the first two.
  let servers: Record<string, string[]> = Object.fromEntries(roots.slice(0, 2).map((root) => [root, [m.box.deviceId]]));

  switch (scene) {
    case "two-jobs":
      // The model trains on the desktop, the tests run on the server, and the MacBook is closed.
      sleeps(m.mac, { down: 2, behindSince: now - 3 * MINUTE });
      break;
    case "asleep":
      sleeps(m.mac, { down: 12, behindSince: now - 2 * HOUR });
      break;
    case "away-files":
      sleeps(m.mac, { up: 3, oldestUpAt: now - 3 * HOUR });
      break;
    case "folder-missing":
      m.pc.fileSync = files({ state: "folder_missing", spaceId: ns, lastSyncAt: now - DAY });
      break;
    case "storage-full":
      st.status.storage = { kind: "do", usedBytes: 3e9, waiting: { bytes: 4.7e9, files: 41_200, for: "room", deviceId: m.mac.deviceId } };
      m.mac.fileSync = files({ state: "waiting", up: 41_200, waiting: { bytes: 4.7e9, files: 41_200, for: "room" } });
      break;
    case "moving":
      m.box.fileSync = files({ state: "moving", down: 212 });
      break;
    case "unknown":
      m.pc.fileSync = files({ state: "unknown" });
      break;
    case "one-computer":
    case "empty":
      st.devices = [m.mac];
      Object.assign(st.status.machine, { provider: "none", state: "not_configured", deviceId: null, startedAt: null });
      break;
    case "servers": {
      const like = structuredClone(m.box);
      st.devices.push({ ...like, deviceId: RENDER, name: "render-box", hardware: { cpus: 16, memoryBytes: 64 * GB } }, { ...like, deviceId: SPARE, name: "spare-box", hardware: { cpus: 8, memoryBytes: 32 * GB } });
      servers = { "ml-training": [m.box.deviceId, RENDER], backend: [m.box.deviceId], website: [RENDER] };
      break;
    }
    case "delete": {
      const principal = { kind: "device", id: m.pc.deviceId, name: m.pc.name } as GuardConfirmation["principal"];
      st.guards = [{ ...heldDelete!, namespace: ns, principal, state: "pending", createdAt: now - 2 * HOUR, expiresAt: now + 5 * DAY, samplePaths: ["website/img/1.jpg", "website/img/2.jpg", "website/img/3.jpg"] }];
      m.pc.fileSync = files({ state: "waiting", spaceId: ns });
      break;
    }
    default:
      break;
  }

  delete st.status.jobs;
  if (scene === "two-jobs" || scene === "five-jobs" || scene === "jobs-over") st.status.jobs = jobsIn(scene, ns, now, m);
  // The project of the job that waits has names in its .env file, and no yes for the server.
  if (scene === "five-jobs") setValues(st, { files: [{ spaceId: ns, root: "dashboard", name: ".env", names: ["DATABASE_URL", "STRIPE_KEY", "SESSION_SECRET"], by: m.mac.deviceId, at: 1, copies: [] }] });
  // The first one was used last.
  setProjects(st, roots.map((root, i): Partial<Project> & { root: string } => ({ root, lastActivityAt: now - (i + 1) * HOUR, servers: servers[root] ?? [] })));
  // One that the hub had and has closed, and two that it never had.
  if (scene === "kept") {
    close(st, ns, "website", m.mac.deviceId, now - 5 * HOUR);
    m.mac.keptHere = 1;
    m.pc.keptHere = 2;
  }
}
