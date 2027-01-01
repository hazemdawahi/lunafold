// A stand-in for Docker on a computer (contracts/environment.md §11.1, §11.7): a program with prepared answers, and the
// socket of its engine. It writes down each call. What it starts answers at its port with the first bytes of its kind, so it
// proves which calls come and in which order, not that Docker understands them. The real one is never met: the daemon's test
// switch LUNAFOLD_TEST_DOCKER names this program in its place, and no port is a usual one.
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer as httpServer, type RequestListener, type Server } from "node:http";
import { createServer, type Server as TcpServer, type Socket } from "node:net";
import { basename, join } from "node:path";

/** One start of the program. */
export interface DockerCall {
  args: string[];
  /** Its arguments with blanks between them. */
  line: string;
  /** Where it ran. */
  dir: string;
  path: string;
  /** Only of a call that reads one (`-f -`). */
  stdin: string;
  /** Those of the watched files that were on the disk then. */
  there: string[];
}

export interface Container {
  id: string;
  name: string;
  image: string;
  labels: Record<string, string>;
  /** "5432/tcp" → the port of this computer. */
  ports: Record<string, number>;
  running: boolean;
}

/** What `docker compose config --format json` says, as far as the stand-in reads it itself. */
export interface Composed {
  name: string;
  services: Record<string, { image?: string; ports?: { target: number; published: string; [key: string]: unknown }[]; [key: string]: unknown }>;
  volumes?: Record<string, { name?: string }>;
  [key: string]: unknown;
}

/** Servers that say the first bytes of Postgres (5432) and of Redis (6379), at any port of this computer. */
export class Databases {
  private readonly open = new Map<number, { server: TcpServer; calls: Set<Socket> }>();

  async start(kind: number, port: number): Promise<void> {
    const calls = new Set<Socket>();
    const server = createServer((c) => {
      calls.add(c);
      c.on("close", () => calls.delete(c));
      c.on("error", () => {}); // who only looked whether somebody is there
      c.once("data", (said) => {
        if (kind === 5432 && said.length === 8 && said.readUInt32BE(4) === 80877103) c.write("N");
        else if (kind === 6379 && said.toString() === "PING\r\n") c.write("-NOAUTH Authentication required.\r\n");
        else c.destroy();
      });
    });
    this.open.set(port, { server, calls });
    await new Promise<void>((done, fail) => server.once("error", fail).listen(port, "127.0.0.1", done));
  }

  async stop(...ports: number[]): Promise<void> {
    for (const port of ports.length > 0 ? ports : [...this.open.keys()]) {
      const one = this.open.get(port);
      this.open.delete(port);
      for (const c of one?.calls ?? []) c.destroy();
      await new Promise<void>((done) => (one ? one.server.close(() => done()) : done()));
    }
  }

  answers(port: number): boolean {
    return this.open.has(port);
  }

  /** Free ports of this computer, none of them a usual one of a database. */
  static async free(n: number): Promise<number[]> {
    const all = await Promise.all(Array.from({ length: n }, async () => {
      const s = createServer();
      await new Promise<void>((done) => s.listen(0, "127.0.0.1", done));
      return s;
    }));
    return Promise.all(all.map(async (s) => {
      const { port } = s.address() as { port: number };
      await new Promise<void>((done) => s.close(() => done()));
      return port;
    }));
  }
}

/** A call lies in a folder of its own, and the harness answers it there. */
const PROGRAM = (dir: string): string => `#!/bin/sh
c=$(mktemp -d '${dir}/call.XXXXXX') || exit 97
for a in "$@"; do printf '%s\\0' "$a"; done > "$c/args"
pwd > "$c/dir"
printf %s "$PATH" > "$c/path"
case " $* " in *' -f - '*) /bin/cat > "$c/stdin" ;; esac
/usr/bin/curl -s --unix-socket '${dir}/c' "http://call/\${c##*/}" > /dev/null || exit 98
/bin/cat "$c/out"
/bin/cat "$c/err" >&2
[ ! -s "$c/err" ]
`;

const serve = async (socket: string, answer: RequestListener): Promise<Server> => {
  const s = httpServer(answer);
  await new Promise<void>((done, fail) => s.once("error", fail).listen(socket, done));
  return s;
};

