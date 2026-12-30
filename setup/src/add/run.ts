// The whole of `npx lunafold add` over one interface (machine.md §6.7). No progress is saved: every run looks at the
// server and at the hub, and does the first thing that is missing.
import { sessionsOn } from "../context.ts";
import { knownServers, whichServer } from "../lib/which-server.ts";
import { type AddOptions, hostOf, nameIn } from "./args.ts";
import {
  cleaned,
  type End,
  filesScript,
  type Gpu,
  GPU_LOOK,
  gpuReader,
  type Install,
  installCommand,
  installScript,
  type Look,
  lookReader,
  lookScript,
  plainWords,
  reasonThere,
  type Report,
  reportReader,
} from "./facts.ts";
import {
  type AddFailure,
  type AddHubAnswer,
  type AddHubServer,
  type AddIo,
  type AgentProfile,
  type AgreementPart,
  agentsOn,
  agreement,
  type Answer,
  DEFAULTS,
  type LineKind,
  type Release,
  type ServerRecord,
  type SshCall,
  type SshEnd,
} from "./io.ts";
import { type Connection, connection, type Target } from "./ssh.ts";
import {
  DIR,
  duration,
  ENDS,
  fill,
  LEFT,
  notesOf,
  OUTCOMES,
  outcomeOf,
  type Row,
  SAYS,
  serverLine,
  size,
  type Stop,
  STOPS,
  told,
  type Values,
  WAITS,
} from "./words.ts";

/** Ends the add with these words. */
class Stopped extends Error {
  readonly row: Row;
  readonly stop: Stop | undefined;
  constructor(row: Row, stop?: Stop) {
    super(row.line);
    this.row = row;
    this.stop = stop;
  }
}

/** The hub does not know this server any more, or never let it in. */
const LET_GO = new Set(["refused", "expired"]);

const isFailure = <T>(answer: Answer<T>): answer is AddFailure => typeof answer === "object" && answer !== null && "error" in answer;
/** What the installed program names itself; every other code is the hub's own. */
const FAILURES = new Map<string, Stop>([
  ["not_set_up", "not_set_up"],
  ["old_program", "old_program"],
  ["hub_too_old", "hub_too_old"],
  ["no_hub", "hub_away"],
]);

/** What an install said last. `who` and `device`: what the server's runner says of itself then, empty where nothing did. */
interface Ended {
  end: End;
  device: string;
  who: string;
  reason: string;
}

/** The server that runs now. */
interface Running {
  /** Its id in the hub, where it told one. */
  device: string;
  /** The hub had it online before this install. */
  replaced: boolean;
}

/** An API key for an agent, and the variable that it travels in. Without a value it is still to be pasted. */
interface Key {
  agent: AgentProfile;
  env: string;
  prefix: string;
  value?: string;
}
const isKey = ({ prefix }: Key, value: string): boolean => value.startsWith(prefix) && /^[A-Za-z0-9_-]{10,}$/.test(value.slice(prefix.length));

/** The time that this computer was awake: of a step that took longer than `most`, the rest was a night in between. */
function awake(clock: AddIo["clock"], most: number): () => number {
  let last = clock.now();
  let sum = 0;
  return () => {
    const now = clock.now();
    sum += Math.min(Math.max(now - last, 0), most);
    last = now;
    return sum;
  };
}

/** The status: 0 once the hub shows the server, 1 where the add stopped, 130 after Ctrl-C. */
export const run = (options: AddOptions, io: AddIo): Promise<number> => new Add(options, io).run();

class Add {
  readonly #options: AddOptions;
  readonly #io: AddIo;
  readonly #ssh: Connection;
  /** For tests (config.md §3). Without sessions of our own no agent runs there, so none signs in and none is noted. */
  readonly #sessions: boolean;
  readonly #interrupt: Promise<never>;
  readonly #started: number;
  /** How much of that time the owner took for his answers. */
  #asked = 0;
  #unlock: (() => Promise<void>) | null = null;
  /** The words of the wait that stands there now, and what ends it. */
  #wait: { words: string; clear: () => void } | null = null;
  /** What is so on the server when Ctrl-C comes. `tied`: the work there ends with this add. */
  #here: keyof typeof LEFT | "tied" = "untouched";
  #name: string;
  /** What ssh's configuration names for the address, and the host as it stands in the list of known keys. */
  #host: Target;
  /** The add of the code that this run made, as the phone shows it. */
  #addId: string | null = null;
  /** This run brought something to the server. */
  #installed = false;
  /** The sign-in that opened in the call of the install, when that was, and whether it ended well. */
  #opened: { agent: string; at: number; well: boolean } | null = null;
  #release: Release | null = null;
  #hub: AddHubAnswer | null = null;
  /** The hub's id of the server at this address, once that is sure: the add follows this one, whatever else the hub has. */
  #id: string | undefined;
  /** The id that an install told, where a look tells none. */
  #tells = "";
  /** The hub refused the key that is there, and nothing names a server of it: it is a new one. */
  #refused = false;
  /** The ids of servers that work at another address now: at this one is another machine. */
  readonly #elsewhere = new Set<string>();
  /** What the hub had when this run asked for a code: the ids, and the name of an offline one that is called as this one wished to be. */
  #before: { ids: string[]; taken?: string } | null = null;
  #record: ServerRecord = { done: {} };
  #look: Look | null = null;
  #keys: Key[] = [];
  /** What `gpu.sh look` found, null where it gave no answer; not set before that. */
  #gpu: Gpu | null | undefined;
  /** What install.sh is told of the GPU. */
  #wantsGpu: boolean | undefined;
  /** An install of this run went to its end there, with a GPU that it is to set up. */
  #brought = false;
  /** Since when the hub's word on the GPU was so, before this run brought something. */
  #gpuAt: number | undefined;
  /** Calls of ssh in a row that came to nothing. */
  #tries = 0;
  /** What this run has told or asked already. */
  readonly #once = new Set<string>();

