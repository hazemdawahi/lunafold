import { describe, expect, it } from "vitest";
import type { Forward } from "../src/contract.ts";
import type { ProjectView } from "../src/state/projects.ts";
import {
  addressOf,
  appsOf,
  forwardOf,
  offer,
  onPhone,
  openState,
  pictureWords,
  portsOf,
  portsOfMachine,
  what,
  type App,
  type Here,
  type ListeningPort,
  type MachinePorts,
  type PortsStatus,
} from "../src/ui/sessions/ports.ts";

// The ports of a server as the page says them (src/ui/sessions/ports.ts): whose they are, what one tap does, the words.

const SYSTEM_FIRST = 32768;
const NOW = new Date(2026, 11, 24, 14, 2).getTime();
const HOUR = 3_600_000;

const port = (n: number, cwd: string | null, patch: Partial<ListeningPort> = {}): ListeningPort => ({
  ...{ port: n, program: "node", spaceId: cwd === null ? null : "sp1", cwd },
  ...patch,
});
const machine = (ports: ListeningPort[] | null, patch: Partial<MachinePorts> = {}): MachinePorts => ({ deviceId: "box", name: "build-box", online: true, ports, ...patch });
const status = (ports: ListeningPort[] | null, patch: Partial<PortsStatus> = {}): PortsStatus => ({ machines: [machine(ports)], forwards: [], pausedUntil: null, ...patch });
const forward = (patch: Partial<Forward> = {}): Forward => ({
  ...{ forwardId: "fwd_1", machineId: "box", port: 3000, deviceId: "mac", localPort: 3000, state: "open", createdAt: NOW },
  ...patch,
});

type Place = Parameters<typeof portsOf>[0];
const session = (cwd: string, patch: Partial<Place> = {}): Place => ({
  ...{ sessionId: `s-${cwd}`, spaceId: "sp1", cwd, where: "cloud", runnerDeviceId: "box", lastHolderDeviceId: "box", archived: false },
  ...patch,
});
const numbers = (ports: ListeningPort[]) => ports.map((p) => p.port);
const own = (s: Place, all: Place[], st: PortsStatus) => numbers(portsOf(s, all, st, SYSTEM_FIRST));

