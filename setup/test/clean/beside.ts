// Only for a machine of GitHub's. One Mac, two users: A has the real 0.1.3, B tries this version. Made from inside.ts and systems.ts.
import { type ChildProcess, execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { resolve4 } from "node:dns/promises";
import { appendFileSync, cpSync, createReadStream, existsSync, globSync, lstatSync, mkdirSync, openSync, readdirSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { cp } from "node:fs/promises";
import { createServer as createHttpServer, type IncomingMessage, type ServerResponse } from "node:http";
import { createServer as createHttpsServer, request } from "node:https";
import { basename, dirname, join, resolve } from "node:path";
import { StringDecoder } from "node:string_decoder";
import { setTimeout as sleep } from "node:timers/promises";
import { getCACertificates, setDefaultCACertificates } from "node:tls";
import { Phone } from "../../../e2e/src/phone.ts";
import { writeStubs } from "../../../e2e/src/stubs.ts";
import { ApiError } from "../../src/errors.ts";
import { CF } from "../../src/io/cloudflare-api.ts";
import { cfError, FakeCloudflare } from "../helpers/fake-cloud.ts";
import { isCode } from "../helpers/scan.ts";
import { Screen } from "../terminal/screen.ts";

if (process.argv[2] === "check") process.exit(0);
/** In the clean container of run.mjs: no 0.1.3 computer there, only its real hub with a file in it. */
const LINUX = process.platform === "linux";
if (LINUX ? !existsSync("/opt/hub") : process.env.GITHUB_ACTIONS !== "true" || process.platform !== "darwin") throw new Error("only on a machine of GitHub's");
const [OLD = "", NEW_DIR = "", WINDOW = "no"] = process.argv.slice(2);
const WINDOWED = WINDOW === "window";
const WORLD = LINUX ? "/world" : "/opt/lf-world";
const NODE = LINUX ? "/usr/local" : `${WORLD}/node`;
const INTERNET = "127.0.0.2";
const UPLOADS = 8788;
const NPM = "registry.npmjs.org";
const [ACME, SECOND] = ["a".repeat(32), "b".repeat(32)];
const LABEL = "com.github.hazemdawahi.lunafold";
const PASSWORD = "four good words here";
const sha = (b: Buffer | string) => createHash("sha256").update(b).digest("hex").slice(0, 16);
const run = (command: string, ...args: string[]) => execFileSync(command, args, { cwd: WORLD, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], maxBuffer: 1 << 26 });
async function until<T>(what: string, seconds: number, ask: () => T | undefined | false | Promise<T | undefined | false>): Promise<T> {
  for (const end = Date.now() + seconds * 1000; Date.now() < end; await sleep(100)) {
    const answer = await ask();
    if (answer !== undefined && answer !== false) return answer;
  }
  throw new Error(`${what}: not within ${seconds} s`);
}
const results: string[] = [];
const must = (what: string, ok: boolean) => {
  results.push(`${ok ? "ok  " : "BAD "} ${what}`);
  console.log(results.at(-1));
};
const say = (title: string, text = "") => console.log(`\n==== ${title}\n${text}`);

// ---- the people ----
interface Person { name: string; user: string; uid: string; home: string; tmp: string; node?: string }
const env = (p: Person): Record<string, string> => ({
  HOME: p.home, USER: p.user, LOGNAME: p.user, TERM: "xterm-256color", SHELL: "/bin/zsh", LANG: "en_US.UTF-8", TMPDIR: p.tmp, ...(LINUX && { DISPLAY: ":0", SHELL: "/bin/bash", LANG: "C.UTF-8" }),
  PATH: `${p.node ?? NODE}/bin:/usr/bin:/bin:/usr/sbin:/sbin`,
});
const as = (p: Person, ...argv: string[]): [string, ...string[]] => [...((LINUX ? ["/usr/sbin/runuser", "-u", p.user, "--"] : ["/bin/launchctl", "asuser", p.uid, "/usr/bin/sudo", "-u", p.user]) as [string, ...string[]]), "/usr/bin/env", "-i", ...Object.entries(env(p)).map(([n, v]) => `${n}=${v}`), ...argv];
function by(p: Person, ...argv: string[]) {
  const [command, ...args] = as(p, ...argv);
  const { status, stdout, stderr } = spawnSync(command, args, { cwd: "/", encoding: "utf8", timeout: 120_000 });
  return { status, stdout: stdout ?? "", said: `${stdout}${stderr}` };
}
const person = (name: string, user: string, home: string): Person => {
  const uid = run("id", "-u", user).trim();
  const p = { name, user, uid, home, tmp: "/tmp" };
  return { ...p, tmp: by(p, "/usr/bin/getconf", "DARWIN_USER_TEMP_DIR").stdout.trim() };
};
const person0 = (name: string, user: string, home: string): Person => ({ name, user, uid: run("id", "-u", user).trim(), home, tmp: "/tmp" });
function moveIn(p: Person, keychain = true): void {
  mkdirSync(p.home, { recursive: true });
  for (const [name, text] of [[".zshrc", "alias ll='ls -l'\n"], [".zprofile", "export EDITOR=nano\n"]] as const) writeFileSync(`${p.home}/${name}`, text);
  for (const name of ["Keychains", "Preferences", "LaunchAgents"]) mkdirSync(`${p.home}/Library/${name}`, { recursive: true });
  // Only what was made here: macOS keeps some folders of a used home from everybody.
  run("/usr/sbin/chown", `${p.user}:staff`, p.home, ...[".zshrc", ".zprofile", "Library", "Library/Keychains", "Library/Preferences", "Library/LaunchAgents"].map((f) => `${p.home}/${f}`));
  run("/bin/chmod", "750", p.home);
  const db = `${p.home}/Library/Keychains/login.keychain-db`;
  // He has one from his first login, which Terminal in his window finds open.
  if (keychain && existsSync(db)) console.log(`unlock ${p.user}: ${by(p, "/usr/bin/security", "unlock-keychain", "-p", "Four-words-9", db).said.trim() || "open"}`);
  if (!keychain || existsSync(db)) return;
  for (const args of [["create-keychain", "-p", "", db], ["list-keychains", "-d", "user", "-s", db], ["default-keychain", "-d", "user", "-s", db], ["set-keychain-settings", db]]) {
    const { status, said } = by(p, "/usr/bin/security", ...args);
    if (status !== 0) throw new Error(`security ${args[0]}: ${said}`);
  }
}
function key(p: Person): string | null {
  const file = `${p.home}/.lunafold/secrets/device-token`;
  if (LINUX) return existsSync(file) ? readFileSync(file, "utf8").trim() : null;
  const { status, stdout } = by(p, "/usr/bin/security", "find-generic-password", "-s", "lunafold", "-a", "device-token", "-w");
  const [, form, text = ""] = /^(?:go-keyring-(base64|encoded):)?(.*)$/m.exec(stdout) ?? [];
  return status !== 0 ? null : form === undefined ? text : Buffer.from(text, form === "base64" ? "base64" : "hex").toString();
}
const rowsOfPrograms = () => (LINUX
  ? readdirSync("/proc").filter((pid) => /^\d+$/.test(pid)).flatMap((pid) => {
      try { return [`${pid} ${lstatSync(`/proc/${pid}`).uid} ${readFileSync(`/proc/${pid}/cmdline`, "utf8").replaceAll("\0", " ").trim()}`]; } catch { return []; }
    }).join("\n")
  : run("/bin/ps", "-axww", "-o", "pid=,uid=,command="));
const daemons = (p: Person) =>
  rowsOfPrograms().split("\n").flatMap((row) => {
    const [, pid = "", uid, line = ""] = /^\s*(\d+)\s+(\d+)\s+(.*)$/.exec(row) ?? [];
    return uid === p.uid && line.includes(`${p.home}/.lunafold/`) && /lunafold daemon/.test(line) ? [Number(pid)] : [];
  });
const ours = () => rowsOfPrograms().split("\n").filter((row) => /\/\.lunafold\//.test(row)).map((row) => row.trim().slice(0, 150)).join("\n");
const loaded = (p: Person) => (LINUX ? [] : ["gui", "user"].filter((domain) => by(p, "/bin/launchctl", "print", `${domain}/${p.uid}/${LABEL}`).status === 0));

// ---- Cloudflare, GitHub, npm ----
const KEY = ["-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "2"];
const certificate = (name: string, ...hosts: string[]) =>
  run("openssl", "req", "-x509", "-CA", "ca.pem", "-CAkey", "ca.key", ...KEY, "-keyout", `${name}.key`, "-out", `${name}.pem`, "-subj", `/CN=${name}`, "-addext", `subjectAltName=${hosts.map((h) => `DNS:${h}`).join()}`, "-addext", "extendedKeyUsage=serverAuth");
const cloud = new FakeCloudflare(undefined as never, Date.now);
cloud.elsewhere.set(SECOND, new Map());
/** What opens the hub of 0.1.3 on Linux, and its folder there. */
let oldKey = "";
const workersOf = (account: string) => cloud.elsewhere.get(account) ?? cloud.workers;
/** What was asked of Cloudflare in this scene. */
let asked: string[] = [];
async function cloudflare(method: string, path: string, token: string, body: Record<string, unknown>): Promise<unknown> {
  asked.push(`${method} ${path.replace("/client/v4", "").replace(ACME, "<Acme>").replace(SECOND, "<Second>")}`);
  cloud.live = new Set([token]);
  const api = cloud.api(token);
  const [, account = "", product, kind, name = "", ...rest] = path.split("/").slice(3).map(decodeURIComponent);
  const no = (status: number, code: string): never => { throw cfError(status, code, "not here"); };
  switch ([method, product, kind, ...rest].join(" ").trim()) {
    case "GET": return {};
    case "GET workers workers": case "GET workers scripts": return (await api.listWorkers(account)).map((w) => ({ id: w.name, name: w.name, created_on: new Date(w.createdAt ?? 0).toISOString() }));
    case "GET workers scripts settings": {
      const { vars, bindings } = (await api.workerSettings(account, name)) ?? no(404, CF.notFound);
      return { bindings: [...Object.entries(vars).map(([of, text]) => ({ name: of, type: "plain_text", text })), ...bindings.map(({ bucket, ...b }) => ({ ...b, bucket_name: bucket }))] };
    }
    case "GET workers subdomain": return { subdomain: (await api.getWorkersSubdomain(account)) ?? no(404, CF.notFound) };
    case "GET workers services": return (await api.workerExists(account, name)) ? {} : no(404, CF.notFound);
    case "POST r2 buckets": return (await api.createBucket(account, String(body.name))) === "created" ? {} : no(409, CF.bucketConflict);
    case "GET r2 buckets": return (await api.getBucket(account, name)) ?? no(404, "10006");
    case "GET r2 buckets domains managed": return api.getManagedDomain(account, name);
    case "PUT r2 buckets domains managed": return api.setManagedDomain(account, name, body.enabled === true);
    case "GET r2 buckets domains custom": return { domains: [] };
    default: console.log(`Cloudflare has no answer for: ${method} ${path}`); return no(404, "7003");
  }
}
const read = async (req: IncomingMessage) => JSON.parse(Buffer.concat(await req.toArray()).toString() || "{}") as Record<string, unknown>;
const packageIn = (dir: string) => {
  const tgz = globSync(`${dir}/lunafold-*.tgz`)[0] ?? "";
  return { dir, tgz, version: basename(tgz, ".tgz").replace("lunafold-", "") };
};
const [old, fresh] = [packageIn(OLD), packageIn(NEW_DIR)];
async function registry(req: IncomingMessage, res: ServerResponse): Promise<void> {
  const its = [old, fresh].find(({ tgz }) => req.url === `/lunafold/-/${basename(tgz)}`);
  if (its) return void createReadStream(its.tgz).pipe(res);
  if (req.url === "/lunafold") {
    const versions = Object.fromEntries([old, fresh].map(({ tgz, version }) => {
      const manifest = JSON.parse(run("tar", "-xOzf", tgz, "package/package.json")) as object;
      const _hasShrinkwrap = run("tar", "-tzf", tgz).includes("package/npm-shrinkwrap.json");
      return [version, { ...manifest, _hasShrinkwrap, dist: { tarball: `https://${NPM}/lunafold/-/${basename(tgz)}`, integrity: `sha512-${createHash("sha512").update(readFileSync(tgz)).digest("base64")}` } }];
    }));
    return void res.end(JSON.stringify({ name: "lunafold", "dist-tags": { latest: fresh.version }, versions }));
  }
  const [host] = await resolve4(NPM);
  const real = request({ host, servername: NPM, method: req.method, path: req.url, headers: req.headers }, (answer) => void answer.pipe(res.writeHead(answer.statusCode ?? 502, answer.headers)));
  real.on("error", () => res.destroy());
  req.pipe(real);
}
function internet(): void {
  certificate("internet", "api.cloudflare.com", "github.com", NPM);
  appendFileSync("/etc/hosts", `${INTERNET} api.cloudflare.com github.com ${NPM}\n`);
  createHttpsServer({ key: readFileSync(`${WORLD}/internet.key`), cert: readFileSync(`${WORLD}/internet.pem`) }, async (req, res) => {
    const { host, pathname } = new URL(req.url ?? "/", `https://${req.headers.host}`);
    if (host === NPM) return registry(req, res);
    if (host === "github.com") {
      const of = [old, fresh].find(({ version }) => pathname.startsWith(`/hazemdawahi/lunafold/releases/download/v${version}/`));
      const file = join(of?.dir ?? "/none", basename(pathname));
      if (!existsSync(file)) return void res.writeHead(404).end();
      res.writeHead(200, { "content-length": statSync(file).size });
      return void createReadStream(file).pipe(res);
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
  createHttpServer(async (req, res) => void res.end(JSON.stringify(await upload((await read(req)) as unknown as Upload)))).listen(UPLOADS, "127.0.0.1");
}

// ---- the hubs: each under `wrangler dev` at an address of its own ----
interface Upload { config?: string; name?: string; secrets: Record<string, string | null> }
interface Hub { name: string; account: string; host: string; ip: string; dir: string; child?: ChildProcess; config: Record<string, any>; secrets: Record<string, string>; uploads: string[] }
const hubs = new Map<string, Hub>();
const WRANGLER = LINUX ? "/opt/hub/node_modules/wrangler/bin/wrangler.js" : resolve(import.meta.dirname, "../../../router/node_modules/wrangler/bin/wrangler.js");
async function endHub(hub: Hub): Promise<void> {
  if (hub.child?.pid === undefined || hub.child.exitCode !== null) return;
  const gone = new Promise((done) => hub.child?.once("exit", done));
  const group = -hub.child.pid;
  process.kill(group, "SIGTERM");
  const forced = setTimeout(() => process.kill(group, "SIGKILL"), 5000);
  await gone;
  clearTimeout(forced);
}
async function upload({ config: path, name = "", secrets }: Upload): Promise<string[]> {
  const given = path === undefined ? undefined : JSON.parse(readFileSync(path, "utf8"));
  const id: string = given?.name ?? name;
  let hub = hubs.get(id);
  if (hub === undefined) {
    const ip = `127.0.0.${hubs.size + 3}`;
    if (!LINUX) run("/sbin/ifconfig", "lo0", "alias", ip, "up");
    hub = { name: id, account: given.account_id, host: given.vars.LUNAFOLD_RP_ID, ip, dir: `${WORLD}/hub-${id}`, config: given, secrets: {}, uploads: [] };
    hubs.set(id, hub);
    certificate(id, hub.host);
    appendFileSync("/etc/hosts", `${ip} ${hub.host}\n`);
  }
  hub.uploads.push(path === undefined ? `secrets ${Object.keys(secrets).join()}` : "code");
  if (path !== undefined) {
    hub.config = given;
    rmSync(hub.dir, { recursive: true, force: true });
    await cp(dirname(path), hub.dir, { recursive: true });
  }
  hub.secrets = Object.fromEntries(Object.entries({ ...hub.secrets, ...secrets }).filter((e): e is [string, string] => e[1] !== null));
  writeFileSync(`${hub.dir}/.dev.vars`, Object.entries(hub.secrets).map(([of, value]) => `${of}=${value}\n`).join(""), { mode: 0o600 });
  writeFileSync(`${hub.dir}/wrangler.json`, JSON.stringify({ ...hub.config, secrets: { required: Object.keys(hub.secrets) } }));
  const its = workersOf(hub.account).get(id);
  workersOf(hub.account).set(id, { config: hub.config, secrets: hub.secrets, deploys: (its?.deploys ?? 0) + 1, createdAt: its?.createdAt ?? Date.now() });
  await endHub(hub);
  const log = openSync(`${WORLD}/${id}.log`, "a");
  const at = ["--ip", hub.ip, "--port", "443", "--local-protocol", "https", "--https-key-path", `${WORLD}/${id}.key`, "--https-cert-path", `${WORLD}/${id}.pem`, "--inspector-port", String(9300 + [...hubs.keys()].indexOf(id))];
  hub.child = spawn(process.execPath, [WRANGLER, "dev", "--config", `${hub.dir}/wrangler.json`, ...at, "--persist-to", `${WORLD}/state-${id}`, "--show-interactive-dev-session=false"], {
    cwd: hub.dir, detached: true, stdio: ["ignore", log, log],
    env: { PATH: process.env.PATH, HOME: WORLD, WRANGLER_REGISTRY_PATH: `${WORLD}/registry-${id}`, WRANGLER_SEND_METRICS: "false", CLOUDFLARE_CF_FETCH_ENABLED: "false", NO_COLOR: "1" },
  });
  const { host } = hub;
  await until(`the hub ${id} answers`, 90, () => fetch(`https://${host}/v1/health`).then((r) => r.ok, () => false));
  return [`https://${host}`];
}
const standIn = () => readFileSync(join(import.meta.dirname, "../helpers/fake-wrangler.mjs"), "utf8").replaceAll('accounts: [{ id: "a".repeat(32), name: "Acme" }]', "accounts: plan.accounts");
const accounts = (p: Person, ...list: { id: string; name: string }[]) => writeFileSync(`${WORLD}/plan-${basename(p.home)}.json`, JSON.stringify({ hub: `http://127.0.0.1:${UPLOADS}`, accounts: list }));
/** npm is the real one. When it has installed Cloudflare's tool for this version, the stand-in takes its place. */
function watchNpm(node: string): void {
  const NPM_BIN = `${node}/lib/node_modules/npm/bin`;
  writeFileSync(`${WORLD}/wrangler.js`, standIn());
  renameSync(`${NPM_BIN}/npm-cli.js`, `${NPM_BIN}/npm-cli-own.js`);
  writeFileSync(`${NPM_BIN}/npm-cli.js`, [
    "#!/usr/bin/env node", 'const { spawnSync } = require("node:child_process");', 'const { copyFileSync } = require("node:fs");',
    'const { status } = spawnSync(process.execPath, [__dirname + "/npm-cli-own.js", ...process.argv.slice(2)], { stdio: "inherit" });', "if (status !== 0) process.exit(status ?? 1);",
    "const its = /^\\/(?:Users|home)\\/([^/]+)\\/\\.lunafold\\/tools\\/wrangler\\//.exec(process.cwd()); if (!its) process.exit(0);",
    `copyFileSync("${WORLD}/wrangler.js", "node_modules/wrangler/bin/wrangler.js"); copyFileSync("${WORLD}/plan-" + its[1] + ".json", "node_modules/wrangler/bin/plan.json");`,
  ].join("\n") + "\n", { mode: 0o755 });
}

// ---- a terminal ----
const TTY = `import os, pty, sys
def read(fd):
    data = os.read(fd, 65536)
    if not data: raise OSError
    return data
sys.exit(os.waitstatus_to_exitcode(pty.spawn(sys.argv[1:], read)))`;
class Window {
  readonly screen = new Screen(80, 45);
  readonly ended: Promise<number>;
  over = false;
  changed = Date.now();
  keys = 0;
  raw = "";
  private readonly child: ChildProcess;
  private rest = "";
  constructor(p: Person, line: string) {
    const words = `cd; export NODE_EXTRA_CA_CERTS=${WORLD}/ca.pem npm_config_update_notifier=false; exec sh -c 'stty rows 45 cols 80; ${line}'`;
    const [command, ...args] = LINUX ? as(p, "script", "-qec", words, "/dev/null") : as(p, "/usr/bin/python3", "-c", TTY, "/bin/sh", "-c", words);
    this.child = spawn(command, args, { cwd: "/", stdio: ["pipe", "pipe", "inherit"] });
    const text = new StringDecoder("utf8");
    this.child.stdout?.on("data", (piece: Buffer) => {
      const now = text.write(piece);
      this.raw += now;
      const [whole = "", half = ""] = /^([^]*?)(\u001b(?:\[[\d;?]*)?)?$/.exec(this.rest + now)?.slice(1) ?? [];
      this.screen.feed(whole);
      this.rest = half;
      this.changed = Date.now();
    });
    this.ended = new Promise((done) => {
      this.child.on("close", (status) => { this.over = true; done(status ?? -1); });
      setTimeout(() => done(-1), 400_000).unref();
    });
  }
  words = () => this.rows().join(" ").replace(/\s+/g, " ");
  rows = () => this.screen.all().filter((row) => !isCode(row)).map((row) => row.replace(/\b(?:[0-9A-HJKMNP-TV-Z]{4,}-){3,}[0-9A-HJKMNP-TV-Z]+\b/g, "(the recovery code)"));
  shown = () => this.rows().join("\n").trim();
  press(keys: string): void { this.keys++; this.child.stdin?.write(keys); }
  shows = (words: string, seconds = 180) => until(`"${words}" on the screen`, seconds, () => {
    if (this.words().includes(words)) return true;
    if (this.over) throw new Error(`it ended without "${words}"`);
    return false;
  });
  async end(seconds: number): Promise<number> {
    const status = await Promise.race([this.ended, sleep(seconds * 1000).then(() => -2)]);
    if (status === -2) { this.press("\u0003"); await Promise.race([this.ended, sleep(10_000)]); this.child.kill("SIGKILL"); }
    return status;
  }
}
const browsers = (port: string) => {
  const out = spawnSync("/usr/sbin/lsof", ["-nP", `-iTCP:${port}`, "-sTCP:ESTABLISHED", "-FcL"], { encoding: "utf8" }).stdout;
  return [...new Set([...out.matchAll(/^c(.+)\nL(.+)$/gm)].map(([, name, user]) => `${name} of ${user}`))].filter((one) => !/^(node|lunafold)/.test(one));
};
/** He keeps the recovery code on the page that the program opened, and chooses a password. */
async function confirm(p: Person, window: Window): Promise<void> {
  const page = await until("the program's page", 300, async () => {
    const file = `${p.home}/opened.txt`;
    const last = LINUX && existsSync(file) ? (readFileSync(file, "utf8").trim().split("\n").at(-1) ?? "") : "";
    const at = LINUX ? (last.startsWith("/") && existsSync(last) ? /url=(http:\/\/localhost:[^"]+)"/.exec(readFileSync(last, "utf8"))?.[1] : undefined) : /http:\/\/localhost:\d+\/[\w-]{43}/.exec(window.screen.all().join(""))?.[0];
    if (window.over) throw new Error("setup ended before its page");
    return at !== undefined && (await fetch(`${at}/next`).then((r) => r.ok, () => false)) && at;
  });
  if (WINDOWED) {
    const who = await until("a browser asks for the page", 90, () => { const all = browsers(new URL(page).port); return all.length > 0 && all; }).catch(() => []);
    must(`${p.name}: the page opened in his own browser only: ${who.join()}`, who.length > 0 && who.every((one) => one.endsWith(` of ${p.user}`)));
  } else if (!LINUX) console.log(`who asked for the page: ${browsers(new URL(page).port).join() || "nobody"}`);
  const question = (...titles: string[]) => until(`"${titles.join('" or "')}"`, 20, async () => {
    const answer = await fetch(`${page}/next`);
    const its = answer.status === 200 ? ((await answer.json()) as { id: string; title: string }) : undefined;
    return its !== undefined && titles.some((title) => its.title.startsWith(title)) && its;
  });
  const says = (id: string, more = {}) => fetch(`${page}/answer`, { method: "POST", headers: { "content-type": "application/json", origin: new URL(page).origin }, body: JSON.stringify({ id, do: "0", ...more }) });
  await says((await question("This is your recovery code")).id);
  let choice = await question("Choose a password", "Choose your yes on this computer");
  if (!choice.title.startsWith("Choose a password")) { await says(choice.id, { do: "1" }); choice = await question("Choose a password"); }
  await says(choice.id, { password: PASSWORD, twice: PASSWORD });
}

// ---- what has to stay ----
const files = (dir: string): string[] => (existsSync(dir) ? readdirSync(dir, { recursive: true, withFileTypes: true }).filter((e) => e.isFile()).map((e) => join(e.parentPath, e.name)) : []);
const hubOf = (p: Person) => JSON.parse(readFileSync(`${p.home}/.lunafold/config.json`, "utf8")) as Record<string, any>;
async function asks(p: Person, path: string): Promise<Response> {
  if (LINUX && p.name === "A") return fetch(`https://${hubs.get("lunafold")?.host}${path}`, { headers: { authorization: `Bearer ${oldKey}` } });
  const host = [...hubs.values()].find((h) => JSON.stringify(hubOf(p)).includes(h.host))?.host;
  return fetch(`https://${host}${path}`, { headers: { authorization: `Bearer ${key(p)}` } });
}
let n = 0;
async function syncs(p: Person, folder: string, when: string): Promise<void> {
  const { spaces } = (await (await asks(p, "/v1/spaces")).json()) as { spaces: { spaceId: string }[] };
  if (LINUX && p.name === "A") {
    const { status } = await asks(p, `/v1/ns/${spaces[0]?.spaceId}/entry?path=from-the-old-one`);
    return must(`${when}: the key of the old computer still opens the old hub, and what it holds is there: ${status}`, status === 200);
  }
  const [name, text] = [`try-${++n}.txt`, `${when}\n`];
  const t = Date.now();
  by(p, "/bin/sh", "-c", `printf '%s\\n' '${when}' > '${folder}/${name}'`);
  const at = `/v1/ns/${spaces[0]?.spaceId}/file?path=${name}`;
  const there = await until("the file is in the hub", 90, async () => (await (await asks(p, at)).text()) === text).catch(() => false);
  const took = Date.now() - t;
  by(p, "/bin/rm", `${folder}/${name}`);
  const gone = await until("it is gone in the hub", 90, async () => (await asks(p, at)).status === 404).catch(() => false);
  must(`${when}: ${p.name} still syncs: a new file is in his hub after ${took} ms, and a deleted one is gone`, there && gone);
}
/** Everything of the old one that no try may change. */
function stateOf(p: Person, hub: string) {
  const all = files(p.home).filter((f) => !/\/(\.npm|\.lunafold\/(logs|run|state|tmp)|Library\/(Caches|HTTPStorages|Saved|WebKit|Containers|Logs|Biome|Group Containers|Metadata)|\.wrangler|dev\/try-)/.test(f) && !/\.sqlite|\.db(-|$)|keychain-db/.test(f));
  const h = hubs.get(hub);
  return {
    ...Object.fromEntries(all.map((f) => [f, `${lstatSync(f).mode.toString(8)} ${lstatSync(f).mtimeMs} ${sha(readFileSync(f))}`])),
    "its program runs, number": String(daemons(p)),
    "launchd has it in": loaded(p).join(),
    "its key in the Keychain": sha(key(p) ?? "none"),
    "its hub: uploads": h?.uploads.join("; ") ?? "", "its hub: settings": sha(JSON.stringify(h?.config)), "its hub: secrets": Object.keys(h?.secrets ?? {}).join(), "its hub: bucket": JSON.stringify(h?.config.r2_buckets),
  } as Record<string, string>;
}
function same(when: string, before: Record<string, string>, now: Record<string, string>): void {
  const other = [...new Set([...Object.keys(before), ...Object.keys(now)])].filter((k) => before[k] !== now[k]);
  must(`${when}: nothing of the old one changed (${Object.keys(before).length} things looked at)${other.map((k) => `\n       ${k}: ${before[k] ?? "not there"} -> ${now[k] ?? "gone"}`).join("")}`, other.length === 0);
}
const scene = (name: string) => { asked = []; say(name); };
const accountsAsked = () => [...new Set(asked.flatMap((a) => a.match(/<\w+>/g) ?? []))].join();

/** The hub that the setup of 0.1.3 makes (its lib/wrangler-config.ts), from its real package, with one computer and one file. */
async function oldByHand(): Promise<void> {
  const box = `${WORLD}/old-hub`;
  mkdirSync(box);
  run("tar", "-xzf", old.tgz, "-C", box);
  const host = "lunafold.owner.workers.dev";
  const dir = `${box}/package/assets/router`;
  const config = {
    name: "lunafold", main: "worker.js", no_bundle: true, find_additional_modules: false, compatibility_date: "2026-12-10", compatibility_flags: ["nodejs_compat"], account_id: ACME,
    workers_dev: true, preview_urls: false, routes: [], durable_objects: { bindings: [{ name: "CONTROL", class_name: "Control" }] }, migrations: [{ tag: "v1", new_sqlite_classes: ["Control"] }],
    r2_buckets: [{ binding: "BUCKET", bucket_name: "lunafold-old111" }], assets: { directory: "./web", binding: "ASSETS", not_found_handling: "single-page-application", run_worker_first: ["/v1/*", "/dav", "/dav/*", "/share-target"] },
    vars: { LUNAFOLD_PLAN: "free", LUNAFOLD_ORIGIN: `https://${host}`, LUNAFOLD_RP_ID: host, LUNAFOLD_STORAGE: "r2", LUNAFOLD_MACHINE_PROVIDER: "none" },
  };
  writeFileSync(`${dir}/wrangler.json`, JSON.stringify(config));
  cloud.buckets.set("lunafold-old111", { managed: false, customDomains: [] });
  const token = `lfb_${Buffer.from(crypto.getRandomValues(new Uint8Array(32))).toString("base64url")}`;
  await upload({ config: `${dir}/wrangler.json`, secrets: { LUNAFOLD_BOOTSTRAP_SHA256: createHash("sha256").update(token).digest("hex") } });
  const answer = await fetch(`https://${host}/v1/bootstrap`, { method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json" }, body: JSON.stringify({ laptop: { name: "old-mac", appVersion: "0.1.3", os: "darwin", arch: "arm64" }, space: { name: "dev", caseInsensitive: true }, machine: { provider: "none", name: "No machine" } }) });
  const got = (await answer.json()) as { laptop: { token: string }; space: { spaceId: string } };
  oldKey = got.laptop?.token;
  const put = await fetch(`https://${host}/v1/ns/${got.space?.spaceId}/commit`, { method: "POST", headers: { authorization: `Bearer ${oldKey}`, "content-type": "application/json" }, body: JSON.stringify({ idempotencyKey: "from-the-old-one-0001", changes: [{ op: "mkdir", path: "from-the-old-one", base: { absent: true }, mtimeMs: Date.now() }] }) });
  const version = ((await (await fetch(`https://${host}/v1/status`, { headers: { authorization: `Bearer ${oldKey}` } })).json()) as { routerVersion?: string }).routerVersion;
  must(`the real hub of 0.1.3 is there: bootstrap ${answer.status}, a folder ${put.status} ${put.ok ? "" : await put.text()}, it says ${version}`, answer.ok && put.ok && version === "0.1.3");
}

async function main(): Promise<void> {
  mkdirSync(WORLD, { recursive: true });
  run("openssl", "req", "-x509", ...KEY, "-keyout", "ca.key", "-out", "ca.pem", "-subj", "/CN=Lunafold test authority");
  if (LINUX) {
    cpSync(`${WORLD}/ca.pem`, "/usr/local/share/ca-certificates/lunafold-test.crt");
    run("update-ca-certificates");
    writeFileSync("/usr/local/bin/xdg-open", '#!/bin/sh\nprintf "%s\\n" "$1" >> "$HOME/opened.txt"\n', { mode: 0o755 });
  } else run("/usr/bin/security", "add-trusted-cert", "-d", "-r", "trustRoot", "-k", "/Library/Keychains/System.keychain", `${WORLD}/ca.pem`);
  if (!LINUX) run("/sbin/ifconfig", "lo0", "alias", INTERNET, "up");
  setDefaultCACertificates([...getCACertificates(), readFileSync(`${WORLD}/ca.pem`, "utf8")]);
  internet();
  if (!LINUX) cpSync(dirname(dirname(process.execPath)), NODE, { recursive: true, verbatimSymlinks: true });
  cpSync(writeStubs(`${WORLD}/stubs`).claude, `${NODE}/bin/claude`);
  for (const f of files(`${WORLD}/stubs`)) run("/bin/chmod", "a+rw", f);
  watchNpm(NODE);

  // ---- A, with the real 0.1.3
  const a = LINUX ? { name: "A", user: "root", uid: "0", home: "/world/a", tmp: "/tmp" } : person("A", process.env.SUDO_USER ?? "", "/Users/one");
  if (LINUX) await oldByHand();
  else {
  moveIn(a);
  by(a, "/bin/launchctl", "setenv", "HOME", a.home);
  accounts(a, { id: ACME, name: "Acme" });
  mkdirSync(`${a.home}/dev/app`, { recursive: true });
  mkdirSync(`${a.home}/.claude`);
  writeFileSync(`${a.home}/.claude/settings.json`, '{ "model": "opus" }\n');
  writeFileSync(`${a.home}/dev/app/hello.txt`, "Hello from the old one.\n");
  writeFileSync(`${a.home}/dev/app/.env`, "KEY=mine\n");
  run("/usr/sbin/chown", "-R", `${a.user}:staff`, a.home);
  scene("A: npx lunafold@0.1.3 init, the real release");
  const version = new Window(a, "npx --yes lunafold@0.1.3 --version");
  must(`the package of the release says 0.1.3: ${version.shown()}`, (await version.end(240)) === 0 && version.words().includes("0.1.3"));
  const tool = globSync(`${a.home}/.npm/_npx/*/node_modules/wrangler/bin/wrangler.js`)[0] ?? "";
  writeFileSync(tool, standIn());
  cpSync(`${WORLD}/plan-one.json`, `${dirname(tool)}/plan.json`);
  const first = new Window(a, `npx --yes lunafold@0.1.3 init --folder ${a.home}/dev --space-name dev --device-name old-mac --plan free --account-id ${ACME} --machine none --storage r2`);
  let registered = false;
  while (!first.over) {
    await sleep(500);
    const link = /https:\/\/[\w.-]+\/setup#code=([\w-]+)/.exec(first.raw);
    if (link && !registered && first.words().includes("Waiting for the passkey")) {
      registered = true;
      const url = `https://${new URL(link[0]).host}`;
      await new Phone(url, url).registerPasskey(link[1] ?? "").catch((e: Error) => console.log(`passkey: ${e.message}`));
    }
    // The questions of 0.1.3 stand in a row of their own, and Enter takes what it proposes.
    if (Date.now() - first.changed > 2500 && /(\[[^\]]+\]|\([^)]*\)|[:?›>])\s*$/.test(first.rows().filter((r) => r.trim()).at(-1) ?? "")) { first.press("\r"); first.changed = Date.now(); }
    if (Date.now() - first.changed > 200_000) break;
  }
  const status = await first.end(5);
  say("what A saw", first.shown());
  must(`A: the real setup of 0.1.3 ends well: ${status}`, status === 0);
  }
  const OLD_HUB = [...hubs.keys()][0] ?? "";
  if (!LINUX) must(`A: his hub is ${OLD_HUB} at ${hubs.get(OLD_HUB)?.host}, program ${by(a, `${a.home}/.lunafold/bin/lunafold`, "version").stdout.trim()}, launchd ${loaded(a)}`, daemons(a).length === 1 && OLD_HUB === "lunafold");
  await syncs(a, `${a.home}/dev`, "before the try");
  await sleep(3000);
  let was = stateOf(a, OLD_HUB);

  // ---- B, this version
  if (!LINUX && !existsSync("/Users/two")) {
    spawnSync("/usr/sbin/sysadminctl", ["-addUser", "two", "-fullName", "Two", "-password", "Four-words-9", "-home", "/Users/two"], { stdio: "inherit" });
    spawnSync("/usr/sbin/createhomedir", ["-c", "-u", "two"]);
  }
  const b = LINUX ? { ...person0("B", "sam", "/home/sam") } : person("B", "two", "/Users/two");
  if (!LINUX) moveIn(b);
  accounts(b, { id: ACME, name: "Acme" });
  if (!WINDOWED && !LINUX) {
    // No window: launchd has only user/<uid> for him. What it starts there sees his keychain locked until somebody opens it there.
    writeFileSync(`${WORLD}/unlock.plist`, `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Label</key><string>test.unlock</string><key>ProgramArguments</key><array><string>/usr/bin/security</string><string>unlock-keychain</string><string>-p</string><string></string><string>${b.home}/Library/Keychains/login.keychain-db</string></array><key>RunAtLoad</key><true/><key>StartInterval</key><integer>10</integer></dict></plist>`);
    run("/usr/sbin/chown", b.user, `${WORLD}/unlock.plist`);
    console.log(`unlock: ${by(b, "/bin/launchctl", "bootstrap", `user/${b.uid}`, `${WORLD}/unlock.plist`).said}`);
  }
  if (!LINUX) console.log(`B can look into A's home: ${by(b, "/bin/ls", a.home).status === 0}; into A's ~/.lunafold: ${by(b, "/bin/ls", `${a.home}/.lunafold`).status === 0}; into A's ~/dev: ${by(b, "/bin/ls", `${a.home}/dev`).status === 0}`);
  // By the address of the release, as the owner will type it.
  const ADDRESS = `https://github.com/hazemdawahi/lunafold/releases/download/v${fresh.version}/lunafold-${fresh.version}.tgz`;
  // A Node.js in his own home folder: then npm install -g puts nothing where the first user would find it.
  const NODE_LINE = "mkdir -p ~/node && curl -fsSL https://nodejs.org/dist/v22.22.1/node-v22.22.1-darwin-arm64.tar.gz | tar -xz --strip-components 1 -C ~/node";
  if (!LINUX) {
  console.log(`node for B: ${by(b, "/bin/zsh", "-c", NODE_LINE).said || "there"}`);
  b.node = `${b.home}/node`;
  watchNpm(b.node);
  const install = new Window(b, `npm install -g --allow-remote=all ${ADDRESS}`);
  must(`B's npm install -g: ${await install.end(120)}\n${install.shown()}`, existsSync(`${b.node}/bin/lunafold`) && !existsSync(`${NODE}/bin/lunafold`) && !existsSync("/usr/local/bin/lunafold"));
  }
  const NPX = LINUX ? "npx --yes lunafold" : "npx lunafold";

  scene("B, scene 1: `npx lunafold` with the SAME Cloudflare account, nothing else said");
  const wrong = new Window(b, NPX);
  console.log(`exit ${await wrong.end(240)}, keys ${wrong.keys}\n${wrong.shown()}`);
  say("asked of Cloudflare", asked.join("\n"));
  let now = stateOf(a, OLD_HUB);
  console.log(`hubs at Cloudflare: ${[...hubs.keys()].join()}`);
  same("scene 1", was, now);
  await syncs(a, `${a.home}/dev`, "after scene 1");
  console.log(`B has now: ${files(`${b.home}/.lunafold`).filter((f) => !f.includes("/tools/")).join(" ")}; key ${key(b) !== null}; launchd ${loaded(b)}`);
  was = stateOf(a, OLD_HUB);

  const setUp = async (name: string, line: string, folderOf = b): Promise<{ folder: string; hub: string }> => {
    const window = new Window(folderOf, line);
    try {
      await confirm(folderOf, window);
    } finally {
      const end = await window.end(240);
      say(`what B saw (${name}), exit ${end}`, window.shown());
      must(`${name}: it ends well`, end === 0 && window.words().includes("Full moon"));
    }
    const config = hubOf(folderOf);
    return { folder: String(config.spaces?.[0]?.path), hub: [...hubs.values()].find((h) => JSON.stringify(config).includes(h.host))?.name ?? "none" };
  };
  const off = async (name: string, hub: string, account: string): Promise<void> => {
    const window = new Window(b, `${NPX} uninstall --purge`);
    await window.shows("Your folder and your hub stay.");
    window.press("y\r");
    const end = await window.end(120);
    say(`what B saw (${name}), exit ${end}`, window.shown());
    const names = [...window.screen.all().join("\n").matchAll(/--name (\S+)/g)].map(([, one]) => one);
    must(`${name}: the line that deletes a hub names only his: ${names.join()} in ${window.words().match(/CLOUDFLARE_ACCOUNT_ID=(\w)/)?.[1]}...`, names.join() === hub && window.words().includes(`CLOUDFLARE_ACCOUNT_ID=${account}`));
    must(`${name}: nothing of his Lunafold runs: ${daemons(b)}, launchd ${loaded(b)}, ~/.lunafold ${existsSync(`${b.home}/.lunafold`)}`, daemons(b).length === 0 && loaded(b).length === 0);
    // The line itself, as the real wrangler does it.
    for (const one of names) { const h = hubs.get(one ?? ""); if (h) { await endHub(h); workersOf(h.account).delete(h.name); } }
    console.log(`hubs at Cloudflare after that line: Acme ${[...cloud.workers.keys()].join()}; Second ${[...workersOf(SECOND).keys()].join()}; buckets ${[...cloud.buckets.keys()].join()}; key left in B's Keychain: ${key(b) !== null}`);
  };

  scene("B, scene 2: `npx lunafold init --new` with the SAME account");
  const two = await setUp("scene 2", `${NPX} init --new`);
  console.log(`B's folder ${two.folder}, hub ${two.hub}, launchd ${loaded(b)}, runs ${daemons(b)}`);
  say("asked of Cloudflare", asked.join("\n"));
  must(`scene 2: a hub of its own: ${two.hub}`, two.hub !== OLD_HUB && two.hub !== "none");
  must("scene 2: nothing was asked about the old hub by its name", !asked.some((one) => /\/lunafold(\/|$)/.test(one)));
  same("scene 2", was, stateOf(a, OLD_HUB));
  await syncs(b, two.folder, "both run");
  await syncs(a, `${a.home}/dev`, "both run");
  say("both run", ours());
  if (!LINUX) for (const p of [a, b]) {
    const open = spawnSync("/usr/sbin/lsof", ["-nP", "-p", String(daemons(p)[0]), "-Fatn"], { encoding: "utf8" }).stdout;
    const rows = [...open.matchAll(/^f.*\na(.)\nt(.*)\nn(.*)$/gm)].filter(([, mode, type, name = ""]) => (mode === "u" || mode === "w") && !name.startsWith(p.home) && type !== "systm");
    console.log(`open for writing by the program of ${p.name}, outside his home: ${[...new Set(rows.map(([, , type, name]) => `${type} ${name}`))].join(" | ") || "nothing"}`);
    console.log(`ports that it listens at: ${spawnSync("/usr/sbin/lsof", ["-nP", "-a", "-p", String(daemons(p)[0]), "-iTCP", "-sTCP:LISTEN"], { encoding: "utf8" }).stdout.trim() || "none"}`);
  }
  if (!LINUX) for (const [p, other] of [[a, b], [b, a]] as const) {
    const [pid, mine] = [daemons(other)[0], daemons(p)[0] ?? 0];
    process.kill(mine, "SIGKILL");
    await until(`${p.name}'s program is back after a crash`, 60, () => daemons(p).length === 1 && daemons(p)[0] !== mine).catch((e: Error) => must(e.message, false));
    must(`a crash of ${p.name}'s program: it is back, and the other's goes on`, daemons(p).length === 1 && daemons(other)[0] === pid);
  }
  was = stateOf(a, OLD_HUB);

  scene("B, scene 3: `npx lunafold` once more");
  const again = new Window(b, NPX);
  console.log(`exit ${await again.end(200)}, keys ${again.keys}\n${again.shown()}`);
  must("scene 3: it only says that it is set up", again.words().includes("Lunafold is set up here"));
  same("scene 3", was, stateOf(a, OLD_HUB));

  scene("B, scene 4: uninstall --purge, and the line that deletes the test's hub");
  await off("scene 4", two.hub, ACME);
  same("scene 4", was, stateOf(a, OLD_HUB));
  await syncs(a, `${a.home}/dev`, "after B's uninstall");

  scene("B, scene 5: a second, EMPTY Cloudflare account, `npx lunafold`");
  accounts(b, { id: SECOND, name: "Second" });
  const five = await setUp("scene 5", NPX);
  console.log(`B's folder ${five.folder}, hub ${five.hub}`);
  say("asked of Cloudflare", asked.join("\n"));
  must(`scene 5: only the second account was asked: ${accountsAsked()}`, accountsAsked() === "<Second>" && hubs.get(five.hub)?.account === SECOND);
  await syncs(b, five.folder, "in the second account");
  await off("scene 5", five.hub, SECOND);
  same("scene 5", was, stateOf(a, OLD_HUB));
  await syncs(a, `${a.home}/dev`, "after scene 5");

  scene("B, scene 6: one sign-in that opens BOTH accounts, `npx lunafold`");
  accounts(b, { id: SECOND, name: "Second" }, { id: ACME, name: "Acme" });
  was = stateOf(a, OLD_HUB);
  const both = new Window(b, NPX);
  const at = Date.now();
  while (!both.over && Date.now() - at < 120_000 && !both.words().includes("It opens in your browser now")) await sleep(500);
  console.log(`exit ${both.over ? await both.ended : "(still asks)"}\n${both.shown()}`);
  if (!both.over) await both.end(1);
  say("asked of Cloudflare", asked.join("\n"));
  same("scene 6", was, stateOf(a, OLD_HUB));
  await syncs(a, `${a.home}/dev`, "after scene 6");

  if (LINUX) return;
  scene("scene 7: the SAME user with an own HOME, `init --new` (said to be unsafe: what happens to the old one)");
  const c: Person = { ...person("C", a.user, "/Users/other"), node: b.node ?? NODE };
  moveIn(c, false);
  accounts(c, { id: SECOND, name: "Second" });
  was = stateOf(a, OLD_HUB);
  await setUp("scene 7", `${NPX} init --new`, c).catch((e: Error) => console.log(`scene 7 stopped: ${e.message}`));
  now = stateOf(a, OLD_HUB);
  console.log(`scene 7, changed of the old one:\n${Object.keys({ ...was, ...now }).filter((k) => was[k] !== now[k]).map((k) => `   ${k}: ${was[k]} -> ${now[k]}`).join("\n") || "   nothing"}\n${ours()}`);
}
await main().catch((e: Error) => { must(`it stopped: ${e.stack}`, false); });
say("RESULTS", results.join("\n"));
for (const [id] of hubs) if (results.some((r) => r.startsWith("BAD"))) say(`log of the hub ${id}`, readFileSync(`${WORLD}/${id}.log`, "utf8").slice(-1200));
for (const log of globSync("{/Users/one,/Users/two,/home/sam}/.lunafold/logs/*")) if (results.some((r) => r.startsWith("BAD"))) say(log, readFileSync(log, "utf8").slice(-1200));
process.exit(results.some((r) => r.startsWith("BAD")) ? 1 : 0);
