// An ordinary week, and every line that a person reads in it. Nothing is judged here: each step writes down, word for word, what
// `lunafold status` says on both computers (typed in a terminal, and with --json), what the icon and `status --watch` said while the
// step went on, what the server says of itself, `lunafold jobs`, and the small page. The whole is in lines-out/ at the top of the tree.
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { createHash, X509Certificate } from "node:crypto";
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync, appendFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { chromium, type Browser, type Page } from "playwright-core";
import { afterAll, beforeAll, describe, it } from "vitest";
import { GIB, SaidDisk } from "../src/big-files.ts";
import { type Laptop, runOnce } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { harnessEnv, REPO_ROOT } from "../src/paths.ts";
import { SESSION_COOKIE } from "../src/phone.ts";
import { sha256 } from "../src/scenario.ts";
import { serverIsUp, serverStops } from "../src/server-holds.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { plain } from "../src/terminal.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const OUT = join(REPO_ROOT, "lines-out");
mkdirSync(OUT, { recursive: true });
const PART = process.env.LINES_PART ?? "all";
const DAY = join(OUT, `day-${PART}.txt`);
const JSONS = join(OUT, `json-${PART}.txt`);
writeFileSync(DAY, "");
writeFileSync(JSONS, "");
const PC = "My-PC";
const REST_MS = PART === "end" ? 25_000 : 75_000;
/** The steps of the short play, by the first words of their titles. */
const END = ["a command on the server deletes", "the formatter goes", "two commands", "he clones", "the news", "a command changes package-lock", "he has read", "a real conflict", "he keeps one", "the same file is saved", "he cleans up"];
const disk = new SaidDisk(join(env.stateDir, `disk-lines-${process.pid}`));
const quick = { ...disk.env, SHELL: "/bin/bash" };
if (gate.binaries === null) it.skip(`the lines wait for: ${gate.missing.join("; ")}`, () => {});

const write = (text: string): void => {
  appendFileSync(DAY, `${text}\n`);
  console.info(text);
};
const indent = (text: string): string => text.trimEnd().split("\n").map((l) => `    ${l}`).join("\n");
const put = (root: string, path: string, data: string | Buffer): void => {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), data);
};
/** As an editor saves: a new file under the old name. */
const saves = (root: string, path: string, data: string): void => {
  put(root, `${path}~new`, data);
  renameSync(join(root, `${path}~new`), join(root, path));
};

/** All below a root but what git ignores here: path and sum. .git: only its refs. */
function tree(root: string): Map<string, string> {
  const out = new Map<string, string>();
  const walk = (dir: string, below: string): void => {
    for (const name of readdirSync(dir)) {
      if (name.startsWith(".lunafold-tmp-") || name === "node_modules" || name === ".env" || name === "outputs") continue;
      const [full, path] = [join(dir, name), `${below}${name}`];
      if (/(^|\/)\.git\/(?!refs|HEAD)/.test(path)) continue;
      try {
        if (lstatSync(full).isDirectory()) walk(full, `${path}/`);
        else out.set(path, sha256(readFileSync(full)));
      } catch {} // it is at work
    }
  };
  if (existsSync(root)) walk(root, "");
  return out;
}
const differ = (a: string, b: string): string[] => {
  const [x, y] = [tree(a), tree(b)];
  return [...new Set([...x.keys(), ...y.keys()])].filter((p) => x.get(p) !== y.get(p)).sort();
};

