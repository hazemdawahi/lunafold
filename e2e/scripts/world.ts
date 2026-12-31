// The two computers of scripts.test.ts: the old one had a database for each project and is gone for good, the new one gets
// the projects, their packages, their .env and their databases, new and empty. Docker is a stand-in (src/docker-stand-in.ts),
// npm is the real one, and each script writes down that it ran, in the home folder of the computer.
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { WORK_HERE, type Wanted } from "../src/coming-back.ts";
import { roomFor } from "../src/disk-image.ts";
import { Databases, Docker, type Composed } from "../src/docker-stand-in.ts";
import type { Downloads } from "../src/downloads.ts";
import { runOnce, type Laptop } from "../src/instances.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { gone, Hub, hubText, installs, lastTouched, newestFirst, startsWithProjects, switches, toldAll } from "../src/new-laptop.ts";
import { git, makeSetup, put, work, writeSession, type OldSession } from "../src/old-laptop.ts";
import { bringWith, letInWithKey, stepUpWithKey, type OpenKey } from "../src/owner-key.ts";
import type { Stack } from "../src/stack.ts";
import { waitFor } from "../src/wait.ts";

/** shop has its own address, real the one of a server elsewhere, bad a script that fails, blog nothing that fills it. */
export const PROJECTS = ["shop", "real", "bad", "blog"] as const;
export type Project = (typeof PROJECTS)[number];

const STEP = `import { appendFileSync } from "node:fs";
import { basename } from "node:path";
appendFileSync(process.env.HOME + "/ran.txt", [basename(process.cwd()), process.argv[2], process.env.DATABASE_URL].join(" ") + "\\n");
if (basename(process.cwd()) === "bad") {
  console.error('error: relation "orders" already exists');
  process.exit(1);
}
`;
/** Beside `node_modules` and `.env`. */
export const OWN_SCRIPTS = { "db:seed": "node db/step.mjs seed", "db:migrate": "node db/step.mjs migrate" };
export const STEP_FILE = { "db/step.mjs": STEP };

export const addressOf = (port: number): string => `postgres://postgres:postgres@localhost:${port}/postgres`;
export const ELSEWHERE = "postgres://shop:quartz-5521@db.example.com:5432/shop";

/** What ran on this computer, line by line. */
export const ran = (c: { home: string }): string[] => {
  const at = join(c.home, "ran.txt");
  return existsSync(at) ? readFileSync(at, "utf8").trimEnd().split("\n") : [];
};

const compose = (port: number): string =>
  `services:\n  db:\n    image: postgres:18-alpine\n    environment:\n      POSTGRES_PASSWORD: postgres\n    ports: ["${port}:5432"]\n    volumes: ["data:/var/lib/postgresql"]\nvolumes:\n  data:\n`;
/** The same in Compose's own words. */
const composed = (project: string, port: number) => (): Composed => ({
  name: project,
  services: {
    db: {
      command: null, entrypoint: null, environment: { POSTGRES_PASSWORD: "postgres" }, image: "postgres:18-alpine", networks: { default: null },
      ports: [{ mode: "ingress", target: 5432, published: String(port), protocol: "tcp" }],
      volumes: [{ type: "volume", source: "data", target: "/var/lib/postgresql", volume: {} }],
    },
  },
  networks: { default: { name: `${project}_default`, ipam: {} } },
  volumes: { data: { name: `${project}_data` } },
});

/** A project of the old computer with its last session there. */
export function makeProject(c: Laptop, project: string, days: number, files: Record<string, string>): OldSession {
  put(c.spacePath, `${project}/README.md`, `# ${project}\n`);
  put(c.spacePath, `${project}/.gitignore`, ".env\nnode_modules/\n");
  for (const [path, text] of Object.entries(files)) put(c.spacePath, `${project}/${path}`, text);
  git(c.home, join(c.spacePath, project), "init", "--quiet", "--template=", "--initial-branch=main");
  git(c.home, join(c.spacePath, project), "add", ".");
  git(c.home, join(c.spacePath, project), "commit", "--quiet", "-m", `Start ${project}`);
  return writeSession(c.claudeConfigDir, c.spacePath, { project, days, title: `Work in ${project}` });
}

export interface NewWorld {
  next: NewComputer;
  docker: Docker;
  want: Wanted;
  ports: Record<Project, number>;
}