describe("whose port it is", () => {
  it("gives a session the ports in its folder, by number", () => {
    const app = session("app");
    expect(own(app, [app], status([port(8000, "app/api"), port(3000, "app"), port(4000, "other")]))).toEqual([3000, 8000]);
  });

  it("puts the nearest first, and no session loses a port", () => {
    const [top, app, web] = [session(""), session("app"), session("app/web")];
    const all = [top, app, web];
    const st = status([port(3000, "app/web"), port(4000, "app"), port(9000, "notes")]);
    expect(own(web, all, st)).toEqual([3000]);
    expect(own(app, all, st)).toEqual([4000, 3000]);
    expect(own(top, all, st)).toEqual([9000, 3000, 4000]);
  });

  it("counts no session that is archived, elsewhere or in another space as nearer", () => {
    const app = session("app");
    const others = [
      session("app/web", { archived: true }),
      session("app/web", { runnerDeviceId: "other", lastHolderDeviceId: "other" }),
      session("app/web", { spaceId: "sp2" }),
    ];
    expect(own(app, [app, ...others], status([port(3000, "app/web"), port(4000, "app")]))).toEqual([3000, 4000]);
  });

  it("shows two sessions in one folder the same ports", () => {
    const [a, b] = [session("app"), session("app", { sessionId: "second" })];
    const st = status([port(3000, "app")]);
    expect([own(a, [a, b], st), own(b, [a, b], st)]).toEqual([[3000], [3000]]);
  });

  it("does not take the beginning of a name for the folder", () => {
    const [app, app2] = [session("app"), session("app2")];
    const st = status([port(3000, "app"), port(3001, "app2"), port(3002, "app2/web")]);
    expect(own(app, [app, app2], st)).toEqual([3000]);
    expect(own(app2, [app, app2], st)).toEqual([3001, 3002]);
  });

  it("knows folders with spaces", () => {
    const s = session("my app");
    expect(own(s, [s], status([port(3000, "my app/web site"), port(3001, "my")]))).toEqual([3000]);
  });

  it("keeps an own copy apart from the project beside it and from one that holds it", () => {
    const [app, beside, inside] = [session("app"), session("app-copy"), session("app/.copies/fix")];
    const all = [app, beside, inside];
    const st = status([port(3000, "app/.copies/fix"), port(3001, "app-copy"), port(3002, "app")]);
    expect(own(beside, all, st)).toEqual([3001]);
    expect(own(inside, all, st)).toEqual([3000]);
    expect(own(app, all, st)).toEqual([3002, 3000]);
  });

  it("takes only the session's own machine and space", () => {
    const s = session("app");
    const st = status(null, { machines: [machine([port(3000, "app"), port(3001, "app", { spaceId: "sp2" })]), machine([port(3000, "app"), port(5000, "app")], { deviceId: "gpu", name: "gpu-box" })] });
    expect(own(s, [s], st)).toEqual([3000]);
    const other = session("app", { runnerDeviceId: "gpu" });
    expect(own(other, [s, other], st)).toEqual([3000, 5000]);
  });

  it("keeps the ports while the agent rests, and shows none once the session is on a computer", () => {
    const st = status([port(3000, "app")]);
    const rests = session("app", { runnerDeviceId: null });
    expect(own(rests, [rests], st)).toEqual([3000]);
    const moved = session("app", { runnerDeviceId: null, where: "laptop" });
    expect(own(moved, [moved], st)).toEqual([]);
    const onMac = session("app", { runnerDeviceId: "mac", where: "laptop" });
    expect(own(onMac, [onMac], st)).toEqual([]);
    const never = session("app", { runnerDeviceId: null, lastHolderDeviceId: null });
    expect(own(never, [never], st)).toEqual([]);
    const archived = session("app", { archived: true });
    expect(own(archived, [archived], st)).toEqual([]);
  });

  it("gives a port without a folder to nobody", () => {
    const top = session("");
    const st = status([port(3000, null)]);
    expect(own(top, [top], st)).toEqual([]);
    expect(portsOfMachine("box", st, SYSTEM_FIRST)).toEqual({ shown: [port(3000, null)], folded: [] });
  });

  it("shows no session a port of the system or a database, and folds them on the machine's page", () => {
    const app = session("app");
    const databases = [port(5432, "app", { program: null }), port(7000, "app", { program: "postgres" }), port(7001, "app", { program: "redis-check-rdb" })];
    const st = status([port(40000, "app"), port(32768, "app"), port(32767, "app"), ...databases]);
    expect(own(app, [app], st)).toEqual([32767]);
    const page = portsOfMachine("box", st, SYSTEM_FIRST);
    expect([numbers(page.shown), numbers(page.folded)]).toEqual([[32767], [5432, 7000, 7001, 32768, 40000]]);
  });

  it("unfolds what the owner opened from that machine, and still shows it to no session", () => {
    const app = session("app");
    const st = status([port(40000, "app"), port(5432, "app")], { forwards: [forward({ port: 40000 }), forward({ port: 5432, machineId: "gpu" })] });
    const page = portsOfMachine("box", st, SYSTEM_FIRST);
    expect([numbers(page.shown), numbers(page.folded)]).toEqual([[40000], [5432]]);
    expect(own(app, [app], st)).toEqual([]);
  });

  it("takes an empty list, a null one and a machine it does not know", () => {
    const app = session("app");
    for (const st of [status([]), status(null), status(null, { machines: [] })]) {
      expect(own(app, [app], st)).toEqual([]);
      expect(portsOfMachine("box", st, SYSTEM_FIRST)).toEqual({ shown: [], folded: [] });
    }
  });

  it("leaves the hub's list as it was", () => {
    const st = status([port(8000, "app"), port(3000, "app")]);
    portsOfMachine("box", st, SYSTEM_FIRST);
    const app = session("app");
    own(app, [app], st);
    expect(numbers(st.machines[0]!.ports!)).toEqual([8000, 3000]);
  });
});

