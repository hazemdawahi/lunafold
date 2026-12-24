import type { AgentAuthStatus, Device, GuardConfirmation, SessionDetail } from "../../src/contract.ts";
import type { Reported } from "../../src/state/machineFacts.ts";
import type { State } from "./state.ts";
import { commandOptions, configOptions, devicesOf, sessionOf, Story } from "./story.ts";

// Whole scenes for the mock hub, as an owner would find his workspace: a busy day, a quiet one, the first one, and the minute
// in which setup ends. A
// scene takes the place of the seeded sessions; the seed stays as it is for every other test. No Node here, and every
// device comes from the state or is added to it.

export type Scene = "busy" | "quiet" | "first" | "setup";
export const SCENES: readonly Scene[] = ["busy", "quiet", "first", "setup"];

/** The sessions of the scenes, for a test that opens or changes one. */
export const SCENE = {
  /** Asks to run a command on the server. */
  search: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c01",
  /** Asks to run a command on the computer, which needs the owner's unlock. */
  orders: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c02",
  /** Asks a question with three choices. */
  charts: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c03",
  /** Works on the server. */
  sync: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c04",
  /** Waits for the computer that sleeps. */
  notes: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c05",
  /** Stopped by an error. */
  upgrade: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c06",
  /** Stopped by the owner's own limit on servers. */
  photos: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c07",
  checkout: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c08",
  readme: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c09",
  trip: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c10",
  login: "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c11",
} as const;

/** The first session of a workspace that was just set up: typed in a terminal on its computer. */
export const FIRST = "a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c20";

/** The machines a scene adds to the two of the seed. */
export const SECOND_COMPUTER = "dev_01m6b1qk4t7zc2n8r5vw3xhj9a";
export const SECOND_SERVER = "dev_01m6b1qk4t7zc2n8r5vw3xhj9b";

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const GB = 1024 ** 3;

/** Writes a text file into a space, as a machine would. */
export type Write = (ns: string, path: string, text: string) => void;

const NOTES = "# Ideas\n\n- A search that also finds typos\n- One page for all orders\n";
const NOTES_ELSEWHERE = "# Ideas\n\n- A search that also finds typos\n- One page for all orders\n- Pictures in reviews\n";

/** Two computers and two servers: one of each is there, the other sleeps or is off. The server that is there is a strong one. */
function machines(st: State, now: number): { home: Device; server: Device; air: Device } {
  const { home, server } = devicesOf(st);
  Object.assign(home, { presence: "online", lastSeenAt: now });
  Object.assign(server, { name: "build-box", presence: "online", lastSeenAt: now, os: "linux", arch: "amd64", appVersion: home.appVersion });
  const air: Device = { ...home, deviceId: SECOND_COMPUTER, name: "MacBook Air", primary: false, presence: "sleeping", lastSeenAt: now - 3 * HOUR, createdAt: now - 20 * DAY };
  const spare: Device = { ...server, deviceId: SECOND_SERVER, name: "render-box", presence: "offline", lastSeenAt: now - 2 * DAY, createdAt: now - 9 * DAY };
  Object.assign(server, { hardware: { cpus: 16, memoryBytes: 64 * GB } } satisfies Partial<Reported>);
  st.devices = [home, server, air, spare];
  Object.assign(st.status.machine, { state: "ready", startedAt: now - 5 * HOUR, lastError: null, retry: null });
  return { home, server, air };
}

/** One linked folder, "dev", with three projects; no copy of a file that two machines changed. */
function folder(st: State, write: Write): string {
  const space = st.status.spaces[0]!;
  Object.assign(space, { name: "dev", davName: "dev" });
  for (const s of st.status.spaces.splice(1)) st.ns.delete(s.spaceId);
  const files = st.ns.get(space.spaceId)!.files;
  for (const [path, rec] of files) if (rec.entry.conflictOf) files.delete(path);
  write(space.spaceId, "shop/README.md", "# Shop\n\nThe web shop: the pages, the API and the database.\n");
  write(space.spaceId, "shop/src/search.ts", "export function search(words: string[]) {\n  return index.filter((p) => words.every((w) => p.text.includes(w)));\n}\n");
  write(space.spaceId, "lunafold/README.md", "# Lunafold\n");
  write(space.spaceId, "lunafold/app/sync.go", "package app\n");
  write(space.spaceId, "notes/ideas.md", NOTES);
  write(space.spaceId, "notes/trip.md", "# January\n\n- Trains\n- A room with a kitchen\n");
  return space.spaceId;
}

