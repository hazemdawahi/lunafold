import { D, type Device } from "../../src/contract.ts";
import { asAgent, setAgents, type Write } from "./home.ts";
import { offerModels } from "./start.ts";
import type { State } from "./state.ts";
import { commandOptions, devicesOf, sessionOf, Story } from "./story.ts";

// The sample workspace of every public picture. One story, the same everywhere: the demo is tomorrow, and the search
// model is too big for the PC's card. Three machines, each with the work it is good at: the MacBook Air builds the demo
// page with Claude, My PC prepares the test data with OpenCode, and gpu-box trains the search model with Codex. Claude is
// never shown at training work. All of it is made up. No Node here.

/** The sessions of the scene, for a test or a script that opens one. */
export const PICTURE = {
  /** gpu-box, Codex: trains. In the moment `done` the training has ended. */
  train: "c7a1f0d4-3b52-4e8a-9c16-5d2f8b3e1a01",
  /** MacBook Air, Claude: builds the demo page. In the moment `ask` it has repaired something, and asks to commit. */
  page: "c7a1f0d4-3b52-4e8a-9c16-5d2f8b3e1a02",
  /** My PC, OpenCode: prepares the test data. */
  data: "c7a1f0d4-3b52-4e8a-9c16-5d2f8b3e1a03",
  /** gpu-box, Claude, only in the moment `ready`: the demo has just got ready there. */
  ready: "c7a1f0d4-3b52-4e8a-9c16-5d2f8b3e1a04",
} as const;

/** `work`: all three work. `done`: the training has ended. `ask`: Claude asks to commit. `ready`: the demo runs on gpu-box for the first time. */
export const MOMENTS = ["work", "done", "ask", "ready"] as const;
export type Moment = (typeof MOMENTS)[number];

/** The agents an owner can pick from, in the order of the list. */
const AGENTS = ["claude", "codex", "opencode", "antigravity"];

/** My PC. */
export const PC = "dev_01m6b1qk4t7zc2n8r5vw3xhj9c";
const SECOND = 1000;
const MINUTE = 60 * SECOND;
const GB = 1024 ** 3;

/** What he can carry, his desktop with a card of its own, and a rented server with a bigger one. */
function machines(st: State, now: number): { mac: Device; pc: Device; server: Device } {
  const { home: mac, server } = devicesOf(st);
  const there: Partial<Device> = { presence: "online", lastSeenAt: now };
  Object.assign(mac, there, { name: "MacBook Air" });
  const pc: Device = { ...mac, deviceId: PC, name: "My PC", primary: false, os: "linux", arch: "amd64" };
  Object.assign(pc, { hardware: { cpus: 24, memoryBytes: 64 * GB, gpus: [{ model: "RTX 4090", vramBytes: 24 * GB }] } } satisfies Partial<Device>);
  Object.assign(server, there, { name: "gpu-box", os: "linux", arch: "amd64", appVersion: mac.appVersion, hardware: { cpus: 32, memoryBytes: 200 * GB, gpus: [{ model: "H100", vramBytes: 80 * GB }] } } satisfies Partial<Device>);
  st.devices = [mac, pc, server];
  Object.assign(st.status.machine, { state: "ready", startedAt: now - 130 * MINUTE, lastError: null, retry: null });
  // The hub has the storage that is free without a card.
  st.status.settings.storageBudgetBytes = D.doRoomBytes;
  st.status.storage = { kind: "do", usedBytes: st.status.spaces[0]!.totalBytes };
  return { mac, pc, server };
}

const LINES = "  const hits = rank(words);\n  return hits.slice(1, 10);\n";
const REPAIRED = LINES.replace("(1,", "(0,");

/** One linked folder with the two projects, and nothing else in it. */
function folder(st: State, write: Write): string {
  const [space, ...others] = st.status.spaces;
  const { spaceId } = Object.assign(space!, { name: "my-workspace", davName: "my-workspace" });
  st.status.spaces.splice(1);
  for (const s of others) st.ns.delete(s.spaceId);
  Object.assign(st.ns.get(spaceId)!, { files: new Map(), history: new Map(), deleted: new Map(), locks: [] });
  write(spaceId, "demo/src/search.ts", `export function search(words: string[]) {\n${REPAIRED}}\n`);
  write(spaceId, "search-model/train.py", "import torch\n");
  return spaceId;
}