describe("what is one app", () => {
  const project = (root: string, kind: ProjectView["kind"] = "repository", spaceId = "sp1"): ProjectView => ({
    ...{ id: `${spaceId}:${root}`, hubId: null, spaceId, root, name: root, kind, missing: false, lastActivityAt: null, servers: null, href: "" },
  });
  const projects = [project("shop"), project("shop/.copies/fix", "worktree"), project("", "workspace")];
  /** The apps of a session as the page finds them, each as its ports; the first number is where a tap goes. */
  const apps = (s: Place, all: Place[], ports: ListeningPort[], inProjects = projects) => {
    const st = status(ports);
    return appsOf(portsOf(s, all, st, SYSTEM_FIRST), portsOfMachine("box", st, SYSTEM_FIRST).shown, inProjects).map((a) => {
      expect(a.ports[0]).toBe(a.page);
      return numbers(a.ports);
    });
  };

  it("goes to the first page, else to the first that nobody knows, else to the first", () => {
    const shop = session("shop");
    const [none, open, page] = [port(3000, "shop", { page: false }), port(4000, "shop"), port(5000, "shop", { page: true })];
    expect(apps(shop, [shop], [none, open, page, port(6000, "shop", { page: true })])).toEqual([[5000, 3000, 4000, 6000]]);
    expect(apps(shop, [shop], [none, open, port(6000, "shop")])).toEqual([[4000, 3000, 6000]]);
    expect(apps(shop, [shop], [none, port(4000, "shop", { page: false })])).toEqual([[3000, 4000]]);
    expect(apps(shop, [shop], [])).toEqual([]);
  });

  it("opens every port of the project, also those outside the session's folder", () => {
    const [web, api] = [session("shop/apps/web"), session("shop/apps/api")];
    const ports = [port(3001, "shop/apps/api", { page: false }), port(5173, "shop/apps/web"), port(8000, "other", { page: true })];
    expect(apps(web, [web, api], ports)).toEqual([[5173, 3001]]);
    // The API has no page of its own, and its project has one.
    expect(apps(api, [web, api], ports)).toEqual([[5173, 3001]]);
    // One that still builds is this session's all the same.
    expect(apps(web, [web, api], [...ports, port(6006, "shop/apps/docs", { page: true })])).toEqual([[5173, 3001, 6006]]);
  });

  it("takes the session's own app before the one of a copy inside it", () => {
    const [shop, copy] = [session("shop"), session("shop/.copies/fix")];
    const ports = [port(3000, "shop/.copies/fix", { page: true }), port(3001, "shop"), port(4000, "shop", { page: false })];
    expect(apps(shop, [shop, copy], ports)).toEqual([[3001, 4000], [3000]]);
    expect(apps(copy, [shop, copy], ports)).toEqual([[3000]]);
  });

  it("makes a folder at the top one app when no project holds it", () => {
    const top = session("");
    const ports = [port(3000, "demo/web"), port(3001, "demo/api"), port(4000, "notes"), port(5000, "")];
    expect(apps(top, [top], ports)).toEqual([[3000, 3001], [4000], [5000]]);
    expect(apps(top, [top], ports, [])).toEqual([[3000, 3001], [4000], [5000]]); // before the list is there
    expect(apps(top, [top], ports, [project("", "repository")])).toEqual([[3000, 3001, 4000, 5000]]);
  });

  it("keeps apart one folder in two spaces, and ports without a folder", () => {
    const ports = [port(3000, "shop"), port(3001, "shop", { spaceId: "sp2" }), port(3002, null), port(3003, null)];
    expect(appsOf(ports, ports, [...projects, project("shop", "repository", "sp2")]).map((a) => numbers(a.ports))).toEqual([[3000], [3001], [3002], [3003]]);
  });

  it("says the ports", () => {
    const [node, python, bare] = [port(3000, "app"), port(8000, "app", { program: "python" }), port(9000, "app", { program: null })];
    expect(what([node])).toBe("Port 3000 (node)");
    expect(what([bare])).toBe("Port 9000");
    expect(what([node, python])).toBe("Ports 3000 (node) and 8000 (python)");
    expect(what([node, python, bare])).toBe("Ports 3000 (node), 8000 (python) and 9000");
    expect(what([])).toBe("");
  });
});