const idle = (st: State, ns: string, now: number): SessionDetail[] => {
  const { home, server } = devicesOf(st);
  const checkout = new Story(SCENE.checkout, server, ns, now - 26 * HOUR)
    .ask("How does the checkout work, from the cart to the receipt?")
    .did({ title: "Read shop/src/checkout.ts", kind: "read", files: ["shop/src/checkout.ts"], output: "export async function checkout(cart: Cart) { … }" })
    .say("The checkout has **three steps**: it holds the stock, charges the card and writes the order. The receipt is sent by a job, so a slow mail server never holds up a customer.")
    .end();
  const readme = new Story(SCENE.readme, home, ns, now - 30 * HOUR)
    .ask("Write a README for the command line.")
    .did({ title: "Write lunafold/README.md", kind: "edit", files: ["lunafold/README.md"], diff: { path: "lunafold/README.md", oldText: null, newText: "# Lunafold\n\nRun `lunafold status` first.\n" } })
    .say("The README is written: how to install it, the five commands and where the logs are.")
    .end();
  const trip = new Story(SCENE.trip, home, ns, now - 3 * DAY)
    .ask("Plan three days in January from notes/trip.md. No planes.")
    .say("I put a plan with trains and two rooms into `notes/trip.md`. The second day has room for a museum if it rains.")
    .end();
  const login = new Story(SCENE.login, server, ns, now - 12 * DAY).ask("The login sends people to the wrong page.").say("Fixed: it kept the address of the page before the login.").end();
  return [
    sessionOf(checkout, "Explain the checkout", "shop"),
    sessionOf(readme, "Write a README for the CLI", "lunafold"),
    sessionOf(trip, "Plan the January trip", "notes"),
    sessionOf(login, "Fix the login redirect", "shop", { archived: true }),
  ].map((s, i) => withEvents(st, s, [checkout, readme, trip, login][i]!));
};

function withEvents(st: State, s: SessionDetail, story: Story): SessionDetail {
  st.events.set(s.sessionId, story.events);
  return s;
}

function sync(st: State, ns: string, now: number): SessionDetail {
  const { server } = devicesOf(st);
  const story = new Story(SCENE.sync, server, ns, now - 6 * MINUTE)
    .ask("The sync test fails about once in twenty runs. Find out why.")
    .say("I'll run it many times and watch where it stops.")
    .did({ title: "go test -count=50 ./sync", kind: "execute", input: { command: "go test -count=50 ./sync", description: "Run the sync tests 50 times" }, output: "--- FAIL: TestBurst (2.01s)\nFAIL", failed: true })
    .say("It fails when a second change arrives while the first is still written. I'm writing a test for exactly that.")
    .doing({ title: "Edit lunafold/app/sync_test.go", kind: "edit", files: ["lunafold/app/sync_test.go"] });
  story.at = now - 5 * SECOND;
  return withEvents(st, sessionOf(story, "Find the flaky sync test", "lunafold", { lastActivityAt: now - 5 * SECOND, updatedAt: now - 5 * SECOND }), story);
}

function busy(st: State, ns: string, now: number, m: ReturnType<typeof machines>): SessionDetail[] {
  const search = new Story(SCENE.search, m.server, ns, now - 9 * MINUTE)
    .ask("The product search is slow. Make it fast and show me the numbers.")
    .did({ title: "Read shop/src/search.ts", kind: "read", files: ["shop/src/search.ts"], output: "return index.filter((p) => words.every((w) => p.text.includes(w)));" })
    .say("Every search reads all products. An index by word fixes that. I'll measure it before and after.")
    .asksFor({ title: "npm run bench -- search", kind: "execute", input: { command: "npm run bench -- search", description: "Measure the search" } }, commandOptions("npm run bench"));
  const orders = new Story(SCENE.orders, m.home, ns, now - 5 * MINUTE)
    .ask("Rename the column `total` of the orders to `amount`.")
    .say("The migration is written. It changes the database on this computer.")
    .asksFor({ title: "npm run migrate", kind: "execute", input: { command: "npm run migrate", description: "Rename the column in the local database" } }, commandOptions("npm run migrate"));
  const charts = new Story(SCENE.charts, m.server, ns, now - 3 * MINUTE)
    .ask("Add a chart of the sales per week to the dashboard.")
    .asksWhich("Which library should draw the chart?", "Library", { Recharts: "Made for React, and the dashboard uses it already", "Chart.js": "Draws on a canvas", "Plain SVG": "Nothing to install, more code to keep" });
  const notes = new Story(SCENE.notes, m.air, ns, now - 3 * HOUR).ask("Turn notes/ideas.md into a list of tasks.").say("I sorted the ideas by how much work they are.").end();
  const upgrade = new Story(SCENE.upgrade, m.server, ns, now - 50 * MINUTE).ask("Upgrade the dependencies and fix what breaks.").say("Two packages have a new major version. I start with the smaller one.").end("cancelled");
  const photos = new Story(SCENE.photos, m.server, ns, now - 80 * MINUTE).ask("Sort the photos by year.").say("There are 4,210 of them. I sort them in groups of 200.").end("cancelled");
  return [
    withEvents(st, sessionOf(search, "Speed up the product search", "shop"), search),
    withEvents(st, sessionOf(orders, "Rename a column of the orders", "shop"), orders),
    withEvents(st, sessionOf(charts, "Add a sales chart", "shop"), charts),
    sync(st, ns, now),
    withEvents(st, sessionOf(notes, "Turn the ideas into tasks", "notes", { state: "paused", pausedReason: "laptop_away", registeredByDeviceId: m.air.deviceId }), notes),
    withEvents(st, sessionOf(upgrade, "Upgrade the dependencies", "lunafold", { state: "error", errorReason: "agent_crashed", errorMessage: "claude ended with code 1" }), upgrade),
    withEvents(st, sessionOf(photos, "Sort the photo archive", "notes", { state: "paused", pausedReason: "budget_exceeded" }), photos),
  ];
}