  constructor(options: AddOptions, io: AddIo) {
    const host = hostOf(options.address);
    this.#options = options;
    this.#io = io;
    this.#sessions = sessionsOn({ io: { sys: io } });
    this.#ssh = connection(io, options.address, (errors) => this.#verbose(errors));
    this.#started = io.clock.now();
    this.#wantsGpu = options.gpu;
    this.#name = options.name ?? nameIn(options.address) ?? host;
    this.#host = { host, user: "", known: host };
    this.#interrupt = new Promise((_, reject) => {
      const stop = () => reject(new Error("interrupted"));
      if (io.interrupted.aborted) stop();
      io.interrupted.addEventListener("abort", stop, { once: true });
    });
    this.#interrupt.catch(() => undefined);
  }

  async run(): Promise<number> {
    try {
      await this.#go();
      return 0;
    } catch (e) {
      if (this.#io.interrupted.aborted) {
        this.#say("stop", this.#here === "tied" ? STOPS.half_way.line : LEFT[this.#here]);
        return 130;
      }
      if (!(e instanceof Stopped)) this.#verbose(String((e as Error).stack));
      const { row, stop } = e instanceof Stopped ? e : this.#stop("failed_here", { reason: plainWords((e as Error).message) });
      // A no of the owner is no failure.
      this.#show(stop === "not_agreed" ? "info" : "stop", row);
      // The phone then shows that it stopped, at once. Behind these two the server goes on alone.
      if (this.#addId !== null && stop !== "lost" && stop !== "not_online") await this.#io.stopped(this.#addId).catch(() => undefined);
      return 1;
    } finally {
      await this.#ssh.close().catch(() => undefined);
      await this.#unlock?.().catch(() => undefined);
    }
  }

  // ---- the add, from its first question to its last line ----------------------------------------------------------------

  async #go(): Promise<void> {
    const io = this.#io;
    const { address, key } = this.#options;
    if (key) this.#keys = this.#keysFromEnv();
    this.#waiting(WAITS.hub);
    this.#release = await this.#or(io.release());
    // Its program is older than the yes to the whole folder.
    if ((await this.#askHub()).folder === undefined) throw this.#stop("old_program");
    this.#unlock = await this.#or(io.lock());
    if (this.#unlock === null) throw this.#stop("setup_running");
    this.#record = await this.#or(io.record.read());
    // What setup knows of the servers at other addresses says nothing about this one, but it stays known.
    if (this.#record.own?.host !== address) {
      const servers = knownServers(this.#record);
      const here = servers.find(({ host }) => host === address);
      this.#record = { done: {}, servers, ...(here && { own: { mode: "ssh", ...here } }) };
    }

    this.#waiting(WAITS.connect);
    this.#host = await this.#or(this.#ssh.target());
    let asks = 0;
    const opened = await this.#or(
      this.#ssh.open(() => {
        this.#quiet();
        asks = io.clock.now();
      }),
    );
    if (asks > 0) this.#asked += io.clock.now() - asks;
    if (opened !== "open") throw this.#stop(opened);

    let running = await this.#setUp();
    const online = !this.#installed && this.#server?.state === "ready";
    if (online && this.#toSignIn().length === 0) {
      // Another computer added it, or the run that did was cut off.
      const { own } = this.#record;
      if (own?.onlineAt === undefined || own.deviceId !== this.#id) {
        await this.#readKey();
        await this.#signedIn();
      }
      await this.#giveYes();
      await this.#bigFiles();
      this.#say("full", SAYS.nothing);
      return this.#follow();
    }

    const told = this.#describe(OUTCOMES.connected.line);
    if (!online) {
      for (let rounds = 0; !(await this.#online(running)); running = await this.#setUp()) {
        if (++rounds > DEFAULTS.addReconnectMax) throw this.#stop("half_way");
      }
    } else if (!told) this.#say("done", SAYS.connected);
    this.#here = "connected";
    const took = (this.#opened?.at ?? io.clock.now()) - this.#started - this.#asked;
    await this.#readKey();
    // A run that ends before this one reads that key again.
    await this.#remember({ onlineAt: io.clock.now(), deviceId: this.#id });
    // Another computer can have been quicker with this server: then nobody uses this code any more (auth.md §3.1).
    if (this.#addId !== null) await this.#or(io.stopped(this.#addId).catch(() => undefined));
    this.#addId = null;
    await this.#giveYes();
    await this.#bigFiles();

    const agents = this.#toSignIn();
    const left: string[] = [];
    for (const agent of agents) {
      if (!(await this.#signIn(agent))) left.push(agent.pickerName);
    }
    if (left.length > 0) {
      this.#say("almost", SAYS.almost, { agent: left.join(" and ") });
      return io.line("command", `npx lunafold add ${address}`);
    }
    if (agents.length > 0) this.#record.credential = undefined;
    await this.#signedIn();
    if (agents.length > 0) await this.#seen();
    // More than an hour was a night in between.
    this.#say("full", this.#installed && took < DEFAULTS.enrollmentCodeTtlMs ? SAYS.full : SAYS.full_later, { time: duration(took) });
    this.#say("info", SAYS.next);
    if (this.#first("projects")) this.#say("info", SAYS.projects);
    await this.#follow();
  }

  /** Looks at the server and does what is missing, until Lunafold runs there. */
  async #setUp(): Promise<Running> {
    const { clock } = this.#io;
    const patience = awake(clock, DEFAULTS.addLookAgainMs + DEFAULTS.addLookTimeoutMs);
    const again = (): Promise<void> => this.#or(clock.sleep(DEFAULTS.addLookAgainMs));
    let waits: string | null = null;
    let early = 0;
    /** When Docker was here for the first time and did not run yet, after the command that the owner was shown. */
    let since: number | null = null;
    for (let rounds = 0; ; ) {
      if (waits === null) this.#waiting(WAITS.look);
      const look = await this.#lookThere();
      const servers = (await this.#askHub()).servers?.filter((s) => !this.#elsewhere.has(s.deviceId)) ?? [];
      const { address, name } = this.#options;
      // By its id alone, and never as the only one that the hub has: the one that it tells now or told an install, else the
      // one that setup recorded for this address.
      const tells = look.device || this.#tells;
      const recorded = this.#record.own?.deviceId;
      const server = whichServer(servers, { tells, recorded });
      this.#id = server?.deviceId;
      const empty = look.volumes === "no" || look.docker === "missing" || (look.files === "no" && look.container === "unknown");
      // It can still be one of them, by its settings. They prove nothing, for a look tells every server which hub asks.
      const silent = tells === "" && look.who === "" && recorded === undefined && !this.#refused;
      const maybe = server === undefined && servers.length > 0 && silent && !empty && look.hub_there === this.#hubHost();
      this.#name = server?.name ?? name ?? nameIn(address) ?? (look.hostname || "server");
      const outcome = look.outcome === "connected" && server === undefined ? "not_connected" : look.outcome;
      const row = outcomeOf(look, outcome);

      // One that has only just started is on its way to the hub, and does not know its id yet. While another add is at work
      // here, nobody can say yet whose server this is.
      const fresh = look.container === "running" && (look.who === "connecting" || look.who === "");
      if (server === undefined && outcome !== "busy" && fresh && early++ < DEFAULTS.addReconnectMax) {
        await again();
        continue;
      }
      if (server !== undefined && (empty || LET_GO.has(look.who))) {
        if (await this.#worksElsewhere(server.deviceId)) continue;
        this.#describe();
        throw this.#stop("key_lost", { server: server.name });
      }
      if (row.next === "stop") {
        this.#describe();
        throw new Stopped(this.#told(row, {}, true));
      }
      const waited = patience();
      const starts = waits === "docker_by_hand" && outcome === "docker_stopped" && waited - (since ??= waited) < DEFAULTS.dockerStartWaitS * 1000;
      if (row.next === "wait" || starts) {
        this.#describe();
        if (waits !== outcome && !starts) {
          this.#show("info", this.#told(row, {}, true));
          waits = outcome;
        }
        this.#waiting(waits === "busy" ? WAITS.busy : WAITS.docker_by_hand);
        if (waited > DEFAULTS.enrollmentCodeTtlMs) throw this.#stop("waited_long");
        await again();
        continue;
      }
      if (waits === "docker_by_hand" && outcome !== "docker_stopped") this.#say("done", SAYS.docker_runs);
      waits = null;
      // At home its card sends the owner here, since no computer of its network has told the server yet (D-760): this one does.
      const tellsHome = server?.noPlan === "not_seen" && (await this.#atHome(look));
      // The one thing that --gpu and --no-gpu change where nothing is missing.
      const off = server?.gpu?.state === "off";
      const changesGpu = !this.#installed && (this.#options.gpu === true ? off : this.#options.gpu === false && server?.gpu !== undefined && !off);
      if (row.next === "sign-in" && this.#keys.length === 0 && !tellsHome && !changesGpu) return { device: look.device, replaced: false };
      // A no of before counts until he types --gpu.
      if (this.#options.gpu !== false && (this.#options.gpu || !off) && this.#first("gpu")) await this.#lookForGpu();
      this.#describe(row.line);
      for (const note of notesOf(look)) if (this.#first(note)) this.#say("note", note);
      const replaced = server?.state === "ready";
      const device = await this.#install(look, server !== undefined ? "ours" : maybe ? "maybe" : "new", rounds < DEFAULTS.addReconnectMax);
      if (device !== null) return { device, replaced };
      rounds++;
    }
  }

  /**
   * Whether the server with this id works at another address: what is at this one lost that key, or never had it. The hub
   * shows one as `ready` for a moment after its connection ended, and as `starting` while it sets itself up.
   */
  async #worksElsewhere(deviceId: string): Promise<boolean> {
    const { clock } = this.#io;
    const time = awake(clock, DEFAULTS.cliPollIntervalMs + DEFAULTS.setupHttpTimeoutMs);
    for (let now = 0; now < DEFAULTS.setupOwnMachineOnlineMs; now = time()) {
      const state = this.#hub?.servers?.find((s) => s.deviceId === deviceId)?.state;
      if (state !== "ready" && state !== "starting") return false;
      if (state === "ready" && now >= DEFAULTS.wsCloseGraceMs) {
        this.#elsewhere.add(deviceId);
        return true;
      }
      await this.#or(clock.sleep(DEFAULTS.cliPollIntervalMs));
      await this.#askHub();
    }
    return false;
  }

  /** The hub's code for a new server, and what the hub has before that one comes. */
  async #newCode(): Promise<string> {
    const servers = this.#hub?.servers ?? [];
    const taken = servers.find((s) => s.state === "offline" && s.name.toLowerCase() === this.#name.toLowerCase())?.name;
    this.#before = { ids: servers.map(({ deviceId }) => deviceId), ...(taken !== undefined && { taken }) };
    const { code, addId } = this.#answer(await this.#or(this.#io.code(this.#name, this.#options.address)));
    this.#addId = addId ?? null;
    return code;
  }

  /**
   * One install, and what the server told of its id. null: the server or the hub is not as it looked, so the add looks again.
   * A server that is `maybe` the hub's own gets no code and no key: it has to tell its id first.
   */
  async #install(look: Look, whose: "ours" | "new" | "maybe", again: boolean): Promise<string | null> {
    const io = this.#io;
    const server = this.#server;
    const { script, image } = this.#releaseThere();
    const part = look.outcome === "docker_missing" ? "docker_install" : look.outcome === "docker_stopped" ? "docker_start" : null;
    const password = look.root === "password" && look.docker !== "ok";
    if (password && !io.terminal) throw this.#stop("no_password");
    if (server?.gpu !== undefined) this.#gpuAt = server.gpu.at;
    if (this.#gpu?.there === false && this.#options.gpu && this.#first("no gpu")) this.#say("info", SAYS.no_gpu);
    // One that the hub has with his yes is not asked for again. What is there of the files already takes no more room.
    const folder = whose !== "ours" || server?.waitsForYes === true;
    if (whose === "new" && look.volumes !== "yes") this.#checkRoom(look);
    const parts: AgreementPart[] = [];
    if (part !== null && this.#first(part)) parts.push(part);
    // He typed --gpu, and nobody could look: the driver may be missing.
    if ((this.#gpu === null ? this.#options.gpu : this.#gpu?.driver) && this.#first("driver")) parts.push("gpu_driver");
    // A hub without room says so before he is asked. With room a no of his leaves no add in its list.
    let code = whose === "new" && !this.#hub?.connects.includes("server") ? await this.#newCode() : undefined;
    // A no to the driver alone is no end, and a no to the folder is one: each has its own question then.
    const asks = folder && this.#first("folder");
    const apart = asks && parts.length === 1 && parts[0] === "gpu_driver";
    if (apart) await this.#agree([], true);
    await this.#agree(parts, asks && !apart);
    const keys = whose === "maybe" ? [] : this.#keys;
    if (whose !== "maybe" && this.#first("keys")) await this.#takeKeys();

    this.#waiting(WAITS.prepare);
    const settings = [`LUNAFOLD_ROUTER_URL=${this.#hub?.hub}`];
    const secrets = keys.map((key) => key.value ?? "");
    for (const key of keys) settings.push(`${key.env}=${key.value}`);
    if (whose === "new") {
      code ??= await this.#newCode();
      settings.push(`LUNAFOLD_ENROLL_CODE=${code}`);
      secrets.push(code);
      // What setup has recorded was the server before at this address, also when this run ends in the middle.
      if (this.#record.own !== undefined) await this.#remember({ deviceId: undefined, signIn: this.#record.own.signIn && "wanted" });
    }
    const atHome = await this.#atHome(look);
    this.#here = password ? "tied" : "working";
    const install: Install = { script, image, settings, docker: part !== null, gpu: this.#wantsGpu, atHome };
    const { end, who, reason, ...told } = await (password ? this.#atTerminal(install, part, secrets, whose === "new") : this.#overSsh(install, part, secrets));
    // Where it ran already as it should, the look has told its id.
    const device = told.device || (whose === "ours" && end === "connected" ? look.device : "");
    // `connected`: another add was quicker, and what this one brought is there.
    if (end !== "done" && end !== "connected") {
      const row: Row & { next?: string } = Object.hasOwn(ENDS, end) ? ENDS[end as keyof typeof ENDS] : outcomeOf(look, end as Look["outcome"]);
      // A download names each step that it was at: only the last part says why.
      const why = end === "image_failed" ? reason.split(": ").at(-1) : reason;
      if (row.next === undefined || row.next === "stop") throw new Stopped(this.#told(row, { reason: why }, true));
      if (again) return null;
      throw this.#stop("half_way");
    }

    this.#here = "installed";
    this.#installed = true;
    this.#brought = end === "done" && this.#wantsGpu !== false && this.#gpu?.there === true;
    // On its way to the hub a new one still tells the id that it had before.
    const id = whose !== "new" || who === "connected" || end === "connected" ? device : "";
    this.#tells = whose === "new" ? id : id || this.#tells;
    // Where sudo asks for a password, or Lunafold stood still, only this tells which one it is.
    const its = whichServer(this.#hub?.servers ?? [], { tells: id, recorded: this.#id });
    this.#refused = LET_GO.has(who);
    const lost = this.#refused && whose !== "new" && its !== undefined;
    if (lost && !(await this.#worksElsewhere(its.deviceId))) throw this.#stop("key_lost", { server: its.name });
    if (lost || (whose === "ours" ? its?.deviceId !== this.#id : whose === "maybe" && its === undefined)) {
      if (again) return null;
      throw this.#stop("half_way");
    }
    if (whose === "maybe") this.#id = its?.deviceId;
    const { own, credential } = this.#record;
    const now = io.clock.now();
    // Without settings from before, the key that setup gave it is gone too.
    const keeps = look.files === "yes" ? credential : undefined;
    this.#record.credential = keys.length > 0 ? { kind: "api_key", setAt: now } : keeps;
    const hasKey = keys.length > 0 || (own?.signIn === undefined && keeps?.kind === "api_key");
    this.#record.done.machineSecrets = now;
    await this.#remember({ onlineAt: undefined, signIn: hasKey || !this.#sessions ? undefined : "wanted", ...(id !== "" && { deviceId: id }) });
    // Somebody else ended this code; nothing there says who it is; or it is the one, and its key comes with the next install.
    if (LET_GO.has(who) || (id === "" && end === "connected") || keys.length < this.#keys.length) {
      if (again) return null;
      throw this.#stop("half_way");
    }
    return id;
  }

  /** Sends the install and reads along. A lost connection ends nothing there: the same install tells how far it is. */
  async #overSsh(install: Install, part: AgreementPart | null, secrets: string[]): Promise<Ended> {
    // The longest silence of an install that goes well.
    const quietMs = DEFAULTS.aptWaitS * 1000;
    const time = awake(this.#io.clock, quietMs);
    const report = this.#report(part, false);
    for (let most = 0; ; ) {
      const { said, read } = reportReader(report, secrets);
      const { status } = await this.#call("sh -s", {
        stdin: installScript(install),
        limitMs: quietMs,
        onOutput: (text) => read(text) || time() > DEFAULTS.enrollmentCodeTtlMs,
      });
      if (said.end !== undefined) return { ...said, end: said.end };
      if (time() > DEFAULTS.enrollmentCodeTtlMs) throw this.#stop("waited_long");
      if (said.lines > most) {
        most = said.lines;
        this.#tries = 0;
      }
      await this.#again(status, most > 0);
    }
  }

  /**
   * The same where sudo asks for a password: on the owner's terminal, and it ends with its connection. sudo knows the
   * password on that terminal alone, so the sign-in opens there too, once the server is in the hub: with the code of this
   * add, or with the id that this add follows or finds there.
   */
  async #atTerminal(install: Install, part: AgreementPart | null, secrets: string[], isNew: boolean): Promise<Ended> {
    const agent = this.#opened === null ? this.#toSignIn()[0] : undefined;
    if (agent !== undefined) install.signIn = agent.kind;
    for (;;) {
      const { status, errors } = await this.#call("sh -s", { stdin: filesScript(install), limitMs: DEFAULTS.addLookTimeoutMs });
      if (status === 0) break;
      if (status !== null && status !== 255) {
        return { end: "files_failed", device: "", who: "", reason: reasonThere(errors.trim().split("\n").at(-1) ?? "", secrets) };
      }
      await this.#again(status);
    }
    this.#waiting(WAITS.prepare);
    const report = this.#report(part, true);
    report.signIn = (device) => {
      const its = isNew || (this.#id === undefined ? this.#hub?.servers?.some((s) => s.deviceId === device) : device === this.#id);
      if (agent === undefined || !its) return false;
      this.#opened = { agent: agent.kind, at: this.#io.clock.now(), well: false };
      this.#here = "connected";
      if (part !== null && this.#first("docker runs")) this.#say("done", SAYS.docker_runs);
      this.#say("done", SAYS.connected);
      this.#say("step", SAYS.sign_in, { agent: agent.pickerName });
      return true;
    };
    const { said, read } = reportReader(report, secrets, agent !== undefined);
    const { status } = await this.#call(installCommand(install), { terminal: true, limitMs: DEFAULTS.enrollmentCodeTtlMs, onOutput: read });
    if (agent !== undefined && this.#opened !== null) this.#opened.well = status === 0;
    // Where it never began, the file with the code is still there.
    if (said.lines === 0) await this.#call(`rm -f ${DIR}/install.env`, { limitMs: DEFAULTS.addConnectTimeoutMs });
    if (said.end === undefined) throw this.#stop("half_way");
    if (part !== null && said.end === "done" && this.#first("docker runs")) this.#say("done", SAYS.docker_runs);
    return { ...said, end: said.end };
  }

  /**
   * Waits until the hub shows the server, as `init` does (D-339), and shows this one by its id: another one can be online, or
   * another add can have been quicker. Where the install could not tell the id yet, a look does. false: nothing there says
   * that it is one of the hub's, and the next look decides what follows.
   */
  async #online({ device, replaced }: Running): Promise<boolean> {
    const { clock } = this.#io;
    const time = awake(clock, DEFAULTS.cliPollIntervalMs + DEFAULTS.setupHttpTimeoutMs + DEFAULTS.addLookTimeoutMs);
    // The runner that was replaced still counts as online for a moment.
    const counts = replaced && device === "" ? DEFAULTS.wsCloseGraceMs : 0;
    for (let unread = 0, unsure = 0; ; ) {
      this.#waiting(this.#opened === null ? WAITS.online : WAITS.sign_in);
      const answer = await this.#or(this.#io.hub());
      const now = time();
      if (isFailure(answer)) {
        if (++unread === DEFAULTS.addReconnectMax) this.#answer(answer);
      } else {
        unread = 0;
        const { servers = [] } = this.#heard(answer);
        const isReady = (s: AddHubServer | undefined): s is AddHubServer => s?.state === "ready" && now >= counts;
        // The one that the add follows, or the only one that came since this run asked for its code.
        const before = this.#before;
        const came = before === null ? [] : servers.filter((s) => !before.ids.includes(s.deviceId));
        const likely = this.#id !== undefined ? this.#server : came.length === 1 ? came[0] : undefined;
        const looks = device === "" && (isReady(likely) || now >= DEFAULTS.addLookAgainMs);
        const there = looks ? await this.#lookThere() : { who: "connected", device };
        const server = whichServer(servers, { tells: there.device });
        if (isReady(server) && there.who === "connected") {
          this.#id = server.deviceId;
          this.#name = server.name;
          if (this.#opened === null) this.#say("done", SAYS.connected);
          const taken = before?.taken;
          if (taken !== undefined && taken.toLowerCase() !== server.name.toLowerCase()) this.#say("note", SAYS.second_name, { wished: taken });
          return true;
        }
        const unknown = there.device !== "" && server === undefined;
        const unproven = isReady(likely) && (this.#id !== undefined || there.who === "");
        if (LET_GO.has(there.who) || ((unproven || unknown) && ++unsure > DEFAULTS.addReconnectMax)) return false;
      }
      if (now >= DEFAULTS.setupOwnMachineOnlineMs) throw this.#stop("not_online");
      await this.#or(clock.sleep(DEFAULTS.cliPollIntervalMs));
    }
  }

  /** The agents that are on and that the hub does not show as signed in there. An API key takes the place of a sign-in. */
  #toSignIn(): AgentProfile[] {
    const signedIn = this.#server?.signedIn ?? [];
    return !this.#sessions || this.#options.key ? [] : agentsOn().filter(({ kind }) => !signedIn.includes(kind));
  }

  /** Waits a moment until the hub knows of the sign-ins too: before that nobody can pick the server. */
  async #seen(): Promise<void> {
    const { clock } = this.#io;
    const time = awake(clock, DEFAULTS.cliPollIntervalMs + DEFAULTS.setupHttpTimeoutMs);
    while (this.#server?.signedIn !== undefined && this.#toSignIn().length > 0 && time() < DEFAULTS.addSignInSeenMs) {
      this.#waiting(WAITS.sign_in);
      await this.#or(clock.sleep(DEFAULTS.cliPollIntervalMs));
      const answer = await this.#or(this.#io.hub());
      if (!isFailure(answer)) this.#heard(answer);
    }
  }

  async #signIn(agent: AgentProfile): Promise<boolean> {
    if (this.#opened?.agent === agent.kind) return this.#opened.well;
    if (!this.#io.terminal) return false;
    this.#say("step", SAYS.sign_in, { agent: agent.pickerName });
    return this.#or(this.#io.login(agent.kind, this.#options.address, this.#ssh.socket()));
  }

  // ---- questions ------------------------------------------------------------------------------------------------------

  /** The one agreement (§6.8). A no to NVIDIA's driver alone is no end: the server comes without its GPU. */
  async #agree(parts: readonly AgreementPart[], folder = false): Promise<void> {
    const says = agreement(parts, this.#name, this.#host.host);
    if (says === null && !folder) return;
    const driver = parts.includes("gpu_driver");
    const alone = driver && parts.length === 1;
    // Nobody can say it here, and the server's page then shows the command.
    if (alone && !this.#options.yes && !this.#io.terminal && this.#options.gpu === undefined) return;
    if (folder) this.#say("info", SAYS.folder, this.#gets());
    if (says !== null) this.#say("info", says.sentence);
    if (!this.#options.yes && !this.#io.terminal) throw this.#stop("needs_yes");
    for (let question = alone ? SAYS.agree_driver : says === null ? SAYS.agree_again : SAYS.agree; ; question = alone ? question : SAYS.agree_again) {
      const answer = this.#options.yes ? "" : (await this.#ask(question))?.trim().toLowerCase();
      if (answer === "" || answer === "y" || answer === "yes" || answer === "ok") {
        if (driver) this.#wantsGpu = true;
        return;
      }
      if (answer === undefined || /^(n|no|none|skip|later|stop|quit|exit|q)$/.test(answer)) {
        if (!alone || answer === undefined) throw this.#stop("not_agreed");
        this.#wantsGpu = false;
        return this.#show("note", { line: fill(SAYS.no_driver, { name: this.#name }), command: `npx lunafold add ${this.#options.address} --gpu` });
      }
      if (answer === "?") for (const change of says?.changes ?? []) this.#say("info", change);
    }
  }

  /** What the server gets, as the hub counts it: the private projects are in no number. */
  #gets(): Values {
    const { projects, bytes } = this.#hub?.folder ?? { projects: 0, bytes: 0 };
    return { projects: projects === 0 ? "none yet" : `${projects} ${projects === 1 ? "project" : "projects"}`, size: projects + bytes === 0 ? undefined : size(bytes) };
  }

  /** All or nothing, by the rule of the server itself (whole-folder.md §3): said before anything is installed. */
  #checkRoom(look: Look): void {
    const { bytes } = this.#hub?.folder ?? { bytes: 0 };
    const free = Number(look.disk_free_mb) * 1024 * 1024;
    if (look.disk_free_mb === "" || bytes * 100 <= free * DEFAULTS.machineSpaceMaxPercent) return;
    throw this.#stop("no_room", { ...this.#gets(), free: size(free), most: String(DEFAULTS.machineSpaceMaxPercent) });
  }

  /** His yes for a server that the hub had before it. Where no install of this run has asked, this does. */
  async #giveYes(): Promise<void> {
    const server = this.#server;
    if (server?.waitsForYes !== true) return;
    if (this.#first("folder")) await this.#agree([], true);
    this.#answer(await this.#or(this.#io.wholeFolder(server.deviceId)));
    if (this.#first("projects")) this.#say("info", SAYS.projects);
  }

  /** --key: the keys that the environment has. */
  #keysFromEnv(): Key[] {
    return agentsOn().flatMap((agent) => {
      const way = agent.signIn.ways.find((w) => w.way === "api_key" && w.on.includes("machine"));
      if (way?.env === undefined || way.prefix === undefined) return [];
      const key: Key = { agent, env: way.env, prefix: way.prefix, value: this.#io.env[way.env]?.trim() || undefined };
      if (key.value === undefined && !this.#io.terminal) throw this.#stop("no_key", this.#aboutKey(key));
      if (key.value !== undefined && !isKey(key, key.value)) throw this.#stop("bad_key", this.#aboutKey(key));
      return [key];
    });
  }
  #aboutKey({ agent, env, prefix, value }: Key): Values {
    return { agent: agent.pickerName, maker: agent.maker, env, prefix, last: value?.slice(-4) };
  }

  /** Names each key that the server gets, and takes one that is missing. */
  async #takeKeys(): Promise<void> {
    for (const key of this.#keys) {
      const uses = key.value === undefined ? SAYS.uses_key : SAYS.uses_env_key;
      while (key.value === undefined) {
        const pasted = (await this.#ask(fill(SAYS.key, { name: this.#name, ...this.#aboutKey(key) }), true))?.trim();
        if (!pasted) throw this.#stop("not_agreed");
        if (isKey(key, pasted)) key.value = pasted;
        else this.#say("note", SAYS.bad_paste, this.#aboutKey(key));
      }
      this.#say("info", uses, this.#aboutKey(key));
    }
  }

  async #ask(question: string, hidden = false): Promise<string | null> {
    this.#quiet();
    const since = this.#io.clock.now();
    const answer = await this.#or(this.#io.ask(question, hidden));
    this.#asked += this.#io.clock.now() - since;
    return answer;
  }

  // ---- the hub, the server and the record ---------------------------------------------------------------------------------

  /** The server of this add, as the hub shows it. */
  get #server(): AddHubServer | undefined {
    return this.#hub?.servers?.find(({ deviceId }) => deviceId === this.#id);
  }
  /** What the hub has now. It wins over what the server says. */
  async #askHub(): Promise<AddHubAnswer> {
    return this.#heard(this.#answer(await this.#or(this.#io.hub())));
  }
  /** A server can have a name that somebody else gave it. */
  #heard({ servers = [], ...answer }: AddHubAnswer): AddHubAnswer {
    return (this.#hub = { ...answer, servers: servers.map((s) => ({ ...s, name: cleaned(s.name).replaceAll("`", "") })) });
  }

  /** The answer of the installed program, or the stop that its failure means. */
  #answer<T>(answer: Answer<T>): T {
    if (!isFailure(answer)) return answer;
    const { code, message } = answer.error;
    throw this.#stop(FAILURES.get(code) ?? "hub_refused", { reason: plainWords(message) || code });
  }

  #hubHost(): string | undefined {
    return this.#hub?.hub.replace(/^https?:\/\//, "");
  }

  #releaseThere(): Release {
    if (this.#release === null) throw new Error("no release");
    return this.#release;
  }

  /** One look (§6.2). A connection that was lost is made again. */
  async #lookThere(): Promise<Look> {
    const { script, image } = this.#releaseThere();
    for (;;) {
      const reader = lookReader();
      const { status } = await this.#call("sh -s", {
        stdin: lookScript(script, this.#hub?.hub ?? "", image),
        limitMs: DEFAULTS.addLookTimeoutMs,
        onOutput: reader.read,
      });
      const look = reader.look();
      if (look !== null) {
        this.#tries = 0;
        return (this.#look = look);
      }
      if (status !== null && status !== 255) throw this.#stop("no_answer");
      await this.#again(status, this.#here === "installed");
    }
  }

  /** Looks for a GPU (§6.7). Without an answer the server decides, which looks again by itself. */
  async #lookForGpu(): Promise<void> {
    if (this.#wait === null) this.#waiting(WAITS.look);
    const { read, gpu } = gpuReader();
    for (;;) {
      const { status } = await this.#call(GPU_LOOK, { stdin: this.#releaseThere().gpu, limitMs: DEFAULTS.addLookTimeoutMs, onOutput: read });
      this.#gpu = gpu();
      if (this.#gpu !== null || status !== 255) break;
      await this.#again(status);
    }
    this.#tries = 0;
  }

  /**
   * The server sets its GPU up by itself, and this only tells of it (§6.7): the add is over, and neither Ctrl-C nor a hub
   * that does not answer changes how it ended.
   */
  async #follow(): Promise<void> {
    try {
      await this.#tellOfGpu();
    } catch (e) {
      this.#quiet();
      if (!this.#io.interrupted.aborted) this.#verbose(String((e as Error).stack));
    }
  }

  async #tellOfGpu(): Promise<void> {
    const { clock } = this.#io;
    const card = () => this.#server?.gpu;
    /** It goes on by itself. */
    const goes = () => {
      const gpu = card();
      return gpu !== undefined && (gpu.state === "setting_up" || gpu.state === "restarting" || (gpu.state === "restart" && gpu.restart === "now"));
    };
    if (!this.#brought && !goes()) return;
    // Nobody is needed there any more: the lock is free for another setup, and the server has one login less.
    await this.#ssh.close().catch(() => undefined);
    await this.#unlock?.();
    this.#unlock = null;

    const time = awake(clock, DEFAULTS.cliPollIntervalMs + DEFAULTS.setupHttpTimeoutMs);
    let words = WAITS.gpu;
    /** Since when the server is there and says nothing new, as in its first seconds after an install or a restart. */
    let quiet: number | null = null;
    let went = false;
    for (;;) {
      const now = time();
      const gpu = card();
      const old = gpu === undefined || (!went && gpu.at === this.#gpuAt && gpu.state !== "ready" && !goes());
      went ||= goes();
      if (!old && !goes()) {
        const command = gpu.state === "off" ? `npx lunafold add ${this.#options.address} --gpu` : undefined;
        return this.#show(gpu.state === "ready" ? "done" : "note", { line: cleaned(gpu.line).slice(0, DEFAULTS.gpuLineMaxChars), command });
      }
      if (!old) words = gpu.state !== "setting_up" ? WAITS.gpu_restart : gpu.reason === "waits_for_quiet" ? WAITS.gpu_quiet : WAITS.gpu;
      quiet = old && this.#server?.state === "ready" ? (quiet ?? now) : null;
      if (now >= DEFAULTS.addGpuWaitMs || (quiet !== null && now - quiet >= DEFAULTS.addLookTimeoutMs)) {
        return went ? this.#say("info", SAYS.gpu_goes_on) : this.#quiet();
      }
      this.#waiting(words);
      await this.#or(clock.sleep(DEFAULTS.cliPollIntervalMs));
      const answer = await this.#or(this.#io.hub());
      if (!isFailure(answer)) this.#heard(answer);
    }
  }

  /** Whether install.sh gets `--at-home` (contracts/power.md §1.3): nobody told the server yet, and this computer can. */
  async #atHome(look: Look): Promise<boolean> {
    return look.at_home !== "yes" && this.#or(this.#io.atHome(look.home_ip, look.home_gateway));
  }

  #call(command: string, how: Omit<SshCall, "args">): Promise<SshEnd> {
    return this.#or(this.#ssh.call(command, how));
  }

  /**
   * After a call that came to nothing: at most three tries in a row. One that ran into its limit counts for two. It was
   * silence, or a night in between, in which the timers of a Mac go on: the next one starts at once.
   */
  async #again(status: number | null, begun = false): Promise<void> {
    this.#tries += status === null ? 2 : 1;
    if (this.#tries > DEFAULTS.addReconnectMax) throw this.#stop(begun ? "lost" : status === 255 ? "no_ssh" : "no_answer");
    if (status === null) return;
    this.#waiting(WAITS.lost);
    await this.#or(this.#io.clock.sleep(DEFAULTS.addLookAgainMs));
  }

  /** `raw`: ssh has the terminal, which then ends no line by itself. */
  #report(part: AgreementPart | null, raw: boolean): Report {
    const steps = ["docker", "image", "start"];
    const waits = [part === "docker_install" ? WAITS.docker_install : WAITS.docker_start, WAITS.image, WAITS.start];
    // After a lost connection the lines come again from the first one, and the wait does not go back.
    let far = 0;
    return {
      step: (name) => {
        if (name === "image" && part !== null && !raw && this.#first("docker runs")) this.#say("done", SAYS.docker_runs);
        far = Math.max(far, steps.indexOf(name));
        if (steps.includes(name)) this.#waiting(waits[far] ?? "");
      },
      program: (text) => {
        if (!raw) return this.#verbose(text);
        if (!this.#options.verbose) return;
        this.#quiet();
        this.#io.raw(`${text}\r\n`);
      },
      password: (text) => {
        this.#quiet();
        this.#io.raw(text);
      },
      signIn: () => false,
      screen: (text) => this.#io.raw(text, true),
    };
  }

  /** This computer reads the server's key, for environment values (contracts/values.md §3.3). Nothing waits for it. */
  async #readKey(): Promise<void> {
    const { address } = this.#options;
    if (await this.#or(this.#io.trust(address, this.#ssh.socket()))) return;
    this.#show("note", { line: fill(SAYS.no_key, { name: this.#name }), command: `lunafold values trust --ssh ${address}` });
  }

  /** Big files go straight there from now on (contracts/data-moves.md §10). It waits for two looks at most, and one line says where they cannot. */
  async #bigFiles(): Promise<void> {
    const id = this.#id;
    if (id === undefined) return;
    this.#waiting(WAITS.big_files);
    const why = await this.#or(this.#io.bigFiles(this.#options.address, id, this.#ssh.socket()));
    if (why === "jump") return this.#say("note", SAYS.big_files_stay);
    this.#quiet();
    if (why !== "") this.#verbose(`no way for big files: ${why}`);
  }

  /** The hub shows the server, and its agents can work there. On a key that setup gave it there is no sign-in to note. */
  async #signedIn(): Promise<void> {
    const { own, credential } = this.#record;
    const onKey = own?.signIn === undefined && credential?.kind === "api_key";
    if (!onKey) this.#record.credential = undefined;
    const onlineAt = own?.onlineAt ?? this.#io.clock.now();
    await this.#remember({ onlineAt, deviceId: this.#id, signIn: onKey || !this.#sessions ? undefined : "confirmed" });
  }

  /** What `init` records of a server, in the same fields, so that its update, `--recover` and uninstall know this one. */
  async #remember(own: Partial<NonNullable<ServerRecord["own"]>>): Promise<void> {
    this.#record.machine = { provider: "own", name: this.#name };
    this.#record.own = { ...this.#record.own, ...own, mode: "ssh", host: this.#options.address, image: this.#release?.image };
    this.#record.servers = knownServers(this.#record);
    if (this.#record.servers.length === 0) delete this.#record.servers;
    this.#record.done.machineSecrets ??= this.#io.clock.now();
    await this.#or(this.#io.record.write(this.#record));
  }

  // ---- the screen ---------------------------------------------------------------------------------------------------------

  /** Waits for `work`, or for Ctrl-C. */
  async #or<T>(work: Promise<T>): Promise<T> {
    const result = await Promise.race([work, this.#interrupt]);
    if (this.#io.interrupted.aborted) throw new Error("interrupted");
    return result;
  }

  #first(what: string): boolean {
    if (this.#once.has(what)) return false;
    this.#once.add(what);
    return true;
  }

  /** The line about the server, once. */
  #describe(outcome?: string): boolean {
    if (this.#look === null || !this.#first("the server")) return false;
    this.#say("done", [serverLine(this.#name, this.#look), outcome].filter(Boolean).join(" "));
    return true;
  }

  #told(row: Row, values: Values = {}, there = false): Row {
    const all = {
      name: this.#name,
      address: this.#options.address,
      typed: hostOf(this.#options.address),
      user: this.#host.user,
      host: this.#host.known,
      hub: this.#hubHost(),
      registry: this.#release?.image.split("/")[0],
      ...values,
    };
    return told(row, all, this.#look, there);
  }
  #stop(stop: Stop, values: Values = {}): Stopped {
    return new Stopped(this.#told(STOPS[stop], values), stop);
  }

  #say(kind: LineKind, text: string, values: Values = {}): void {
    this.#quiet();
    this.#io.line(kind, fill(text, { name: this.#name, ...values }));
  }
  #show(kind: LineKind, { line, command }: Row): void {
    this.#quiet();
    this.#io.line(kind, line);
    if (command !== undefined) this.#io.line("command", command);
  }

  #waiting(text: string): void {
    const words = fill(text, { name: this.#name });
    if (this.#wait?.words === words) return;
    this.#quiet();
    this.#wait = { words, clear: this.#io.wait(words) };
  }
  #quiet(): void {
    this.#wait?.clear();
    this.#wait = null;
  }

  /** What another program said, for --verbose. */
  #verbose(text: string): void {
    if (!this.#options.verbose) return;
    for (const line of text.split("\n")) if (line.trim() !== "") this.#io.line("program", cleaned(line));
  }
}