describe("what one tap does", () => {
  const mac = { deviceId: "mac", name: "MacBook" };
  const pc = { deviceId: "pc", name: "My PC" };
  const ports = [port(3000, "app", { page: true }), port(8000, "app", { program: "python", page: false })];
  const app: App = { page: ports[0]!, ports };
  const here = (patch: Partial<Here> = {}): Here => ({ phone: false, computers: [mac], picked: null, ...patch });
  const tap = (h: Here, st: PortsStatus | undefined = status(ports), a: App | null = app) => offer(a, h, "box", st, NOW, "en-GB");
  const picture = { kind: "picture", label: "Show a picture", port: 3000 };

  it("opens all ports of the app on this computer", () => {
    expect(tap(here())).toEqual({ kind: "open", label: "Open", on: mac, others: [], ports: [3000, 8000] });
  });

  it("names the computer when it could be several, and keeps to the one that was picked", () => {
    const computers = [mac, pc];
    expect(tap(here({ computers }))).toMatchObject({ label: "Open on MacBook", on: mac, others: [pc] });
    expect(tap(here({ computers, picked: "pc" }))).toMatchObject({ label: "Open on My PC", on: pc, others: [mac] });
    expect(tap(here({ computers, picked: "sold" }))).toMatchObject({ label: "Open on MacBook", on: mac, others: [pc] });
  });

  it("shows a picture on a phone, also beside a computer, and on a computer without Lunafold", () => {
    expect(tap(here({ phone: true }))).toEqual(picture);
    expect(tap(here({ computers: [] }))).toEqual(picture);
  });

  it("knows phones and tablets", () => {
    const mac = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/26.0 Safari/605.1.15";
    expect(onPhone(mac, 0)).toBe(false);
    expect(onPhone(mac, 5)).toBe(true);
    expect(onPhone("Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X)", 5)).toBe(true);
    expect(onPhone("Mozilla/5.0 (Linux; Android 16; Pixel Tablet)", 5)).toBe(true);
    expect(onPhone("Mozilla/5.0 (Windows NT 10.0; Win64; x64)", 10)).toBe(false);
  });

  it("says in one sentence why there is no button", () => {
    const words = (st: PortsStatus | undefined, a: App | null = app, h = here()) => offer(a, h, "box", st, NOW, "en-GB");
    const says = (text: string) => ({ kind: "none", words: text });
    const with1 = (patch: Partial<MachinePorts>) => status(null, { machines: [machine(null, patch)] });
    expect(words(undefined)).toEqual(says("Your hub needs an update before it can show this app."));
    expect(words(with1({ online: false }))).toEqual(says("build-box is offline."));
    expect(words(with1({ can: [] }))).toEqual(says("build-box needs an update before it can show its apps."));
    expect(words(with1({}))).toEqual(says("build-box has not said yet which apps run on it."));
    expect(words(with1({ can: ["ports"] }))).toEqual(says("build-box has not said yet which apps run on it."));
    expect(words(status([]), null)).toEqual(says("No app of this session runs on build-box yet."));
    const noPicture = status(null, { machines: [machine(ports, { can: ["ports"] })] });
    expect(words(noPicture, app, here({ phone: true }))).toEqual(says("build-box needs an update before it can take a picture."));
    expect(words(noPicture)).toMatchObject({ kind: "open" });
  });

  it("opens nothing during a pause, and still shows a picture", () => {
    const paused = status(ports, { pausedUntil: NOW + HOUR });
    expect(tap(here(), paused)).toEqual({ kind: "none", words: "Paused until 15:02: the rest of today's free Cloudflare requests is for sync." });
    expect(tap(here(), status(ports, { pausedUntil: NOW + 12 * HOUR }))).toMatchObject({ words: expect.stringMatching(/^Paused until .*25.*, 02:02: /) });
    expect(tap(here({ phone: true }), paused)).toEqual(picture);
    expect(tap(here(), status(ports, { pausedUntil: NOW }))).toMatchObject({ kind: "open" });
  });

  it("has nothing to say about a machine without ports of its own", () => {
    expect(offer(app, here(), "mac", status(ports), NOW)).toBeNull();
  });
});

