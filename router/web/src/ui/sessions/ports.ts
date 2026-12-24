import type { DeviceId, DeviceName, RelPathOrRoot, SessionSummary, SpaceId, TimestampMs } from "../../contract.ts";
import { projectAt, type ProjectView } from "../../state/projects.ts";

// A server's web apps (contracts/DECISIONS.md D-854 to D-857): which ports belong to a session, which of them are one app,
// what one tap does, and the words. Not switched on: nothing calls this yet.
//
// The name of a machine or a computer is text from outside: draw the words here as remote text.

export type Port = number;

/** A port that a program of the agents' user listens on. All but `port` are labels. */
export interface ListeningPort {
  port: Port;
  /** Name of the program's file: `node`. */
  program: string | null;
  /** The space and the folder in it that the program runs in; both null outside every space. */
  spaceId: SpaceId | null;
  cwd: RelPathOrRoot | null;
  /** Whether it serves a page (D-856); absent while nobody knows. */
  page?: boolean;
}

export type ForwardState = "waiting" | "opening" | "open";

/** A port of a machine that the owner opened on a computer. */
export interface Forward {
  forwardId: string;
  machineId: DeviceId;
  port: Port;
  /** The computer that listens. */
  deviceId: DeviceId;
  /** The port on that computer; null until it listened once. */
  localPort: Port | null;
  state: ForwardState;
  createdAt: TimestampMs;
}

export interface MachinePorts {
  deviceId: DeviceId;
  name: DeviceName;
  online: boolean;
  /** Null while the machine is not online or does not say. */
  ports: ListeningPort[] | null;
  /** What its version can do: `ports`, `picture`. Absent when the hub does not say. */
  can?: readonly string[];
}

export interface PortsStatus {
  machines: MachinePorts[];
  forwards: Forward[];
  /** Forwarding stops until then: the free day is used up. */
  pausedUntil: TimestampMs | null;
}

// Whose port it is.

type Place = Pick<SessionSummary, "sessionId" | "spaceId" | "cwd" | "where" | "runnerDeviceId" | "lastHolderDeviceId" | "archived">;

/** The machine of a session. Nobody holds a session that rests, and its app goes on: then it is the one that had it last. */
const deviceOf = (s: Place): DeviceId | null => s.runnerDeviceId ?? (s.where === "laptop" ? null : s.lastHolderDeviceId);

/** Whether `path` is `folder` or lies in it; "" is the top of the space. */
const holds = (folder: string, path: string): boolean => folder === "" || path === folder || path.startsWith(`${folder}/`);

/** Names of program files. Debian's redis-server and valkey-server are links to the two that end in -check-rdb. */
const DATABASES = new Set(["postgres", "mysqld", "mariadbd", "redis-server", "redis-check-rdb", "valkey-server", "valkey-check-rdb", "mongod", "memcached"]);
const DATABASE_PORTS = new Set([1433, 1521, 3306, 5432, 6379, 6380, 9042, 11211, 27017, 33060]);

/** Nothing to look at: a port that the system gave out by itself, or a database. */
const isQuiet = (p: ListeningPort, systemFirst: number): boolean =>
  p.port >= systemFirst || DATABASE_PORTS.has(p.port) || (p.program !== null && DATABASES.has(p.program));

const byNumber = (a: ListeningPort, b: ListeningPort): number => a.port - b.port;

/**
 * The ports of a session (D-857): those whose folder lies in the session's folder, on its machine. First the ports to which
 * no other session is nearer, then the rest, each by number. `systemFirst` is the first port that the system gives out.
 */
export function portsOf(session: Place, all: readonly Place[], status: PortsStatus, systemFirst: number): ListeningPort[] {
  const machineId = deviceOf(session);
  if (session.archived || machineId === null) return [];
  const mine = (status.machines.find((m) => m.deviceId === machineId)?.ports ?? []).filter(
    (p) => p.spaceId === session.spaceId && p.cwd !== null && holds(session.cwd, p.cwd) && !isQuiet(p, systemFirst),
  );
  const below = all.filter(
    (s) => !s.archived && s.spaceId === session.spaceId && deviceOf(s) === machineId && s.cwd !== session.cwd && holds(session.cwd, s.cwd),
  );
  const isNearest = (p: ListeningPort) => !below.some((s) => holds(s.cwd, p.cwd ?? ""));
  return [...mine.filter(isNearest).sort(byNumber), ...mine.filter((p) => !isNearest(p)).sort(byNumber)];
}

/** All ports of a machine, for its own page. What is quiet is folded away, unless the owner opened it. */
export function portsOfMachine(machineId: DeviceId, status: PortsStatus, systemFirst: number): { shown: ListeningPort[]; folded: ListeningPort[] } {
  const ports = [...(status.machines.find((m) => m.deviceId === machineId)?.ports ?? [])].sort(byNumber);
  const isFolded = (p: ListeningPort) => isQuiet(p, systemFirst) && !status.forwards.some((f) => f.machineId === machineId && f.port === p.port);
  return { shown: ports.filter((p) => !isFolded(p)), folded: ports.filter(isFolded) };
}