export class Docker {
  readonly calls: DockerCall[] = [];
  readonly containers: Container[] = [];
  readonly databases = new Databases();
  /** What `docker compose config` says of a file: it is asked at each call. A file that is not here is an error. */
  readonly files = new Map<string, () => Composed>();
  /** Files that each call looks for. */
  readonly watch: string[] = [];
  /** Names of the containers whose database has something in it. The others are empty. */
  readonly filled = new Set<string>();
  private readonly images = new Set<string>();
  private readonly volumes = new Set<string>();
  private readonly dir: string;
  private made = 0;
  private asks: Server | null = null;
  private engine: Server | null = null;
  private held: { word: string; until: Promise<void> } | null = null;

  private constructor() {
    this.dir = mkdtempSync("/tmp/lfd"); // a socket's path has at most 103 bytes on a Mac
  }

  /** There is no Docker yet: `appear` brings it, and `open` starts it. */
  static async make(): Promise<Docker> {
    const d = new Docker();
    d.asks = await serve(join(d.dir, "c"), (req, res) => {
      void d.answer(join(d.dir, basename(req.url ?? ""))).then(() => res.end(), (err: unknown) => res.destroy(err as Error));
    });
    return d;
  }

  /** For LUNAFOLD_TEST_DOCKER. */
  get program(): string {
    return join(this.dir, "docker");
  }

  /** Docker Desktop is installed, and closed. */
  appear(): this {
    mkdirSync(`${this.program}.app`, { recursive: true });
    writeFileSync(this.program, PROGRAM(this.dir), { mode: 0o755 });
    return this;
  }

  async open(): Promise<this> {
    this.engine ??= await serve(join(this.dir, "s"), (req, res) => void res.writeHead(req.url === "/_ping" ? 200 : 404).end("OK"));
    return this;
  }