describe("after the tap", () => {
  const listens = status([port(3000, "app")]);
  const said = (f: Forward | null, st = listens) => openState(f, st, NOW, "en-GB");

  it("finds the forward of this computer, with two servers on one port", () => {
    const [a, b, c] = [forward(), forward({ forwardId: "fwd_2", machineId: "gpu", localPort: 3001 }), forward({ forwardId: "fwd_3", deviceId: "pc" })];
    const st = status([], { forwards: [a, b, c] });
    expect([forwardOf(st, "box", 3000, "mac"), forwardOf(st, "gpu", 3000, "mac"), forwardOf(st, "box", 3000, "pc")]).toEqual([a, b, c]);
    expect(forwardOf(st, "gpu", 3000, "pc")).toBeNull();
    expect([addressOf(a), addressOf(b)]).toEqual(["http://localhost:3000", "http://localhost:3001"]);
  });

  it("has an address only when it is open", () => {
    expect(addressOf(forward({ state: "opening" }))).toBeNull();
    expect(addressOf(forward({ state: "waiting" }))).toBeNull();
    expect(addressOf(forward({ localPort: null }))).toBeNull();
  });

  it("says where it opened, and why it is another number", () => {
    expect(said(forward())).toEqual({ state: "open", address: "http://localhost:3000", words: "Opened at localhost:3000." });
    expect(said(forward({ localPort: 3001 }))).toEqual({
      state: "open",
      address: "http://localhost:3001",
      words: "Opened at localhost:3001, because 3000 was taken on this computer.",
    });
    expect(said(forward({ port: 80, localPort: 1024 })).words).toBe("Opened at localhost:1024.");
  });

  it("opens, and waits when the port disappears meanwhile", () => {
    expect(said(forward({ state: "opening", localPort: null }))).toEqual({ state: "opening", address: null, words: "Opening…" });
    expect(said(forward({ localPort: null })).state).toBe("opening");
    expect(said(forward({ state: "waiting" }), status([]))).toEqual({
      state: "waiting",
      address: null,
      words: "Nothing listens on port 3000 now. It opens when the app runs.",
    });
    expect(said(null)).toEqual({ state: "gone", address: null, words: "This port was closed. Tap Open to open it again." });
  });

  it("says who is missing", () => {
    expect(said(forward({ state: "waiting" }))).toMatchObject({ state: "waiting", words: "Waits for your computer. Check that it is awake and online." });
    const off = status(null, { machines: [machine(null, { online: false })] });
    expect(said(forward({ state: "waiting" }), off)).toMatchObject({ state: "waiting", words: "build-box is offline. The app opens when it is back." });
    expect(said(forward({ state: "waiting" }), status(null)).words).toBe("Waits for the app.");
  });

  it("takes a state it does not know for waiting", () => {
    expect(said(forward({ state: "resting" as Forward["state"] }))).toMatchObject({ state: "waiting", address: null });
  });

  it("gives no address during a pause", () => {
    expect(said(forward(), status([port(3000, "app")], { pausedUntil: NOW + HOUR }))).toEqual({
      state: "waiting",
      address: null,
      words: "Paused until 15:02: the rest of today's free Cloudflare requests is for sync.",
    });
  });
});

describe("the line under a picture", () => {
  const words = (p: Parameters<typeof pictureWords>[0]) => pictureWords(p, "build-box", NOW, "en-GB");

  it("says how far it is", () => {
    expect(words({ state: "taking", first: false })).toBe("Taking a picture");
    expect(words({ state: "taking", first: true })).toBe("Getting a browser on build-box, once");
    expect(words({ state: "taken", at: NOW })).toBe("Taken at 14:02");
    expect(words({ state: "taken", at: NOW - 24 * HOUR })).toMatch(/^Taken (?!at ).*23.*, 14:02$/);
  });

  it.each([
    ["not_supported", "build-box cannot run the browser for a picture. Open the app on a computer with Lunafold."],
    ["install_failed", "build-box could not get its browser. Check that it reaches the internet, then try again."],
    ["insufficient_storage", "The disk of build-box has no room for this. Free some space there, then try again."],
    ["port_closed", "Nothing listens on this port now. Try again when the app runs."],
    ["no_page", "This port does not show a web page."],
    ["page_left", "The app leads to another website, so there is no picture. Open it on a computer with Lunafold."],
    ["too_slow", "The app took too long to answer. Try again in a moment."],
    ["browser_ended", "The browser on build-box ended too early. Try again."],
    ["too_large", "The picture is too large to send. Open the app on a computer with Lunafold."],
    ["something_new", "The picture did not work. Try again."],
  ])("says what helps after %s", (error, text) => {
    expect(words({ state: "failed", error })).toBe(text);
  });
});