/** One app: the ports of one project. */
export interface App {
  /** The one that a tap goes to. */
  page: ListeningPort;
  /** All of them, the page first: they are opened together, because a page may call its other ports. */
  ports: ListeningPort[];
}

/** What the ports of one app share: their project. Outside every project that is a folder at the top of the space. */
function keyOf(p: ListeningPort, projects: readonly ProjectView[]): string {
  if (p.spaceId === null || p.cwd === null) return String(p.port);
  const project = projectAt(p.spaceId, p.cwd, projects);
  const root = project && (project.root !== "" || project.kind !== "workspace") ? project.root : p.cwd.split("/", 1)[0];
  return JSON.stringify([p.spaceId, root]);
}

/** The first that is a page, else the first that nobody knows. */
const likeliest = (ports: readonly ListeningPort[]) => ports.find((p) => p.page === true) ?? ports.find((p) => p.page === undefined);

/**
 * The apps behind `mine`, in its order: of a session's ports the first app is the one that a tap opens (D-857). `all` is what
 * the machine shows: an app has the ports of its project outside the session's folder too, and goes to one of them only when
 * none of `mine` can be the page. When none at all can, it goes to the first of `mine`.
 */
export function appsOf(mine: readonly ListeningPort[], all: readonly ListeningPort[], projects: readonly ProjectView[]): App[] {
  const apps = new Map<string, ListeningPort[]>();
  for (const p of mine) apps.set(keyOf(p, projects), [...(apps.get(keyOf(p, projects)) ?? []), p]);
  return [...apps].map(([key, own]) => {
    const rest = all.filter((p) => keyOf(p, projects) === key && !own.some((o) => o.port === p.port));
    const page = likeliest(own) ?? likeliest(rest) ?? own[0]!;
    return { page, ports: [page, ...[...own, ...rest].filter((p) => p !== page)] };
  });
}

/** "Port 3000 (node)", "Ports 3000 (node) and 8000 (python)". */
export function what(ports: readonly ListeningPort[]): string {
  const names = ports.map((p) => (p.program ? `${p.port} (${p.program})` : String(p.port)));
  const last = names.pop();
  if (last === undefined) return "";
  return names.length > 0 ? `Ports ${names.join(", ")} and ${last}` : `Port ${last}`;
}

// What one tap does.

/** Whether this browser is on a phone or a tablet. An iPad says that it is a Mac: the touch points tell. */
export function onPhone(ua: string = navigator.userAgent, touchPoints: number = navigator.maxTouchPoints): boolean {
  return /iPhone|iPad|iPod|Android|Mobile/.test(ua) || (/Macintosh/.test(ua) && touchPoints > 1);
}

/** A computer of the owner that can open ports. */
export interface Computer {
  deviceId: DeviceId;
  name: DeviceName;
}

/** What is known of this browser. */
export interface Here {
  phone: boolean;
  /** The computers that this one could be, as the hub says; none when it has no Lunafold. */
  computers: readonly Computer[];
  /** The computer that was picked in this browser before. */
  picked: DeviceId | null;
}

export type Offer =
  /** Opens `ports` on `on` and goes to the first of them. */
  | { kind: "open"; label: string; on: Computer; others: Computer[]; ports: Port[] }
  | { kind: "picture"; label: string; port: Port }
  /** No button: one sentence that says why. */
  | { kind: "none"; words: string };

const sameDay = (a: number, b: number): boolean => new Date(a).toDateString() === new Date(b).toDateString();

/** "01:00", on another day "Dec 24, 01:00". */
function clockWords(at: number, now: number, locale?: string): string {
  const then = new Date(at);
  const day = sameDay(at, now) ? "" : `${then.toLocaleDateString(locale, { month: "short", day: "numeric" })}, `;
  return day + then.toLocaleTimeString(locale, { timeStyle: "short" });
}

const pausedWords = (until: number, now: number, locale?: string): string =>
  `Paused until ${clockWords(until, now, locale)}: the rest of today's free Cloudflare requests is for sync.`;

/**
 * What one tap on an app does, or why there is none. `app` is null when the session has none; `status` is undefined from an
 * older hub. Null for a machine that has no ports to show, such as a computer. `locale` is for the tests.
 */
