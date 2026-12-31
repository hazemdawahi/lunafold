// A clean computer of run.mjs, from the inside. Root is the world around it: Cloudflare's API, GitHub's downloads and npm's
// registry at their own names on a real HTTPS port, the hub under `wrangler dev` at the address that it got, and the person's
// browser or phone. The person types one line into a terminal, and nothing else.
//
//   node --experimental-transform-types inside.ts <plain | server> <whole | cut | slow | update | leave>
//
// It prints what the person saw, then one line of JSON: what failed, and what it measured.
import { type ChildProcess, execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { resolve4 } from "node:dns/promises";
import { appendFileSync, chmodSync, cpSync, createReadStream, existsSync, globSync, lstatSync, mkdirSync, openSync, readdirSync, readFileSync, readlinkSync, renameSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { createServer as createHttpServer, type IncomingMessage, type ServerResponse } from "node:http";
import { createServer as createHttpsServer, request } from "node:https";
import { basename, dirname, join } from "node:path";
import { Transform } from "node:stream";
import { StringDecoder } from "node:string_decoder";
import { setTimeout as sleep } from "node:timers/promises";
import { getCACertificates, setDefaultCACertificates } from "node:tls";
import { writeStubs } from "../../../e2e/src/stubs.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { CF } from "../../src/io/cloudflare-api.ts";
import { cfError, FakeCloudflare } from "../helpers/fake-cloud.ts";
import { isCode } from "../helpers/scan.ts";
import { Screen } from "../terminal/screen.ts";

const [computer, scene] = process.argv.slice(2);
const RELEASE = "/release";
const WORLD = "/world";
const SAM = "/home/sam";
/** Cloudflare, GitHub and npm, the hub, and where the stand-in wrangler brings its upload. */
const INTERNET = "127.0.0.2";
const HUB = "127.0.0.3";
const UPLOADS = 8788;
const packageIn = (dir: string) => {
  const tgz = globSync(`${dir}/*.tgz`)[0] ?? "";
  return { dir, tgz, version: basename(tgz, ".tgz").replace("lunafold-", "") };
};
const NEW = packageIn(RELEASE);
/** What npm's registry gives as the newest: in the scenes `update` and `second` first the release before this one. */
let latest = scene === "update" || scene === "second" ? packageIn("/before") : NEW;
const NPM = "registry.npmjs.org";
const NPX = "npx --yes lunafold";
const HELLO = "Hello from a clean computer.\n";

const run = (command: string, ...args: string[]) => execFileSync(command, args, { cwd: WORLD, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
async function until<T>(what: string, seconds: number, ask: () => T | undefined | false | Promise<T | undefined | false>): Promise<T> {
  for (const end = Date.now() + seconds * 1000; Date.now() < end; await sleep(50)) {
    const answer = await ask();
    if (answer !== undefined && answer !== false) return answer;
  }
  throw new Error(`${what}: not within ${seconds} s`);
}

// ---- The world ----

const KEY = ["-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "2"];
/** `<name>.pem` and `<name>.key` for these hosts, from the authority that this computer trusts. */
const certificate = (name: string, ...hosts: string[]) =>
  run("openssl", "req", "-x509", "-CA", "ca.pem", "-CAkey", "ca.key", ...KEY, "-keyout", `${name}.key`, "-out", `${name}.pem`, "-subj", `/CN=${name}`, "-addext", `subjectAltName=${hosts.map((host) => `DNS:${host}`).join()}`);

const cloud = new FakeCloudflare(undefined as never, Date.now);
// A new account has no address name yet.
if (scene === "whole") cloud.subdomain = null;

/** The paths of src/io/cloudflare-api.ts, answered by the fake that setup's other tests ask without a network. */
async function cloudflare(method: string, path: string, token: string, body: Record<string, unknown>): Promise<unknown> {
  // The sign-in that lives now, and none that has ended.
  cloud.live = new Set([signedIn() ?? ""]);
  const api = cloud.api(token);
  const [, account = "", product, kind, name = "", ...rest] = path.split("/").slice(3).map(decodeURIComponent);
  const no = (status: number, code: string): never => {
    throw cfError(status, code, "not here");
  };
  switch ([method, product, kind, ...rest].join(" ").trim()) {
    case "GET":
      return {};
    case "GET workers workers":
      return (await api.listWorkers(account)).map((w) => ({ name: w.name, created_on: new Date(w.createdAt ?? 0).toISOString() }));
    case "GET workers scripts settings": {
      const { vars, bindings } = (await api.workerSettings(account, name)) ?? no(404, CF.notFound);
      const plain = Object.entries(vars).map(([of, text]) => ({ name: of, type: "plain_text", text }));
      return { bindings: [...plain, ...bindings.map(({ bucket, ...b }) => ({ ...b, bucket_name: bucket }))] };
    }
    case "GET workers subdomain":
      return { subdomain: (await api.getWorkersSubdomain(account)) ?? no(404, CF.notFound) };
    case "PUT workers subdomain":
      return api.createWorkersSubdomain(account, String(body.subdomain));
    case "GET workers subdomains":
      return no(400, (await api.subdomainAvailable(account, name)) ? CF.subdomainAvailable : CF.subdomainUnavailable);
    case "GET workers services":
      return (await api.workerExists(account, name)) ? {} : no(404, CF.notFound);
    case "POST r2 buckets":
      return (await api.createBucket(account, String(body.name))) === "created" ? {} : no(409, CF.bucketConflict);
    case "GET r2 buckets":
      return (await api.getBucket(account, name)) ?? no(404, "10006");
    case "GET r2 buckets domains managed":
      return api.getManagedDomain(account, name);
    case "PUT r2 buckets domains managed":
      return api.setManagedDomain(account, name, body.enabled === true);
    case "GET r2 buckets domains custom":
      return { domains: (await api.listBucketCustomDomains(account, name)).map((domain) => ({ domain })) };
    default:
      return no(404, "7003");
  }
}

const read = async (req: IncomingMessage) => JSON.parse(Buffer.concat(await req.toArray()).toString() || "{}") as Record<string, unknown>;

/** The bytes a second that this computer loads in the scene `slow`, all together. */
const SLOW = 500_000;
/** When the line is free again. */
let free = 0;
const line = () =>
  new Transform({
    transform(piece: Buffer, _encoding, done) {
      if (scene !== "slow") return done(null, piece);
      free = Math.max(free, Date.now()) + (piece.length / SLOW) * 1000;
      setTimeout(() => done(null, piece), free - Date.now());
    },
  });
/** The slow line also breaks once, in the middle of the program. */
let breaks = scene === "slow";

/** What npm asked its registry for. */
const packages: string[] = [];
/** npm's registry, where `lunafold` is the package of this build. For all else the real one is asked. */
async function registry(req: IncomingMessage, res: ServerResponse): Promise<void> {
  packages.push(req.url ?? "");
  const { tgz, version } = latest;
  const tarball = `/lunafold/-/${basename(tgz)}`;
  if (req.url === tarball) return void createReadStream(tgz).pipe(line()).pipe(res);
  if (req.url === "/lunafold") {
    const manifest = JSON.parse(run("tar", "-xOzf", tgz, "package/package.json")) as object;
    const _hasShrinkwrap = run("tar", "-tzf", tgz).includes("package/npm-shrinkwrap.json");
    const dist = { tarball: `https://${NPM}${tarball}`, integrity: `sha512-${createHash("sha512").update(readFileSync(tgz)).digest("base64")}` };
    return void res.end(JSON.stringify({ name: "lunafold", "dist-tags": { latest: version }, versions: { [version]: { ...manifest, _hasShrinkwrap, dist } } }));
  }
  const [host] = await resolve4(NPM);
  const real = request({ host, servername: NPM, method: req.method, path: req.url, headers: req.headers }, (answer) => {
    answer.pipe(line()).pipe(res.writeHead(answer.statusCode ?? 502, answer.headers));
  });
  real.on("error", () => res.destroy());
  req.pipe(real);
}

/** Cloudflare's API, GitHub's downloads and npm's registry. */
function internet(): void {
  certificate("internet", "api.cloudflare.com", "github.com", NPM);
  appendFileSync("/etc/hosts", `${INTERNET} api.cloudflare.com github.com ${NPM}\n`);
  createHttpsServer({ key: readFileSync(`${WORLD}/internet.key`), cert: readFileSync(`${WORLD}/internet.pem`) }, async (req, res) => {
    const { host, pathname } = new URL(req.url ?? "/", `https://${req.headers.host}`);
    if (host === NPM) return registry(req, res);
    if (host === "github.com") {
      const of = [NEW, latest].find(({ version }) => pathname.startsWith(`/hazemdawahi/lunafold/releases/download/v${version}/`));
      const file = join(of?.dir ?? "/none", basename(pathname));
      if (!existsSync(file)) return void res.writeHead(404).end();
      res.writeHead(200, { "content-length": statSync(file).size });
      if (!breaks) return void createReadStream(file).pipe(line()).pipe(res);
      breaks = false;
      return void createReadStream(file, { end: 2_000_000 }).pipe(line()).on("end", () => res.destroy()).pipe(res, { end: false });
    }
    const answer = (status: number, body: object) => void res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(body));
    try {
      const result = await cloudflare(req.method ?? "", pathname, (req.headers.authorization ?? "").replace("Bearer ", ""), await read(req));
      answer(200, { success: true, errors: [], result: result ?? null, result_info: { total_pages: 1 } });
    } catch (e) {
      if (!(e instanceof ApiError)) throw e;
      answer(e.status, { success: false, errors: [{ code: Number(e.code), message: e.message }], result: null });
    }
  }).listen(443, INTERNET);
  createHttpServer(async (req, res) => void res.end(JSON.stringify(await upload(await read(req) as unknown as Upload)))).listen(UPLOADS, "127.0.0.1");
}

/** An upload (`config` is a file beside the hub's), or new secrets for the hub of that name. */
interface Upload {
  config?: string;
  name?: string;
  secrets: Record<string, string | null>;
}
/** The whole wrangler, for the hub: the one that setup installs has no runtime. */
const WRANGLER = "/opt/hub/node_modules/wrangler/bin/wrangler.js";
let hub: ChildProcess | undefined;
/** The hub that setup uploads: what it put into its folder is all that runs. Its data stays from one upload to the next. */
async function upload({ config: path, name = "", secrets }: Upload): Promise<string[]> {
  const dir = `${WORLD}/hub`;
  if (path !== undefined) {
    rmSync(dir, { recursive: true, force: true });
    cpSync(dirname(path), dir, { recursive: true });
  }
  const config = path === undefined ? cloud.workers.get(name)?.config : JSON.parse(readFileSync(path, "utf8"));
  const host = config.vars.LUNAFOLD_RP_ID;
  const before = cloud.workers.get(config.name);
  const kept = Object.fromEntries(Object.entries({ ...before?.secrets, ...secrets }).filter((entry): entry is [string, string] => entry[1] !== null));
  writeFileSync(`${dir}/.dev.vars`, Object.entries(kept).map(([of, value]) => `${of}=${value}\n`).join(""), { mode: 0o600 });
  // `wrangler dev` hands on only the secrets that the configuration names. Cloudflare hands on each one of the Worker.
  writeFileSync(`${dir}/wrangler.json`, JSON.stringify({ ...config, secrets: { required: Object.keys(kept) } }));
  cloud.workers.set(config.name, { config, secrets: kept, deploys: (before?.deploys ?? 0) + 1, createdAt: before?.createdAt ?? Date.now() });
  if (before === undefined) {
    certificate("hub", host);
    appendFileSync("/etc/hosts", `${HUB} ${host}\n`);
  }
  if (hub?.pid !== undefined) {
    const gone = new Promise((resolve) => hub?.once("exit", resolve));
    const group = -hub.pid;
    process.kill(group, "SIGTERM");
    // With a computer connected, wrangler waits for that connection.
    const forced = setTimeout(() => process.kill(group, "SIGKILL"), 5000);
    await gone;
    clearTimeout(forced);
  }
  const log = openSync(`${WORLD}/hub.log`, "a");
  const at = ["--ip", HUB, "--port", "443", "--local-protocol", "https", "--https-key-path", `${WORLD}/hub.key`, "--https-cert-path", `${WORLD}/hub.pem`];
  hub = spawn(process.execPath, [WRANGLER, "dev", "--config", `${dir}/wrangler.json`, ...at, "--persist-to", `${WORLD}/state`, "--show-interactive-dev-session=false"], {
    cwd: dir,
    detached: true,
    stdio: ["ignore", log, log],
    env: { PATH: process.env.PATH, HOME: WORLD, WRANGLER_SEND_METRICS: "false", CLOUDFLARE_CF_FETCH_ENABLED: "false", NO_COLOR: "1" },
  });
  await until("the hub answers at its address", 90, () => fetch(`https://${host}/v1/health`).then((r) => r.ok, () => false));
  return [`https://${host}`];
}

/** Where setup installs Cloudflare's tool, and starts it from. */
const TOOL = `${SAM}/.lunafold/tools/wrangler/${DEFAULTS.wranglerVersion}/node_modules/wrangler/bin`;
/** What the wrangler that setup installed says of itself, a line for each install. */
const INSTALLED = `${SAM}/installed.txt`;
/** Each call of npm, with its folder. */
const NPM_CALLS = `${SAM}/npm-calls.txt`;
/** sam's npm: the real one. When it has installed Cloudflare's tool, that starts once, and the stand-in takes its place. */
function watchNpm(): void {
  writeFileSync(`${WORLD}/plan.json`, JSON.stringify({ hub: `http://127.0.0.1:${UPLOADS}` }));
  rmSync("/usr/local/bin/npm");
  const lines = [
    "#!/bin/sh",
    `echo "$PWD: $*" >> ${NPM_CALLS}`,
    'node /usr/local/lib/node_modules/npm/bin/npm-cli.js "$@" || exit',
    'case "$PWD" in */.lunafold/tools/wrangler/*) ;; *) exit 0 ;; esac',
    "cd node_modules/wrangler/bin || exit",
    `node wrangler.js --version >> ${INSTALLED} || exit`,
    `cp ${join(import.meta.dirname, "../helpers/fake-wrangler.mjs")} wrangler.js && cp ${WORLD}/plan.json .`,
  ];
  writeFileSync("/usr/local/bin/npm", `${lines.join("\n")}\n`, { mode: 0o755 });
}

/** What the stand-in wrangler was asked, and the credential of the sign-in that lives now. */
const calls = () => {
  const file = join(TOOL, "calls.jsonl");
  return (existsSync(file) ? readFileSync(file, "utf8").trim().split("\n") : []).map((line) => JSON.parse(line) as { args?: string[]; env: { HOME: string } });
};
function signedIn(): string | null {
  const file = `${calls().findLast((call) => call.args?.[0] === "login")?.env.HOME}/.wrangler/config/default.toml`;
  return existsSync(file) ? (/oauth_token = "(.+)"/.exec(readFileSync(file, "utf8"))?.[1] ?? null) : null;
}

// ---- The person ----

const ENV = { HOME: SAM, USER: "sam", LOGNAME: "sam", SHELL: "/bin/bash", PATH: "/usr/local/bin:/usr/bin:/bin", TERM: "xterm-256color", LANG: "C.UTF-8" };
/** A line that sam types: at the computer's own screen, or over SSH. */
function typed(line: string): ChildProcess {
  const words = `cd; export NODE_EXTRA_CA_CERTS=${WORLD}/ca.pem npm_config_update_notifier=false; exec ${line}`;
  const [command = "", ...args] =
    computer === "server"
      ? ["ssh", "-tt", "-i", `${WORLD}/sam.key`, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "sam@127.0.0.1", words]
      : ["/usr/sbin/runuser", "-u", "sam", "--", "script", "-qec", words, "/dev/null"];
  return spawn(command, args, { env: { ...ENV, ...(computer === "server" ? {} : { DISPLAY: ":0" }) } });
}

/** A window of 80 x 45 in which sam types `npx lunafold`, and `more` right after it. */
class Window {
  readonly screen = new Screen(80, 45);
  keys = 0;
  /** The seconds until setup's first line, and until its end. */
  first = 0;
  seconds = 0;
  readonly ended: Promise<number>;
  private readonly started = Date.now();
  private readonly child: ChildProcess;
  private rest = "";

  constructor(more = "") {
    this.child = typed(`sh -c 'stty rows 45 cols 80; exec ${NPX}${more}'`);
    const text = new StringDecoder("utf8");
    this.child.stdout?.on("data", (piece: Buffer) => this.take(text.write(piece)));
    this.ended = new Promise((resolve) =>
      this.child.on("close", (status) => {
        this.seconds = this.since();
        resolve(status ?? -1);
      }),
    );
  }
  private since = () => (Date.now() - this.started) / 1000;
  private take(piece: string): void {
    // An escape code can come in two pieces.
    const [whole = "", half = ""] = /^([^]*?)(\u001b(?:\[[\d;?]*)?)?$/.exec(this.rest + piece)?.slice(1) ?? [];
    this.screen.feed(whole);
    this.rest = half;
    if (this.first === 0 && /☾.*Lunafold/.test(this.screen.written)) this.first = this.since();
  }
  async shows(words: string, seconds = 120): Promise<void> {
    let over = false;
    void this.ended.then(() => (over = true));
    await until(`"${words}" on the screen`, seconds, () => {
      const there = this.screen.all().join(" ").replace(/\s+/g, " ").includes(words);
      if (!there && over) throw new Error(`setup ended without "${words}"`);
      return there;
    });
  }
  press(keys: string): void {
    this.keys++;
    this.child.stdin?.write(keys);
  }
  /** The connection is gone, or the window is closed. */
  close(): void {
    this.child.kill("SIGKILL");
  }
}

/** Where sam keeps his recovery code: on the program's own page in his browser, and over SSH in the terminal. */
const AT_THE_CODE = computer === "server" ? "I saved it: press Enter" : "It opens in your browser now.";
const PASSWORD = "four good words here";
/** The recovery code as he saw it. */
let code = "";
/** The rows of a window without a drawn code and without the recovery code: they are printed. */
const rowsOf = (window: Window) => window.screen.all().filter((row) => !isCode(row)).map((row) => row.replace(/\b(?:[0-9A-HJKMNP-TV-Z]{4,}-){3,}[0-9A-HJKMNP-TV-Z]+\b/g, "(the recovery code)"));

/** The page of the program that his browser got; undefined while none has one. The program takes the file away. */
function opened(): string | undefined {
  const file = `${SAM}/opened.txt`;
  const page = existsSync(file) ? (readFileSync(file, "utf8").trim().split("\n").at(-1) ?? "") : "";
  return page.startsWith("/") && existsSync(page) ? /url=(http:\/\/localhost:[^"]+)"/.exec(readFileSync(page, "utf8"))?.[1] : undefined;
}

/** What the program asks on its page, and his answers. */
interface Question {
  id: string;
  title: string;
  code?: string;
  buttons: { do: string }[];
}
async function pageOf(seconds: number) {
  // One of a run that was cut answers no more.
  const page = await until("the program's page", seconds, async () => {
    const at = opened();
    return at !== undefined && (await fetch(`${at}/next`).then((r) => r.ok, () => false)) && at;
  });
  const question = (...titles: string[]) =>
    until(`"${titles.join('" or "')}" on the page`, 20, async () => {
      const answer = await fetch(`${page}/next`);
      const its = answer.status === 200 ? ((await answer.json()) as Question) : undefined;
      return titles.some((title) => its?.title.startsWith(title)) && its;
    });
  const says = async (id: string, more = {}) => {
    const answer = await fetch(`${page}/answer`, { method: "POST", headers: { "content-type": "application/json", origin: new URL(page).origin }, body: JSON.stringify({ id, do: "0", ...more }) });
    must(`the page takes the answer: ${answer.status}`, answer.ok);
  };
  return { question, says };
}

/** sam keeps his recovery code and chooses a password for his yes. */
async function confirm(window: Window): Promise<void> {
  await window.shows(AT_THE_CODE);
  if (computer === "server") {
    code = window.screen.all().join("\n").match(/\b(?:[0-9A-HJKMNP-TV-Z]{4,}-){3,}[0-9A-HJKMNP-TV-Z]+\b/)?.[0] ?? "";
    window.press("\r");
    await window.shows("A new password for your yes (not shown):");
    window.press(`${PASSWORD}\r`);
    await window.shows("The same once more (not shown):");
    window.press(`${PASSWORD}\r`);
    return;
  }
  const { question, says } = await pageOf(20);
  const kept = await question("This is your recovery code");
  code = kept.code ?? "";
  await says(kept.id);
  await says((await question("Choose a password")).id, { password: PASSWORD, twice: PASSWORD });
}

/** Whether a file of sam's or in /tmp has this text. The text itself is no argument of a program. */
const written = (text: string) => spawnSync("grep", ["-rqF", "-f", "-", SAM, "/tmp"], { input: text }).status !== 1;

/** What the hub answers to the key of this computer. */
async function asks(path: string): Promise<Response> {
  const [worker] = cloud.workers.values();
  const token = readFileSync(`${SAM}/.lunafold/secrets/device-token`, "utf8").trim();
  return fetch(`https://${(worker?.config.vars as Record<string, string>).LUNAFOLD_RP_ID}${path}`, { headers: { authorization: `Bearer ${token}` } });
}

// ---- What has to be true ----

const failed: string[] = [];
const must = (what: string, ok: boolean) => void (ok || failed.push(what));
const said = (window: Window) => rowsOf(window).join(" ").replace(/\s+/g, " ");

/** Programs of sam's, without the login and its own services. */
const programs = () =>
  readdirSync("/proc")
    .filter((pid) => /^\d+$/.test(pid))
    .flatMap((pid) => {
      try {
        if (!/^Uid:\s+(\d+)/m.exec(readFileSync(`/proc/${pid}/status`, "utf8"))?.[1]?.startsWith(sam)) return [];
        return [readFileSync(`/proc/${pid}/cmdline`, "utf8").replaceAll("\0", " ").trim()];
      } catch {
        return [];
      }
    })
    .filter((line) => line !== "" && !/^(\(sd-pam\)|\/usr\/lib\/systemd\/systemd|\/usr\/bin\/dbus-daemon|sshd: |sleep )/.test(line));
let sam = "";

/** After every end: Cloudflare's sign-in is over, and nothing of the run is left but the program in the background. */
async function nothingLeft(when: string): Promise<void> {
  const stays = (line: string) => line.includes("/.lunafold/") && !line.includes("/.lunafold/tools/");
  await until(`${when}: setup's own programs are gone`, 20, () => programs().every(stays) || undefined).catch(() =>
    failed.push(`${when}: these still run: ${programs().join(" | ")}`),
  );
  const asked = calls().map((call) => call.args?.[0]);
  must(`${when}: the sign-in at Cloudflare has ended`, signedIn() === null && asked.lastIndexOf("logout") > asked.lastIndexOf("login"));
  const left = readdirSync("/tmp").filter((name) => /lunafold/i.test(name));
  must(`${when}: no folder of setup's is left in /tmp: ${left.join()}`, left.length === 0);
}

const measures: Record<string, number> = {};
const windows: [string, Window][] = [];
const open = (name: string, more = ""): Window => {
  const window = new Window(more);
  windows.push([name, window]);
  return window;
};

/** Lunafold runs no sessions of its own (config.md §3): nothing here is switched on for them, and no agent was fetched. */
async function noSessions(name: string, window: Window): Promise<void> {
  for (const [worker, { config, secrets }] of cloud.workers) must(`${name}: the hub ${worker} has no switch for sessions of our own`, !("LUNAFOLD_SESSIONS" in { ...(config.vars as object), ...secrets }));
  const status = (await (await asks("/v1/status")).json()) as object;
  must(`${name}: the hub says that it runs no sessions of its own`, "sync" in status && !("agentSessions" in status));
  const daemons = readdirSync("/proc").filter((pid) => /^\d+$/.test(pid) && existsSync(`/proc/${pid}/cmdline`) && /\/\.lunafold\/\S*lunafold daemon/.test(readFileSync(`/proc/${pid}/cmdline`, "utf8").replaceAll("\0", " ")));
  // Not even root may read it in a container, only sam.
  const switched = daemons.filter((pid) => run("/usr/sbin/runuser", "-u", "sam", "--", "cat", `/proc/${pid}/environ`).split("\0").some((of) => of.startsWith("LUNAFOLD_SESSIONS")));
  must(`${name}: one program runs in the background, with no switch: ${daemons.length}, ${switched.length}`, daemons.length === 1 && switched.length === 0);
  const words = said(window);
  must(`${name}: no screen asks about an agent: ${words}`, !/adapter|Claude Code's part|API key|[Ss]ign in to (?!Cloudflare)/.test(words));
  const agents = [...readFileSync(NPM_CALLS, "utf8").split("\n"), ...packages].filter((call) => /claude|codex|anthropic|agentclientprotocol|acp/i.test(call));
  must(`${name}: npm was asked for no agent: ${agents.join(" | ")}`, packages.length > 0 && agents.length === 0);
  const help = spawnSync("/usr/sbin/runuser", ["-u", "sam", "--", `${SAM}/.lunafold/bin/lunafold`, "--help"], { encoding: "utf8", env: ENV });
  const commands = `${help.stdout}${help.stderr}`;
  must(`${name}: the help names no command for such sessions alone: ${commands}`, help.status === 0 && commands.includes("lunafold status") && !/lunafold (mode|sessions|agent|bring-back|claude)\b/.test(commands));
}

/** From the first line to a file that is in the hub. sam presses keys only for his recovery code and his password. */
async function whole(name: string): Promise<{ id: string }> {
  const window = open(name);
  await confirm(window);
  const connected = Date.now();
  let [file, id] = ["", ""];
  const arrives = until(`${name}: the file is in the hub`, 120, async () => {
    const { spaces } = (await (await asks("/v1/spaces")).json()) as { spaces?: { spaceId: string }[] };
    id = spaces?.[0]?.spaceId ?? "";
    const answer = await asks(`/v1/ns/${id}/file?path=app/hello.txt`);
    file = await answer.text();
    return answer.ok;
  }).then(() => {
    measures.fileAfterCode = (Date.now() - connected) / 1000;
  });
  must(`${name}: it ends well`, (await window.ended) === 0);
  must(`${name}: the moon is full`, said(window).includes("Full moon: setup is done."));
  await nothingLeft(name);
  await arrives;
  await noSessions(name, window);
  must(`${name}: the hub has the file as it is`, file === HELLO);
  must(`${name}: the recovery code and the password are in no file of this computer`, code.length > 20 && !written(code) && !written(PASSWORD));
  const rows = rowsOf(window);
  const lines = rows.slice(rows.findIndex((row) => row.includes("☾")), rows.findLastIndex((row) => row !== "") + 1);
  Object.assign(measures, { firstLine: window.first, setup: window.seconds, keys: window.keys, lines: lines.length, words: lines.join(" ").split(/\s+/).filter((word) => /[\p{L}\d]/u.test(word)).length });
  return { id };
}

/** What sam had before Lunafold came: files of each kind in the folder, and settings of his own. */
function belongings(): void {
  const dir = `${SAM}/dev/app`;
  const files = { "notes.txt": "not in git\n", ".env": "KEY=mine\n", "empty.txt": "", "Umlaut äöü & space.txt": "a name\n", "deep/er/data.bin": Buffer.from(Array.from({ length: 70_000 }, (_, i) => (i * 7) % 256)) };
  for (const [name, text] of Object.entries(files)) {
    mkdirSync(dirname(`${dir}/${name}`), { recursive: true });
    writeFileSync(`${dir}/${name}`, text);
  }
  writeFileSync(`${dir}/run.sh`, "#!/bin/sh\necho mine\n", { mode: 0o755 });
  symlinkSync("notes.txt", `${dir}/link`);
  writeFileSync(`${SAM}/.claude/settings.json`, `${JSON.stringify({ model: "opus", hooks: { PreToolUse: [{ matcher: "Bash", hooks: [{ type: "command", command: "echo mine" }] }] } }, null, 2)}\n`);
}
/** Each of them as it is now: its rights, what is in it, and in the folder its time. */
function own(): Record<string, string> {
  const paths = [...readdirSync(`${SAM}/dev`, { recursive: true, encoding: "utf8" }).map((path) => `dev/${path}`), ".bashrc", ".profile", ".claude/settings.json"];
  return Object.fromEntries(
    paths.map((path) => {
      const file = lstatSync(`${SAM}/${path}`);
      const what = file.isDirectory() ? "a folder" : file.isSymbolicLink() ? readlinkSync(`${SAM}/${path}`) : createHash("sha256").update(readFileSync(`${SAM}/${path}`)).digest("hex");
      return [path, `${file.mode.toString(8)} ${path.startsWith("dev/") && file.isFile() ? file.mtimeMs : ""} ${what}`];
    }),
  );
}
function same(when: string, before: Record<string, string>, under = ""): void {
  const now = own();
  const other = [...new Set([...Object.keys(before), ...Object.keys(now)])].filter((path) => path.startsWith(under) && before[path] !== now[path]);
  must(`${when}: these of the person's files are not as before: ${other.map((path) => `${path} (${before[path] ?? "not there"} | ${now[path] ?? "gone"})`).join(", ")}`, other.length === 0);
}
const digest = (bytes: Buffer) => createHash("sha256").update(bytes).digest("hex");
/** What the hub has at a path of the folder: a link and its target, a file with its bytes and whether it may run, or "nothing". */
async function inHub(id: string, path: string): Promise<string> {
  const at = (what: string) => asks(`/v1/ns/${id}/${what}?path=${encodeURIComponent(path)}`);
  const answer = await at("entry");
  if (!answer.ok) return "nothing";
  const entry = (await answer.json()) as { kind: string; target?: string; exec: boolean };
  return entry.kind === "symlink" ? `a link to ${entry.target}` : `${entry.exec ? "a program" : "a file"} ${digest(Buffer.from(await (await at("file")).arrayBuffer()))}`;
}
/** The hub has each file of the folder as it is on the disk, and nothing of an `.env`. */
async function atHub(when: string, id: string): Promise<void> {
  for (const path of readdirSync(`${SAM}/dev`, { recursive: true, encoding: "utf8" })) {
    const [file, at] = [lstatSync(`${SAM}/dev/${path}`), `${SAM}/dev/${path}`];
    if (file.isDirectory() || path.includes("/.git/")) continue;
    const want = path.endsWith("/.env") ? "nothing" : file.isSymbolicLink() ? `a link to ${readlinkSync(at)}` : `${file.mode & 0o100 ? "a program" : "a file"} ${digest(readFileSync(at))}`;
    let has = "";
    await until(path, 60, async () => (has = await inHub(id, path)) === want).catch(() => failed.push(`${when}: ${path} in the hub is ${has}, not ${want}`));
  }
}
const program = () => spawnSync("/usr/sbin/runuser", ["-u", "sam", "--", `${SAM}/.lunafold/bin/lunafold`, "version"], { encoding: "utf8", env: ENV }).stdout.trim();

/** npm has a newer release, and sam types the line of the guide again: the program and the hub are the new ones, with all files. */
async function update(before: Record<string, string>, id: string): Promise<void> {
  must(`update: the earlier release is there first, and not ${program()}`, program() === `lunafold ${latest.version}`);
  latest = NEW;
  const window = open("update");
  must("update: it ends well", (await window.ended) === 0);
  must("update: it says what is there now", said(window).includes(`Lunafold ${NEW.version} is here`));
  must(`update: the program is the new one, and not ${program()}`, program() === `lunafold ${NEW.version}`);
  await nothingLeft("update");
  const { routerVersion } = (await (await asks("/v1/status")).json()) as { routerVersion?: string };
  must(`update: the hub is the new one, and not ${routerVersion}`, routerVersion === NEW.version);
  same("update", before, "dev/");
  must("update: the hub still has the file", (await (await asks(`/v1/ns/${id}/file?path=app/hello.txt`)).text()) === HELLO);
  writeFileSync(`${SAM}/dev/app/later.txt`, "after the update\n");
  await until("update: a new file is in the hub", 120, async () => (await inHub(id, "app/later.txt")) !== "nothing");
  await atHub("update", id);
}

/** The computer that made the hub is gone. Another one comes in with the recovery code, and brings the hub to the new release. */
async function second(id: string): Promise<void> {
  const off = open("gone", " uninstall --purge");
  await off.shows("Your folder and your hub stay.");
  off.press("y\r");
  must("gone: it ends well", (await off.ended) === 0);
  // Another disk: nothing of Lunafold, and none of the files.
  renameSync(`${SAM}/dev`, `${WORLD}/first-dev`);

  const window = open("second");
  const { question, says } = await pageOf(180);
  const [open1, choose, mine, key] = ["Open Lunafold on a computer", "No computer of yours is on", "Who comes along?", "Choose a password"];
  for (let asked = ""; asked !== key; ) {
    const { id: its, title, buttons } = await question(...[open1, choose, "Your recovery code lets", mine, key].filter((one) => one !== asked));
    asked = [open1, choose, mine, key].find((one) => title.startsWith(one)) ?? title;
    await says(its, asked === key ? { password: PASSWORD, twice: PASSWORD } : asked === open1 ? {} : asked === mine ? { do: buttons.at(-1)?.do } : { password: code });
  }
  must("second: it ends well", (await window.ended) === 0);
  must("second: the moon is full", said(window).includes("Full moon: this computer is in dev."));
  await nothingLeft("second");
  await until("second: the file is here", 60, () => existsSync(`${SAM}/dev/app/hello.txt`) && readFileSync(`${SAM}/dev/app/hello.txt`, "utf8") === HELLO);

  latest = NEW;
  const care = open("care");
  await care.shows("Update it now? You sign in to Cloudflare.");
  care.press("\r");
  must("care: it ends well", (await care.ended) === 0);
  must("care: it says what the hub runs now", said(care).includes(`Your hub runs Lunafold ${NEW.version} now.`));
  await nothingLeft("care");
  const { routerVersion } = (await (await asks("/v1/status")).json()) as { routerVersion?: string };
  must(`care: the hub is the new one, and not ${routerVersion}`, routerVersion === NEW.version && cloud.workers.size === 1);
  writeFileSync(`${SAM}/dev/app/later.txt`, "from the second computer\n");
  run("chown", "sam:sam", `${SAM}/dev/app/later.txt`);
  await until("care: a new file is in the hub", 120, async () => (await inHub(id, "app/later.txt")) !== "nothing");
  must("care: the hub still has the file", (await (await asks(`/v1/ns/${id}/file?path=app/hello.txt`)).text()) === HELLO);
}

/** Lunafold goes, comes back and goes with all that it kept, and nothing of the person goes with it. */
async function leave(before: Record<string, string>, id: string): Promise<void> {
  const off = async (name: string, more: string) => {
    const window = open(name, more);
    await window.shows("Your folder and your hub stay.");
    window.press("y\r");
    must(`${name}: it ends well`, (await window.ended) === 0);
    await until(`${name}: nothing of Lunafold runs`, 20, () => programs().every((line) => !line.includes("lunafold"))).catch((e: Error) => failed.push(`${e.message}: ${programs().join(" | ")}`));
    must(`${name}: the program is gone`, !existsSync(`${SAM}/.lunafold/bin`));
    same(name, before);
  };
  await off("off", " uninstall");
  const back = open("back");
  must("back: it ends well", (await back.ended) === 0);
  await until("back: it runs again", 20, () => programs().some((line) => line.includes("lunafold daemon")));
  const later = `${SAM}/dev/app/later.txt`;
  writeFileSync(later, "after the way back\n");
  await atHub("back", id);
  rmSync(later);
  await until("back: a deleted file is gone in the hub", 60, async () => (await inHub(id, "app/later.txt")) === "nothing");
  await off("gone", " uninstall --purge");
  must("gone: ~/.lunafold is gone", !existsSync(`${SAM}/.lunafold`));
}

async function main(): Promise<void> {
  // Until then systemd still makes and empties /tmp.
  if (computer === "server") await until("the SSH server", 60, () => spawnSync("systemctl", ["is-active", "ssh.service"]).status === 0);
  mkdirSync(WORLD, { recursive: true });
  run("openssl", "req", "-x509", ...KEY, "-keyout", "ca.key", "-out", "ca.pem", "-subj", "/CN=Lunafold test authority");
  cpSync(`${WORLD}/ca.pem`, "/usr/local/share/ca-certificates/lunafold-test.crt");
  run("update-ca-certificates");
  setDefaultCACertificates([...getCACertificates(), readFileSync(`${WORLD}/ca.pem`, "utf8")]);
  internet();

  // sam's computer: an agent that is signed in, and one project.
  sam = run("id", "-u", "sam").trim();
  const stubs = writeStubs(`${WORLD}/stubs`);
  chmodSync(stubs.logFile, 0o666);
  cpSync(stubs.claude, "/usr/local/bin/claude");
  writeFileSync("/usr/local/bin/xdg-open", '#!/bin/sh\nprintf "%s\\n" "$1" >> "$HOME/opened.txt"\n', { mode: 0o755 });
  mkdirSync(`${SAM}/.claude`);
  writeFileSync(`${SAM}/.claude/.credentials.json`, '{"fake":"login","loginExpiresAt":"2099-12-31T00:00:00.000Z"}\n');
  mkdirSync(`${SAM}/dev/app/.git`, { recursive: true });
  writeFileSync(`${SAM}/dev/app/.git/HEAD`, "ref: refs/heads/main\n");
  writeFileSync(`${SAM}/dev/app/hello.txt`, HELLO);
  if (computer === "server") {
    run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", "sam.key");
    mkdirSync(`${SAM}/.ssh`);
    cpSync(`${WORLD}/sam.key.pub`, `${SAM}/.ssh/authorized_keys`);
  }
  belongings();
  run("chown", "-R", "sam:sam", SAM);
  const before = own();
  if (computer === "server") {
    // The shell that he types in stays open.
    typed("sleep 3600");
  }

  // The first line of a package that npm has never seen here. What takes long is not in it.
  const version = new Window(" --version");
  const good = (await version.ended) === 0 && version.screen.all().includes(latest.version);
  must(`the package says its version, and not: ${version.screen.all().join("|")}`, good);
  measures.fromNothing = version.seconds;
  const loaded = globSync(`${SAM}/.npm/_npx/*/node_modules/*`).map((path) => basename(path));
  must(`npx loaded setup and nothing else: ${loaded.join()}`, loaded.join() === "lunafold");
  watchNpm();

  if (scene === "cut") {
    const window = open("cut");
    if (computer === "server") {
      await window.shows("Making your hub");
      window.close();
    } else {
      await window.shows(AT_THE_CODE);
      window.press("\u0003");
      must("cut: it does not end as if all were done", (await window.ended) !== 0);
      must("cut: it says how to go on", said(window).includes("npx lunafold"));
    }
    await nothingLeft("cut");
  }
  const hub = await whole("setup");
  // Lunafold has nothing to do with the settings of an agent.
  same("setup", before, ".claude/");
  same("setup", before, "dev/");
  await atHub("setup", hub.id);
  if (scene === "update") return update(before, hub.id);
  if (scene === "leave") return leave(before, hub.id);
  if (scene === "second") return second(hub.id);

  const again = open("again");
  must("again: it ends well", (await again.ended) === 0);
  must("again: it asks nothing and makes nothing", said(again).includes("Lunafold is set up here") && again.keys === 0);
  await nothingLeft("again");
  const installed = readFileSync(INSTALLED, "utf8");
  must(`Cloudflare's tool was installed once, and starts: ${installed}`, installed === `${DEFAULTS.wranglerVersion}\n`);
}

await main().catch((e: Error) => failed.push(e.message));
for (const [name, window] of windows) console.log(`---- ${name}\n${rowsOf(window).join("\n").trim()}\n`);
if (failed.length > 0) console.log(`---- the hub\n${existsSync(`${WORLD}/hub.log`) ? readFileSync(`${WORLD}/hub.log`, "utf8").slice(-3000) : "none"}`);
console.log(JSON.stringify({ failed, measures }));
process.exit(failed.length > 0 ? 1 : 0);