/** Puts a scene in place. The server tells the pages that are open. */
export function setScene(st: State, scene: Scene, write: Write): void {
  const now = Date.now();
  const m = machines(st, now);
  const ns = folder(st, write);
  const [heldDelete] = st.guards;
  st.status.warnings = [];
  st.guards = [];
  st.sessions.clear();
  st.events.clear();
  st.requests.clear();
  st.retainedFrom.clear();
  if (scene === "first") return;
  if (scene === "setup") return justSetUp(st, m.home);
  const list = [...(scene === "busy" ? busy(st, ns, now, m) : [sync(st, ns, now)]), ...idle(st, ns, now)];
  for (const s of list) st.sessions.set(s.sessionId, s);
  if (scene === "quiet") return;
  if (heldDelete) {
    const principal = { kind: "device", id: m.air.deviceId, name: m.air.name } as GuardConfirmation["principal"];
    st.guards = [{ ...heldDelete, namespace: ns, principal, state: "pending", createdAt: now - 2 * HOUR, expiresAt: now + 5 * DAY, samplePaths: ["photos/2024/img_0001.jpg", "photos/2024/img_0002.jpg", "photos/2024/img_0003.jpg"] }];
  }
  const day = new Date(now).toISOString().slice(0, 10);
  const copy = `notes/ideas (conflict from ${m.air.name} ${day} 091500).md`;
  write(ns, copy, NOTES_ELSEWHERE);
  const entry = st.ns.get(ns)!.files.get(copy)!.entry;
  Object.assign(entry, { conflictOf: { path: "notes/ideas.md", deviceName: m.air.name, at: now - 25 * MINUTE }, deviceId: m.air.deviceId, deviceName: m.air.name });
}

/** One computer, whose program has not said hello yet, and no server. */
function justSetUp(st: State, home: Device): void {
  st.devices = [Object.assign(home, { name: "MacBook Pro", presence: "offline", lastSeenAt: null, agents: [], createdAt: Date.now() - MINUTE })];
  Object.assign(st.status.machine, { provider: "none", state: "not_configured", deviceId: null, startedAt: null });
}

/** The owner asks something in a terminal on his computer: the session, whose reply is about to come. */
export function askInTerminal(st: State, sessionId: string, at = Date.now()): SessionDetail {
  const home = st.devices[0]!;
  const story = new Story(sessionId, home, st.status.spaces[0]!.spaceId, at).ask("What is in this folder?");
  return withEvents(st, sessionOf(story, "What is in this folder?", "shop", { registeredByDeviceId: home.deviceId, lastActivityAt: at, updatedAt: at }), story);
}

/** The agents that are signed in on the machines that are there. */
export function setAgents(st: State, agents: readonly string[]): void {
  const checkedAt = Date.now();
  const agent = (kind: string): AgentAuthStatus => ({ agent: kind, kind: "subscription", method: null, ok: true, cliVersion: null, adapterVersion: null, credentialSetAt: null, loginExpiresAt: null, warnings: [], checkedAt }) as unknown as AgentAuthStatus;
  for (const d of st.devices) d.agents = d.presence === "online" ? agents.map(agent) : [];
}

/** A second agent beside Claude: what the page shows once there is more than one. */
export const secondAgent = (st: State, on: boolean): void => setAgents(st, on ? ["claude", SECOND_AGENT] : []);
export const SECOND_AGENT = "codex";

/** Whether an agent can start a session: the first one, and the second while it is signed in somewhere. */
export function knowsAgent(st: State, kind: unknown): kind is string {
  return kind === "claude" || (typeof kind === "string" && st.devices.some((d) => d.agents.some((a) => a.agent === kind && a.ok)));
}

/** What a session of another agent says about itself: its own models. */
export function asAgent(s: SessionDetail, kind: string): void {
  if (kind !== s.agent) Object.assign(s, { agent: kind, configOptions: configOptions(kind) });
}