export function offer(app: App | null, here: Here, machineId: DeviceId, status: PortsStatus | undefined, now: number, locale?: string): Offer | null {
  const none = (words: string): Offer => ({ kind: "none", words });
  if (!status) return none("Your hub needs an update before it can show this app.");
  const machine = status.machines.find((m) => m.deviceId === machineId);
  if (!machine) return null;
  const { name, can } = machine;
  if (!machine.online) return none(`${name} is offline.`);
  if (can && !can.includes("ports")) return none(`${name} needs an update before it can show its apps.`);
  if (machine.ports === null) return none(`${name} has not said yet which apps run on it.`);
  if (!app) return none(`No app of this session runs on ${name} yet.`);
  const on = here.computers.find((c) => c.deviceId === here.picked) ?? here.computers[0];
  if (here.phone || !on) {
    if (can && !can.includes("picture")) return none(`${name} needs an update before it can take a picture.`);
    return { kind: "picture", label: "Show a picture", port: app.page.port };
  }
  // A picture needs no forwarding, so a pause does not hold it back.
  if (status.pausedUntil !== null && status.pausedUntil > now) return none(pausedWords(status.pausedUntil, now, locale));
  const others = here.computers.filter((c) => c !== on);
  return { kind: "open", label: others.length > 0 ? `Open on ${on.name}` : "Open", on, others, ports: app.ports.map((p) => p.port) };
}

// After the tap.

export function forwardOf(status: PortsStatus, machineId: DeviceId, port: Port, computerId: DeviceId): Forward | null {
  return status.forwards.find((f) => f.machineId === machineId && f.port === port && f.deviceId === computerId) ?? null;
}

/** Where the app is on its computer; null while it does not listen there. */
export function addressOf(f: Forward): string | null {
  return f.state === "open" && f.localPort !== null ? `http://localhost:${f.localPort}` : null;
}

export interface OpenState {
  state: "opening" | "open" | "waiting" | "gone";
  /** Only when open. */
  address: string | null;
  words: string;
}

/** How far an opened port is; null for one that is in the list no more. `locale` is for the tests. */
export function openState(f: Forward | null, status: PortsStatus, now: number, locale?: string): OpenState {
  if (!f) return { state: "gone", address: null, words: "This port was closed. Tap Open to open it again." };
  const waiting = (words: string): OpenState => ({ state: "waiting", address: null, words });
  const machine = status.machines.find((m) => m.deviceId === f.machineId);
  if (machine && !machine.online) return waiting(`${machine.name} is offline. The app opens when it is back.`);
  if (status.pausedUntil !== null && status.pausedUntil > now) return waiting(pausedWords(status.pausedUntil, now, locale));
  const address = addressOf(f);
  if (address !== null) {
    // Below 1024 a computer may refuse the number without anybody using it.
    const why = f.localPort !== f.port && f.port >= 1024 ? `, because ${f.port} was taken on this computer` : "";
    return { state: "open", address, words: `Opened at localhost:${f.localPort}${why}.` };
  }
  if (f.state === "open" || f.state === "opening") return { state: "opening", address: null, words: "Opening…" };
  if (!machine?.ports) return waiting("Waits for the app.");
  // The port listens and the machine is there, so it is the computer that is missing.
  if (machine.ports.some((p) => p.port === f.port)) return waiting("Waits for your computer. Check that it is awake and online.");
  return waiting(`Nothing listens on port ${f.port} now. It opens when the app runs.`);
}

/**
 * `error` is the error's code, and of `unavailable` its `details.reason` (app/internal/runtime/portpicture). One that this
 * page does not know has words too.
 */
export type PictureState =
  /** `first`: the server has no browser yet and gets one (D-855). */
  | { state: "taking"; first: boolean }
  | { state: "taken"; at: TimestampMs }
  | { state: "failed"; error: string };

/** The line under a picture. `name` is the server's; `locale` is for the tests. */
export function pictureWords(p: PictureState, name: string, now: number, locale?: string): string {
  if (p.state === "taking") return p.first ? `Getting a browser on ${name}, once` : "Taking a picture";
  if (p.state === "taken") return `Taken ${sameDay(p.at, now) ? "at " : ""}${clockWords(p.at, now, locale)}`;
  switch (p.error) {
    case "not_supported":
      return `${name} cannot run the browser for a picture. Open the app on a computer with Lunafold.`;
    case "install_failed":
      return `${name} could not get its browser. Check that it reaches the internet, then try again.`;
    case "insufficient_storage":
      return `The disk of ${name} has no room for this. Free some space there, then try again.`;
    case "port_closed":
      return "Nothing listens on this port now. Try again when the app runs.";
    case "no_page":
      return "This port does not show a web page.";
    case "page_left":
      return "The app leads to another website, so there is no picture. Open it on a computer with Lunafold.";
    case "too_slow":
      return "The app took too long to answer. Try again in a moment.";
    case "browser_ended":
      return `The browser on ${name} ended too early. Try again.`;
    case "too_large":
      return "The picture is too large to send. Open the app on a computer with Lunafold.";
    default:
      return "The picture did not work. Try again.";
  }
}