  /** It is quit, or gone with its computer: nothing of it answers any more. */
  async stop(): Promise<void> {
    await this.databases.stop();
    for (const s of [this.engine, this.asks]) {
      s?.closeAllConnections();
      await new Promise<void>((done) => (s ? s.close(() => done()) : done()));
    }
    // A daemon that still runs may ask in this moment.
    rmSync(this.dir, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }

  /** A call with this word waits until the answer is called. */
  hold(word: string): () => void {
    let go = (): void => {};
    this.held = { word, until: new Promise<void>((done) => (go = done)) };
    return () => {
      this.held = null;
      go();
    };
  }

  /** The owner runs `docker compose up -d` with these of the file's services, or with all: containers with Compose's labels. */
  async up(file: string, ...services: string[]): Promise<void> {
    const x = this.files.get(file)?.();
    if (x === undefined) throw new Error(`the docker stand-in has no ${file}`);
    await this.run(x, join(file, ".."), file, services.length > 0 ? services : Object.keys(x.services));
  }

  /** What the Supabase CLI leaves running for the project in `dir`. */
  supabase(dir: string): void {
    for (const part of ["db", "auth", "kong"]) {
      const name = basename(dir);
      this.add({ name: `supabase_${part}_${name}`, image: `public.ecr.aws/supabase/${part}:1`, ports: {}, running: true,
        labels: { "com.supabase.cli.project": name, "com.supabase.cli.workdir": dir, "com.docker.compose.project": name } });
    }
  }

  /** The owner stops one: it stays, and its port is free. */
  async quit(name: string): Promise<void> {
    const c = this.containers.find((x) => x.name === name);
    if (c === undefined) throw new Error(`the docker stand-in has no container ${name}`);
    c.running = false;
    await this.databases.stop(...Object.values(c.ports));
  }

  /** The calls whose arguments have this word. */
  with(word: string): DockerCall[] {
    return this.calls.filter((c) => c.args.includes(word));
  }

  private add(c: Omit<Container, "id">): void {
    this.containers.push({ id: (++this.made).toString(16).padStart(64, "0"), ...c });
  }

  private async run(x: Composed, dir: string, files: string, services: string[]): Promise<void> {
    for (const service of services) {
      const s = x.services[service];
      if (s === undefined) throw new Error(`no such service: ${service}`);
      const ports = Object.fromEntries((s.ports ?? []).map((p) => [`${p.target}/tcp`, Number(p.published)]));
      this.add({ name: `${x.name}-${service}-1`, image: s.image ?? "", ports, running: true, labels: {
        "com.docker.compose.project": x.name, "com.docker.compose.project.working_dir": dir, "com.docker.compose.project.config_files": files, "com.docker.compose.service": service } });
      for (const [inside, port] of Object.entries(ports)) await this.databases.start(Number.parseInt(inside, 10), port);
    }
    for (const v of Object.values(x.volumes ?? {})) if (v.name !== undefined) this.volumes.add(v.name);
  }

  private async answer(at: string): Promise<void> {
    const read = (name: string): string => (existsSync(join(at, name)) ? readFileSync(join(at, name), "utf8") : "");
    const args = read("args").split("\0").slice(0, -1);
    const call = { args, line: args.join(" "), dir: read("dir").trimEnd(), path: read("path"), stdin: read("stdin"), there: this.watch.filter((f) => existsSync(f)) };
    this.calls.push(call);
    if (this.held !== null && args.includes(this.held.word)) await this.held.until;
    let [out, err] = ["", ""];
    try {
      out = await this.say(call);
    } catch (e) {
      err = `${(e as Error).message}\n`;
      out = ((e as Error).cause as string | undefined) ?? "";
    }
    writeFileSync(join(at, "out"), out);
    writeFileSync(join(at, "err"), err);
  }

  /** What it writes to its output. What is thrown goes to its standard error, and it ends with 1. */
  private async say({ args, line, stdin, dir }: DockerCall): Promise<string> {
    const last = args.at(-1) as string;
    const known = (what: string, all: Set<string>): string => {
      const asked = args.slice(2).filter((a, i, l) => !a.startsWith("-") && l[i - 1] !== "--format");
      const not = asked.filter((a) => !all.has(a));
      const here = JSON.stringify(asked.filter((a) => all.has(a)).map((Name) => ({ Name })));
      if (not.length > 0) throw new Error(`Error: No such ${what}: ${not[0]}`, { cause: here }); // those that are here it says too
      return here;
    };
    switch (args.slice(0, 2).join(" ")) {
      case "context inspect":
        return `unix://${join(this.dir, "s")}\n`;
      case "compose version":
        return "Docker Compose version v5.6.1\n";
      case "container ls":
        return this.containers.map((c) => `${c.id}\n`).join("");
      case "container inspect":
        return JSON.stringify(this.containers.map(inspected).filter((c) => args.includes(c.Id)));
      case "container exec": { // a question to the database in it: how many tables, or keys, it has
        const c = this.containers.find((x) => args.includes(x.id));
        if (c?.running !== true) throw new Error("Error response from daemon: container is not running");
        return this.filled.has(c.name) ? "1\n" : "0\n";
      }
      case "container stop":
      case "container rm": { // by its number, and never with force
        const c = this.containers.find((x) => x.id === last);
        if (args.length !== 3) break;
        if (c === undefined) throw new Error(`Error response from daemon: No such container: ${last}`);
        if (args[1] === "stop") await this.quit(c.name);
        else if (c.running) throw new Error(`Error response from daemon: cannot remove container "/${c.name}": container is running: stop the container before removing or force remove`);
        else this.containers.splice(this.containers.indexOf(c), 1);
        return `${last}\n`;
      }
      case "image inspect":
        return known("image", this.images);
      case "volume inspect":
        return known("volume", this.volumes);
    }
    if (args[0] !== "compose") throw new Error(`the docker stand-in refuses: ${line}`);
    const after = (name: string): string => args[args.indexOf(name) + 1] as string;
    if (args.includes("config")) {
      const x = this.files.get(after("-f"));
      if (x === undefined || !existsSync(after("-f"))) throw new Error("no configuration file provided: not found");
      return JSON.stringify(x());
    }
    if (!args.includes("-f")) { // as the owner types it, in the project's folder
      if (args[1] !== "up" || args[2] !== "-d") throw new Error(`the docker stand-in refuses: ${line}`);
      await this.up(join(dir, "compose.yaml"), ...args.slice(3));
      return "";
    }
    const x = JSON.parse(stdin) as Composed;
    if (args.includes("pull")) this.images.add(x.services[last]?.image ?? "");
    else if (args.includes("up")) await this.run(x, after("--project-directory"), "-", [last]);
    else throw new Error(`the docker stand-in refuses: ${line}`);
    return "";
  }
}

/** A container as `docker container inspect` says it, with the fields that Lunafold reads. */
function inspected(c: Container) {
  const bound = Object.fromEntries(Object.entries(c.ports).map(([inside, port]) => [inside, [{ HostIp: "127.0.0.1", HostPort: String(port) }]]));
  const started = new Date(Date.now() - 60 * 60 * 1000).toISOString();
  return {
    Id: c.id, Name: `/${c.name}`, RestartCount: 0, State: { Status: c.running ? "running" : "exited", Running: c.running, StartedAt: started, FinishedAt: c.running ? "0001-01-01T00:00:00Z" : new Date().toISOString() },
    Config: { Image: c.image, Labels: c.labels }, HostConfig: { PortBindings: bound }, NetworkSettings: { Ports: c.running ? bound : {} }, Mounts: [],
  };
}