const running = (command: string, description: string) => ({ title: command, kind: "execute", input: { command, description } });

/** The demo page: the first result is missing. Its repair, the tests, and the commit that waits for a yes. */
function repair(on: Device, ns: string, now: number): Story {
  const commit = 'git commit -am "Show the first result"';
  return new Story(PICTURE.page, on, ns, now - 9 * MINUTE)
    .ask("Build the demo page.")
    .did({ title: "Write demo/index.html", kind: "edit", files: ["demo/index.html"] })
    .say("It's there: a search field, and the ten best results under it.")
    .end()
    .ask("The first result is missing. Fix it.")
    .say("Found it. It skips the first one.")
    .did({ title: "Edit demo/src/search.ts", kind: "edit", files: ["demo/src/search.ts"], diff: { path: "demo/src/search.ts", oldText: LINES, newText: REPAIRED } })
    .did({ ...running("npm test -- search", "Run the search tests"), output: "Test Files  3 passed (3)\n     Tests  24 passed (24)" })
    .say("All 24 tests pass.")
    .asksFor({ title: commit, kind: "execute", input: { command: commit } }, commandOptions("git commit"));
}

/** The training of the search model: it runs for two hours now, or it has ended and the model is there. */
function training(on: Device, ns: string, now: number, ended: boolean): Story {
  const train = running("python train.py", "Train the model");
  const story = new Story(PICTURE.train, on, ns, now - 128 * MINUTE)
    .ask("Train the search model.")
    .say("It needs 40 GB, and your PC's card has 24.")
    .say("gpu-box has 80 GB, so it fits. I'm starting it now.");
  if (!ended) return story.doing(train);
  return story.did({ ...train, output: "saved search-model/model.pt" }).say("The training is done. The model is saved as `model.pt`.").end();
}

/** Its two projects, for a workspace without a session to name them. */
export const PICTURE_PROJECTS = [{ root: "demo" }, { root: "search-model" }];

/** Puts the scene in place of the seed. The server tells the pages that are open. Without `ourSessions` it has the same machines and projects, and no session. */
export function setPicture(st: State, write: Write, moment: Moment, ourSessions = true): void {
  const now = Date.now();
  const { mac, pc, server } = machines(st, now);
  st.kept = [];
  const ns = folder(st, write);
  st.status.warnings = [];
  if (ourSessions) st.status.agentSessions = true;
  else delete st.status.agentSessions;
  st.guards = [];
  for (const seeded of [st.sessions, st.events, st.requests, st.retainedFrom]) seeded.clear();

  const train = training(server, ns, now, moment === "done");
  const page =
    moment === "ask"
      ? repair(mac, ns, now)
      : new Story(PICTURE.page, mac, ns, now - 6 * MINUTE).ask("Build the demo page.").say("I'll start with the search field.").doing(running("npm run dev", "Show the page"));
  const data = new Story(PICTURE.data, pc, ns, now - 41 * MINUTE)
    .ask("Prepare the test data.")
    .say("I'll use your PC's card for it.")
    .doing(running("python prepare.py", "Prepare the data"));
  const ready = new Story(PICTURE.ready, server, ns, now - 2 * MINUTE)
    .ask("Connect the demo to the model.")
    .note("notice:ready:demo:begin", "Getting demo ready", "Node 22, packages (npm), Postgres")
    .note("notice:ready:demo:end", "demo is ready", "") // no time: nobody measured this one
    .say("The demo runs here now, and all 24 tests pass. I'll connect the search field next.");

  const stories: Array<[story: Story, title: string, project: string, agent: string]> = [
    [train, "Train the search model", "search-model", "codex"],
    [page, "Build the demo page", "demo", "claude"],
    [data, "Prepare the test data", "search-model", "opencode"],
  ];
  if (moment === "ready") stories.push([ready, "Connect the demo page", "demo", "claude"]);
  for (const [story, title, project, agent] of ourSessions ? stories : []) {
    const session = sessionOf(story, title, project, { lastActivityAt: now - 5 * SECOND, updatedAt: now - 5 * SECOND });
    asAgent(session, agent);
    st.sessions.set(story.sessionId, session);
    st.events.set(story.sessionId, story.events);
  }

  // He picks the machine, the agent and the model himself, and every agent is signed in on every machine.
  setAgents(st, AGENTS);
  offerModels(st);
}