/** A program that goes on beside the story and says something from time to time; each of its words with its moment. */
class Hears {
  readonly said: { at: number; text: string }[] = [];
  private child: ChildProcess | null = null;
  private ended = false;
  constructor(private readonly l: Laptop, private readonly args: string[], private readonly read: (raw: string) => string) {}
  start(): void {
    if (this.ended) return;
    const child = spawn(this.l.program, this.args, { env: this.l.env(), cwd: this.l.home, stdio: ["ignore", "pipe", "pipe"] });
    this.child = child;
    for (const s of [child.stdout, child.stderr]) s.on("data", (b: Buffer) => this.said.push({ at: Date.now(), text: this.read(b.toString("utf8")) }));
    child.on("close", () => setTimeout(() => this.start(), 1_000)); // the daemon was away
  }
  end(): void {
    this.ended = true;
    this.child?.kill("SIGTERM");
  }
  since(from: number): string {
    const out: string[] = [];
    let last = "";
    for (const { at, text } of this.said.filter((s) => s.at >= from)) {
      const t = text.trimEnd();
      if (t === last || t === "") continue;
      last = t;
      out.push(`+${((at - from) / 1000).toFixed(1)} s  ${t.split("\n").join("\n          ")}`);
    }
    return out.join("\n");
  }
}
const iconText = (raw: string): string =>
  raw.trim().split("\n").map((line) => {
    try {
      const m = JSON.parse(line) as { Title: string; Yes: string; Status: string; Notes: string[] | null };
      return `[${m.Title}] ${m.Yes === "" ? "" : `!! ${m.Yes} !! `}${m.Status}${(m.Notes ?? []).map((n) => `\n  - ${n}`).join("")}`;
    } catch {
      return line;
    }
  }).join("\n");