/** The old computer works, is gone, and the new one has joined with all of its files. Its databases are on their way. */
export async function newWorld(s: Stack, downloads: Downloads, until: <T extends { stop(): Promise<void> }>(x: T) => T): Promise<NewWorld> {
  const old = s.laptop as Laptop;
  await old.stop();
  const free = await Databases.free(PROJECTS.length);
  const ports = Object.fromEntries(PROJECTS.map((p, i) => [p, free[i]])) as Record<Project, number>;
  makeSetup(old);
  const sessions = PROJECTS.map((project, i) => makeProject(old, project, i + 1, {
    ...downloads.project(`${project}-kit`, project, project === "blog" ? {} : { scripts: OWN_SCRIPTS }),
    ...(project !== "blog" && { ...STEP_FILE, ".env": `DATABASE_URL=${project === "real" ? ELSEWHERE : addressOf(ports[project])}\n` }),
    "compose.yaml": compose(ports[project]),
  }));
  for (const project of PROJECTS) {
    await installs(old, project);
    lastTouched(join(old.spacePath, project), 30);
  }
  const files = (c: Laptop, docker: Docker): void => {
    for (const project of PROJECTS) docker.files.set(join(c.spacePath, project, "compose.yaml"), composed(project, ports[project]));
  };
  const his = until(await Docker.make());
  files(old, his);
  await his.appear().open();
  for (const project of PROJECTS) await his.up(join(old.spacePath, project, "compose.yaml"));
  old.o.env = { ...switches(downloads, null, 10), LUNAFOLD_TEST_DOCKER: his.program };
  await startsWithProjects(s, old);
  await waitFor("its list has the four databases and the four installs", async (seen) => {
    const text = await hubText(s, old, `config/devices/${s.boot.laptop.device.deviceId}/manifest.json`).catch(() => "{}");
    seen.value = { text, docker: his.calls.map((c) => c.line) };
    const list = JSON.parse(text) as { databases?: unknown[]; installed?: unknown[] };
    return list.databases?.length === PROJECTS.length && list.installed?.length === PROJECTS.length ? true : undefined;
  }, { timeoutMs: 120_000, intervalMs: 1_000 });

  const values = PROJECTS.filter((p) => p !== "blog").map((p) => `${p}/.env`);
  const made = await stepUpWithKey(s.phone);
  const { passkeyId } = await s.phone.me();
  await waitFor("a copy of every .env for the owner's key", async (seen) => {
    const known = (await s.phone.values()).files;
    seen.value = known.map((f) => `${f.root}/${f.name}`);
    return values.every((p) => known.some((f) => `${f.root}/${f.name}` === p && f.copies.some((c) => c.to === passkeyId && c.sealKey === made))) ? true : undefined;
  }, { timeoutMs: 120_000 });
  await new Hub(s).hasAll(old, sessions, ["the list"]);
  await toldAll(s, sessions);
  await his.databases.stop(); // both computers are this machine

  let next: NewComputer | null = null;
  let docker: Docker | null = null;
  const is = (project: string): boolean => next !== null && docker !== null && existsSync(join(next.spacePath, project, "node_modules", `${project}-kit`, "index.js")) && docker.containers.some((c) => c.name === `${project}-db-1`);
  const want: Wanted = { files: work(old.spacePath), folders: [...PROJECTS], sessions: newestFirst(sessions), tools: [], ready: { projects: [...PROJECTS], is } };
  const dir = await gone(s);
  await old.control.close();
  roomFor(s, dir);
  docker = until(await Docker.make());
  next = s.newComputer("MacBook-Air.local", { dir, env: { ...switches(downloads, null, 10), LUNAFOLD_TEST_DOCKER: docker.program } });
  let key: OpenKey | null = null;
  const { back } = await new Hub(s).join(next, null, want, async (id, number) => (key = await letInWithKey(s.phone, id, number)));
  if ((await bringWith(s.phone, s.boot.deploymentId, next.deviceId as string, key)) !== values.length) throw new Error("the .env files did not come");
  await back.says(WORK_HERE, 240_000);
  files(next, docker);
  await docker.appear().open();
  return { next, docker, want, ports };
}

/** `lunafold back --look` as a person has it, in a terminal, where somebody presses Enter for everything. */
export async function entersAll(c: NewComputer, more: Record<string, string>): Promise<string> {
  const keys = join(c.home, "keys");
  writeFileSync(keys, "\n".repeat(20));
  const inTerminal = process.platform === "darwin" ? 'script -q /dev/null "$@"' : 'script -qec "$*" /dev/null';
  const r = await runOnce("/bin/sh", ["-c", `exec ${inTerminal} < "$KEYS"`, "sh", c.lunafold, "back", "--look"], { ...c.env(), ...more, KEYS: keys }, "", c.home);
  return `${r.stdout}${r.stderr}`;
}