describe.skipIf(gate.binaries === null)("an ordinary week", () => {
  const stack = useStack(() => {
    disk.has(2_000 * GIB);
    return startStack({ env, binaries: gate.binaries, laptopFolder: "dev", laptopEnv: quick, runnerEnv: quick });
  });
  let mac: Laptop;
  let pc: Laptop;
  let browser: Browser;
  let page: Page | null = null;
  const ears: { name: string; hears: Hears }[] = [];
  const server = (): string => stack().runner!.spaceRoot(stack().space.davName);
  const git = (l: Laptop, project: string, ...args: string[]): string =>
    execFileSync("git", ["-c", "user.name=Sam", "-c", "user.email=sam@example.com", ...args], { cwd: join(l.spacePath, project), env: l.env(), encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  const typed = async (l: Laptop, folder: string, ...args: string[]): Promise<string> => {
    const r = await runOnce("/bin/sh", ["-c", 'exec script -qec "$LINE" /dev/null < /dev/null', "sh"], { ...l.env(), LINE: [l.program, ...args.map((a) => `'${a.replaceAll("'", `'\\''`)}'`)].join(" ") }, "", join(l.spacePath, folder), 300_000);
    return plain(r.stdout + r.stderr).trimEnd() + (r.code === 0 ? "" : `\n(exit code ${r.code})`);
  };
  /** `lunafold <args>` in a terminal, with all that it says in the protocol. */
  const does = async (l: Laptop, folder: string, ...args: string[]): Promise<string> => {
    const from = Date.now();
    const said = await typed(l, folder, ...args);
    write(`  $ lunafold ${args.join(" ")}      (on ${l.o.deviceName}, in ${folder || "the workspace"}; ${((Date.now() - from) / 1000).toFixed(1)} s)`);
    write(indent(said));
    return said;
  };
  const calm = (text: string): boolean => /^Connected\. \S+ is in sync\.$/.test(text.trim());

  async function pageSays(): Promise<string> {
    const { router, phone } = stack();
    try {
      if (page === null) {
        const context = await browser.newContext({ serviceWorkers: "block" });
        await context.addCookies([{ name: SESSION_COOKIE, value: phone.sessionCookie!, url: router.url, secure: true, httpOnly: true, sameSite: "Strict" }]);
        page = await context.newPage();
        page.setDefaultTimeout(20_000);
      }
      const out: string[] = [];
      for (const hash of ["#/machines", "#/jobs"]) {
        await page.goto(`${router.url}/${hash}`);
        await page.reload();
        await page.getByText(MACHINE_NAME).first().waitFor({ timeout: 15_000 }).catch(() => {});
        await sleep(1_500);
        out.push(`(${new URL(page.url()).hash})`, (await page.locator("body").innerText()).replaceAll(/\n{2,}/g, "\n"));
      }
      return out.join("\n");
    } catch (err) {
      return `the page could not be read: ${String(err).slice(0, 400)}`;
    }
  }

  let number = 0;
  /** One step: it does something, looks at once, waits until the machines rest, and looks again. */
  const step = (title: string, act: () => Promise<void> | void, o: { page?: boolean; jobs?: boolean } = {}) =>
    it.skipIf(PART === "end" && !END.some((words) => title.startsWith(words)))(title, async () => {
      number++;
      const from = Date.now();
      write(`\n${"=".repeat(100)}\nSTEP ${number}. ${title}      (${new Date(from).toISOString().slice(11, 19)})\n${"=".repeat(100)}`);
      try {
        await act();
      } catch (err) {
        write(`  THE STEP ITSELF WENT WRONG: ${String(err).slice(0, 1500)}`);
      }
      const acted = Date.now();
      const at = async (when: string): Promise<boolean> => {
        let all = true;
        for (const l of [mac, pc]) {
          if (l.daemon?.running !== true) {
            write(`  ${l.o.deviceName}, ${when}: (closed)`);
            continue;
          }
          const text = await typed(l, "", "status");
          all &&= calm(text);
          write(`  ${l.o.deviceName}, ${when}, lunafold status:\n${indent(text)}`);
        }
        return all;
      };
      await at("at once");
      // Rest: the folders are the same, and both computers say so, or the time is over.
      let same = false;
      let quiet = false;
      for (const end = Date.now() + REST_MS; Date.now() < end; await sleep(1_500)) {
        const up = [mac, pc].filter((l) => l.daemon?.running === true);
        const roots = [...up.map((l) => l.spacePath), ...(stack().provider?.current?.running === true ? [server()] : [])];
        same = roots.slice(1).every((r) => differ(roots[0]!, r).length === 0);
        quiet = (await Promise.all(up.map((l) => l.cli("status")))).every((r) => calm(r.stdout));
        if (same && quiet) break;
      }
      const roots = { [PC]: pc.spacePath, [MACHINE_NAME]: server() };
      write(`  -- ${((Date.now() - acted) / 1000).toFixed(0)} s later: the folders are ${same ? "the same" : `NOT the same: ${Object.entries(roots).map(([n, r]) => `${n}: ${differ(mac.spacePath, r).slice(0, 8).join(", ")}`).join("; ")}`}; the status is ${quiet ? "calm" : "NOT calm"}`);
      await at("at rest");
      for (const { name, hears } of ears) {
        const said = hears.since(from);
        if (said !== "") write(`  ${name} said while it went on:\n${indent(said)}`);
      }
      if (stack().provider?.current?.running === true) {
        const r = await runOnce(mac.program, ["status"], { ...stack().runner!.spec(0).env, LUNAFOLD_TEST_SECRETS_DIR: join(stack().runner!.o.dir, "k") }, "", stack().runner!.home);
        write(`  the server itself, lunafold status:\n${indent(r.stdout + r.stderr)}`);
      }
      if (o.jobs) for (const l of [mac, pc]) if (l.daemon?.running === true) await does(l, "", "jobs");
      if (o.page) write(`  the page:\n${indent(await pageSays())}`);
      for (const l of [mac, pc]) {
        if (l.daemon?.running !== true) continue;
        appendFileSync(JSONS, `\nSTEP ${number}. ${title}: ${l.o.deviceName}\n${(await l.cli("status", "--json")).stdout}`);
      }
    }, 600_000);

  beforeAll(async () => {
    const s = stack();
    mac = s.laptop!;
    pc = await s.addLaptop(PC);
    await serverIsUp(s);
    const spki = new X509Certificate(readFileSync(s.certs.certPath)).publicKey.export({ type: "spki", format: "der" });
    browser = await chromium.launch({ headless: true, args: [`--ignore-certificate-errors-spki-list=${createHash("sha256").update(spki).digest("base64")}`] });
    for (const l of [mac, pc]) {
      for (const [name, args, read] of [["the icon", ["tray"], iconText], ["status --watch", ["status", "--watch"], (x: string) => x]] as const) {
        const hears = new Hears(l, [...args], read);
        hears.start();
        ears.push({ name: `${l.o.deviceName}, ${name},`, hears });
      }
    }
    // The repository of the team, somewhere else on the disk: not in the workspace.
    const origin = join(s.runDir, "origin");
    const q = (...args: string[]): void => void execFileSync("git", ["-c", "user.name=Ada", "-c", "user.email=ada@example.com", ...args], { cwd: origin, stdio: "pipe" });
    mkdirSync(origin, { recursive: true });
    q("init", "--quiet", "--initial-branch=main");
    for (let i = 0; i < 90; i++) put(origin, `src/part-${i % 9}/file-${i}.js`, `export const value${i} = ${i}\n`);
    for (let i = 0; i < 20; i++) put(origin, `old/legacy-${i}.js`, `module.exports = ${i}\n`);
    put(origin, "package.json", '{ "name": "shop", "version": "1.0.0", "dependencies": { "left-pad": "1.3.0" } }\n');
    put(origin, "package-lock.json", '{ "name": "shop", "lockfileVersion": 3, "packages": {} }\n');
    put(origin, ".gitignore", "node_modules/\n.env\noutputs/\n");
    put(origin, "README.md", "# The shop\n");
    q("add", ".");
    q("commit", "--quiet", "-m", "The shop");
    q("switch", "--quiet", "--create", "spring-sale");
    put(origin, "src/sale.js", "export const sale = 20\n");
    q("add", ".");
    q("commit", "--quiet", "-m", "The sale");
    q("switch", "--quiet", "main");
  }, 600_000);
  afterAll(async () => {
    for (const { hears } of ears) hears.end();
    await browser?.close();
  });

  const SHOP = "shop";
  let job = "";
  const idOf = (text: string): string => /job_[0-9a-hjkmnp-tv-z]{26}/.exec(text)?.[0] ?? "";

  step("nothing at all: the morning of an empty workspace", () => {}, { page: true, jobs: true });
  step("he clones a project with git on the MacBook", () => void execFileSync("git", ["clone", "--quiet", join(stack().runDir, "origin"), join(mac.spacePath, SHOP)], { env: mac.env(), stdio: "pipe" }), { page: true });
  step("the news of the new computer is seen: lunafold yes on both", async () => {
    for (const l of [mac, pc]) await does(l, "", "yes");
  });
  step("he edits three files and saves, and one of them on the PC a moment later", async () => {
    saves(mac.spacePath, `${SHOP}/src/part-1/file-1.js`, "export const value1 = 'one'\n");
    saves(mac.spacePath, `${SHOP}/src/part-2/file-2.js`, "export const value2 = 'two'\n");
    put(mac.spacePath, `${SHOP}/notes/idea.md`, "Less in spring\n");
    await sleep(4_000);
    saves(pc.spacePath, `${SHOP}/notes/idea.md`, "Less in spring, and in May\n");
  });
  step("he commits on the MacBook", () => {
    git(mac, SHOP, "add", ".");
    git(mac, SHOP, "commit", "--quiet", "-m", "One and two");
  });
  step("he switches the branch on the MacBook, and reads it on the PC", async () => {
    git(mac, SHOP, "switch", "--quiet", "spring-sale");
    await sleep(5_000);
    write(`  git status on the PC, 5 s later:\n${indent(git(pc, SHOP, "status", "--short", "--branch"))}`);
  });
  step("and back to main, with a commit on the PC", async () => {
    git(mac, SHOP, "switch", "--quiet", "main");
    await sleep(8_000);
    saves(pc.spacePath, `${SHOP}/README.md`, "# The shop\n\nOpen all year\n");
    git(pc, SHOP, "commit", "--quiet", "-am", "Open all year");
    write(`  git status on the PC:\n${indent(git(pc, SHOP, "status", "--short", "--branch"))}`);
  });
  step("npm install on the MacBook: 400 files in node_modules, which git ignores", () => {
    for (let i = 0; i < 400; i++) put(mac.spacePath, `${SHOP}/node_modules/pkg-${i % 40}/lib/file-${i}.js`, `module.exports = ${i}\n`);
    put(mac.spacePath, `${SHOP}/package-lock.json`, '{ "name": "shop", "lockfileVersion": 3, "packages": { "node_modules/left-pad": { "version": "1.3.0" } } }\n');
  });
  step("he makes a .env for the project on the MacBook", () => put(mac.spacePath, `${SHOP}/.env`, "API_KEY=first-value\nPORT=3000\n"), { page: true });
  step("he changes a value in the .env", () => put(mac.spacePath, `${SHOP}/.env`, "API_KEY=second-value\nPORT=3000\n"));
  step("lunafold run on the server, in a project with a .env: the first command ever", async () => {
    job = idOf(await does(mac, SHOP, "run", MACHINE_NAME, "--", "ls src | wc -l && echo tested > tested.txt"));
  }, { jobs: true, page: true });
  step("he lets the server use the values, and runs it again", async () => {
    write(indent(await mac.yesTo(/Everything that runs on \S+ can read them\./, "values", "allow", MACHINE_NAME)));
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "ls src | wc -l && echo tested > tested.txt");
  }, { jobs: true, page: true });
  step("he changes a value once more, now that the server may have it", () => put(mac.spacePath, `${SHOP}/.env`, "API_KEY=third-value\nPORT=3000\n"));
  step("he renames a file, and a folder", () => {
    renameSync(join(mac.spacePath, SHOP, "src/part-3/file-3.js"), join(mac.spacePath, SHOP, "src/part-3/three.js"));
    renameSync(join(mac.spacePath, SHOP, "src/part-4"), join(mac.spacePath, SHOP, "src/part-four"));
  });
  step("he deletes a folder with 20 files", () => rmSync(join(mac.spacePath, SHOP, "old"), { recursive: true }), { page: true });
  step("a command on the server with an output that git ignores, without --results", async () => {
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "mkdir -p outputs && echo model > outputs/model.bin && echo trained");
  }, { jobs: true });
  step("the same with --results", async () => {
    job = idOf(await does(mac, SHOP, "run", MACHINE_NAME, "--results", "outputs/", "--", "mkdir -p outputs && echo model2 > outputs/model.bin && echo trained"));
    await sleep(3_000);
    await does(mac, SHOP, "jobs", "read", job);
  }, { jobs: true, page: true });
  step("a command changes package-lock.json on the server", async () => {
    await does(mac, SHOP, "run", MACHINE_NAME, "--", `sed -i 's/shop/shop2/' package-lock.json && echo updated 1 package`);
  }, { jobs: true });
  step("he has read the line about the file that was put away, and types lunafold yes", async () => {
    await does(mac, "", "status");
    await does(mac, "", "yes");
    await sleep(3_000);
    await does(mac, "", "status");
  });
  step("a command on the server deletes one file and gives another one a new name", async () => {
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "rm src/part-1/file-1.js && mv src/part-2/file-2.js src/part-2/renamed.js && echo cleaned up");
  }, { jobs: true });
  step("a formatter on the server changes 12 files of the MacBook", async () => {
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "for f in src/part-5/*.js src/part-6/file-6.js src/part-6/file-15.js; do sed -i 's/$/;/' $f; done; echo formatted");
  }, { jobs: true, page: true });
  step("the formatter goes over all files", async () => {
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "find src -name '*.js' -exec sed -i 's/= /=  /' {} +; echo formatted");
  }, { jobs: true, page: true });
  step("two commands right after each other", async () => {
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "echo first > first.txt; echo first");
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "cat first.txt; echo second");
  }, { jobs: true });
  step("a command of 45 s runs, and he edits a file meanwhile", async () => {
    job = idOf(await does(mac, SHOP, "run", MACHINE_NAME, "--", "for i in 1 2 3; do echo step $i; sleep 15; done; cat notes/idea.md"));
    saves(mac.spacePath, `${SHOP}/notes/idea.md`, "Less in spring, in May, and on Sundays\n");
    await sleep(6_000);
    await does(mac, "", "status");
    await does(pc, "", "status");
    await does(mac, SHOP, "jobs");
    await does(mac, SHOP, "jobs", "read", job);
    write(`  the page while it runs:\n${indent(await pageSays())}`);
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "echo a second one while the first runs");
  }, { jobs: true });
  step("the MacBook closes for a while, he works on the PC, and opens it again", async () => {
    mac.daemon!.signal("SIGKILL");
    await mac.daemon!.wait();
    write(`  MacBook-Air, its program is not there, lunafold status:\n${indent(await typed(mac, "", "status"))}`);
    saves(pc.spacePath, `${SHOP}/src/part-7/file-7.js`, "export const value7 = 'seven'\n");
    put(pc.spacePath, `${SHOP}/notes/from-the-pc.md`, "Written on the PC\n");
    await sleep(8_000);
    write(`  the PC while the MacBook is closed:\n${indent(await typed(pc, "", "status"))}`);
    await does(pc, "", "machines");
    await mac.start();
  }, { page: true });
  step("the server is off for a while, he works on", async () => {
    await serverStops(stack());
    await sleep(3_000);
    saves(mac.spacePath, `${SHOP}/src/part-8/file-8.js`, "export const value8 = 'eight'\n");
    await sleep(5_000);
    await does(mac, "", "status");
    await does(mac, "", "machines");
    await does(mac, SHOP, "run", MACHINE_NAME, "--", "echo anybody there");
  }, { jobs: true, page: true });
  step("the server is on again", async () => {
    await serverIsUp(stack());
  }, { jobs: true, page: true });
  step("a real conflict: both computers change the same lines while one has no line", async () => {
    await mac.stop();
    saves(mac.spacePath, `${SHOP}/notes/idea.md`, "The MacBook's sentence\n");
    saves(pc.spacePath, `${SHOP}/notes/idea.md`, "The PC's sentence\n");
    await sleep(6_000);
    await mac.start();
  }, { page: true });
  step("he keeps one and deletes the other", () => {
    const notes = join(mac.spacePath, SHOP, "notes");
    const copy = readdirSync(notes).find((n) => n.includes("conflict"));
    write(`  the folder: ${readdirSync(notes).join(", ")}`);
    if (copy !== undefined) rmSync(join(notes, copy));
  });
  step("the same file is saved on both computers in the same second", () => {
    saves(mac.spacePath, `${SHOP}/README.md`, "# The shop of the MacBook\n");
    saves(pc.spacePath, `${SHOP}/README.md`, "# The shop of the PC\n");
  });
  step("he cleans up, and looks around at the end of the week", async () => {
    for (const name of readdirSync(join(mac.spacePath, SHOP)).filter((n) => n.includes("conflict"))) rmSync(join(mac.spacePath, SHOP, name));
    await sleep(5_000);
    await does(mac, "", "machines");
    await does(mac, "", "projects");
    await does(mac, SHOP, "history", "README.md");
    await does(mac, "", "doctor");
    await does(mac, "", "yes");
    await does(mac, "", "help");
    const agent = await McpClient.start(mac, join(mac.spacePath, SHOP));
    write(`  an agent asks for the machines:\n${indent((await agent.call("machines")).text)}`);
    write(`  an agent asks for the jobs:\n${indent((await agent.call("jobs")).text)}`);
    await agent.close();
  }, { jobs: true, page: true });
});
