// The page of the hub opens from a computer (contracts/auth.md §13.1), with the real program, a real hub with the signed list and
// a real Chromium with a virtual authenticator: `lunafold open` asks for the owner's yes, asks the hub for a code and gives it to
// the browser alone, and the browser makes its passkey with it. In the browser's place stands a program that writes down what it
// was told to open, and the test opens that. Only on Linux: a Mac has the address from a program of the system, which no
// stand-in replaces. Its command and the click at the icon are held by app/internal/runtime/cli/openpage_test.go.
import { createHash, X509Certificate } from "node:crypto";
import { chmodSync, existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { delimiter, dirname, join } from "node:path";
import { chromium, type Browser, type BrowserContext, type Page } from "playwright-core";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { LAPTOP_NAME, MACHINE_NAME, startStack } from "../src/stack.ts";
import { Terminal } from "../src/terminal.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const LINUX = process.platform === "linux";
if (gate.binaries === null) it.skip(`the page of the hub waits for: ${gate.missing.join("; ")}`, () => {});
else if (!LINUX) it.skip("the page of the hub opens here in a browser that a test cannot replace", () => {});

const SECOND = "Desk";
const CODE = /lfs_[A-Za-z0-9_-]{43}/;

/** This computer's browser: what it was told to open, in the order. A file that sends it on counts as where it sends it. */
class ToldBrowser {
  constructor(private readonly l: Laptop) {}
  private get log(): string {
    return join(this.l.o.dir, "opened.log");
  }
  get opened(): string[] {
    return existsSync(this.log) ? readFileSync(this.log, "utf8").split("\n").filter((x) => x !== "") : [];
  }
  /** On the PATH of the whole computer, and a screen for it. */
  static make(l: Laptop): ToldBrowser {
    const bin = join(l.o.dir, "browser");
    mkdirSync(bin, { recursive: true });
    const it = new ToldBrowser(l);
    writeFileSync(join(bin, "xdg-open"), `#!/bin/sh\ncase "$1" in /*) sed -n 's/.*url=\\([^"]*\\)".*/\\1/p' "$1" ;; *) echo "$1" ;; esac >> '${it.log}'\n`);
    chmodSync(join(bin, "xdg-open"), 0o755);
    l.o.env = { ...l.o.env, DISPLAY: ":77", PATH: [bin, l.env().PATH].join(delimiter) };
    return it;
  }
  next(count: number): Promise<string> {
    return waitFor(`page ${count} in the browser`, () => this.opened[count - 1]?.replaceAll("&amp;", "&"), { timeoutMs: 60_000 });
  }
}

describe.skipIf(gate.binaries === null || !LINUX)("the page of the hub, opened by a computer", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off" }));
  let first: Laptop;
  let second: Laptop;
  let told: Record<"first" | "second", ToldBrowser>;
  let browser: Browser;
  let owner: BrowserContext;
  /** All that the programs said to somebody. */
  let said = "";

  beforeAll(async () => {
    const s = stack();
    first = s.laptop!;
    second = await s.addLaptop(SECOND);
    told = { first: ToldBrowser.make(first), second: ToldBrowser.make(second) };
    // The harness signs in as a phone, and in the launch nobody has a passkey after the setup.
    await s.phone.stepUp();
    await s.phone.web("DELETE", `/v1/passkeys/${(await s.phone.me()).passkeyId}?force=1`);
    const spki = new X509Certificate(readFileSync(s.certs.certPath)).publicKey.export({ type: "spki", format: "der" });
    browser = await chromium.launch({ headless: true, args: [`--ignore-certificate-errors-spki-list=${createHash("sha256").update(spki).digest("base64")}`] });
  });
  afterAll(() => browser?.close());

  /** A browser on a computer, whose passkeys are its own. */
  const profile = async (): Promise<BrowserContext> => browser.newContext({ serviceWorkers: "block" });
  const tab = async (context: BrowserContext, credentials: object[] = []): Promise<{ page: Page; made: () => Promise<object[]> }> => {
    const page = await context.newPage();
    page.setDefaultTimeout(30_000);
    const cdp = await context.newCDPSession(page);
    await cdp.send("WebAuthn.enable", { enableUI: false });
    const { authenticatorId } = await cdp.send("WebAuthn.addVirtualAuthenticator", {
      options: { protocol: "ctap2", transport: "internal", hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
    });
    for (const credential of credentials) await cdp.send("WebAuthn.addCredential", { authenticatorId, credential: credential as never });
    return { page, made: async () => (await cdp.send("WebAuthn.getCredentials", { authenticatorId })).credentials };
  };
  /** The person types `lunafold <args>` at the computer and says yes. Answers when the command has ended. */
  const opens = async (l: Laptop, ...args: string[]): Promise<{ ends: Promise<void> }> => {
    const terminal = new Terminal(join(l.o.dir, "typed", "open"), null);
    const spec = terminal.run({ command: l.program, args, env: l.env(), cwd: l.home, logFile: `${l.o.logFile}.typed` });
    delete spec.env.SSH_CONNECTION; // the person sits at the computer
    const process = new ManagedProcess("lunafold open", spec);
    terminal.runs = () => process.running;
    await terminal.saysYes(/Let a browser on this computer make a passkey for your page\?/);
    await terminal.sees(/Your page opens in your browser\./);
    const ends = process.waitFor(90_000).then((exit) => {
      said += terminal.screen;
      expect(exit?.code, terminal.screen).toBe(0);
    });
    ends.catch(() => {}); // awaited by the test
    return { ends };
  };
  const seesTheMachines = async (page: Page): Promise<void> => {
    for (const name of [LAPTOP_NAME, SECOND, MACHINE_NAME]) await page.getByText(name).first().waitFor();
    expect(new URL(page.url()).hash).not.toContain("lfs_");
  };
  const passkeys = async (): Promise<number> => ((await stack().phone.bearer<{ passkeys: unknown[] }>(stack().boot.admin.token, "GET", "/v1/passkeys")).body.passkeys.length);

  let firstKey: object[] = [];
  let hers: Page; // signed in with the passkey that the second computer's code made

  it("nobody but a computer of the list gets a code, and an agent's shell none at all", async () => {
    const s = stack();
    const asks = async (token: string): Promise<number> => (await s.phone.bearer(token, "POST", "/v1/setup-codes", {}, [401, 403])).status;
    expect(await asks(s.machine.token)).toBe(403);
    expect(await asks(`lfd_${"A".repeat(43)}`)).toBe(401);
    for (const args of [["open"], ["open", "--new"]]) {
      const r = await first.cli(...args); // without a terminal
      said += r.stdout + r.stderr;
      expect([r.code, r.stderr]).toEqual([2, expect.stringContaining(`this needs your yes. Run it in a terminal of your own: lunafold ${args.join(" ")}`)]);
    }
    expect(told.first.opened).toEqual([]);
  });

  it("the first computer opens the page, and its browser makes the first passkey and sees the machines", async () => {
    const { ends } = await opens(first, "open");
    const link = await told.first.next(1);
    expect(link).toMatch(new RegExp(`^${stack().router.url}/setup#code=${CODE.source}$`));
    owner = await profile();
    const { page, made } = await tab(owner);
    await page.goto(link);
    await page.getByRole("heading", { name: "Set up Lunafold" }).waitFor();
    await page.getByRole("button", { name: /^Use ./ }).click();
    await seesTheMachines(page);
    await ends; // it saw the passkey, and took its file away
    expect(readdirSync(first.home).filter((n) => n.startsWith("lunafold-page-"))).toEqual([]);
    expect(await passkeys()).toBe(1);
    firstKey = await made();
    expect(firstKey).toHaveLength(1);
    await page.close();
  });

  it("the next time it opens the plain page without a question, and the browser is in", async () => {
    const r = await first.cli("open");
    said += r.stdout + r.stderr;
    expect(r.code).toBe(0);
    expect(r.stdout.split("\n")).toEqual([
      `Your page opens in your browser: ${stack().router.url}/`,
      expect.stringMatching(/^Newest passkey: .+, made .*\d\d:\d\d\. Not yours\? Delete it on the page: Settings, Passkeys\.$/),
      "Does this browser have no passkey yet? lunafold open --new",
      "",
    ]);
    const link = await told.first.next(2);
    expect(link).toBe(`${stack().router.url}/`);
    const { page } = await tab(owner, firstKey);
    await page.goto(link);
    await seesTheMachines(page);
    await page.close();
  });

  it("the browser of a second computer signs in with the first passkey, or makes its own", async () => {
    const { ends } = await opens(second, "open", "--new");
    const link = await told.second.next(1);
    expect(link).toMatch(new RegExp(`^${stack().router.url}/setup#code=${CODE.source}&has=passkey$`));
    // The person has the first passkey here too, as a password manager brings it: the code is not needed.
    const signs = await tab(await profile(), firstKey);
    await signs.page.goto(link);
    await signs.page.getByRole("button", { name: /^Sign in with ./ }).click();
    await seesTheMachines(signs.page);
    firstKey = await signs.made(); // the key counts its uses, and the hub takes no lower count
    expect(await passkeys()).toBe(1);
    // Another browser of this computer has none.
    const makes = await tab(await profile());
    await makes.page.goto(link);
    await makes.page.getByRole("button", { name: "Make a passkey for this browser" }).click();
    await seesTheMachines(makes.page);
    await ends;
    expect(await passkeys()).toBe(2);
    hers = makes.page;
    // The link is used up.
    const late = await tab(await profile());
    await late.page.goto(link);
    await late.page.getByRole("button", { name: "Make a passkey for this browser" }).click();
    await late.page.getByText("This code was used already, or it ran out.").waitFor();
    expect(await passkeys()).toBe(2);
  });

  it("a computer that is removed takes the passkeys that it made with it; the first one stays, and its browser signs in again", async () => {
    await first.yesTo(/It gets nothing new, and nothing that it sends counts any more\./, "remove", SECOND);
    expect(await passkeys()).toBe(1);
    await hers.reload();
    await hers.getByRole("button", { name: /^Sign in with ./ }).waitFor();
    const { page } = await tab(owner, firstKey);
    await page.goto(`${stack().router.url}/`);
    await page.getByRole("button", { name: /^Sign in with ./ }).click(); // every sign-in ended with that computer (auth.md §13.1)
    await page.getByText(MACHINE_NAME).first().waitFor();
  });

  it("no code stands in what the programs said or wrote down", async () => {
    const files = [dirname(first.o.logFile), ...[first, second].map((l) => join(l.home, ".lunafold", "logs"))].flatMap((dir) =>
      readdirSync(dir, { withFileTypes: true }).filter((f) => f.isFile() && !f.name.startsWith("router")).map((f) => join(dir, f.name)));
    expect(files.length).toBeGreaterThan(3);
    for (const text of [said, ...files.map((f) => readFileSync(f, "utf8"))]) expect(text).not.toMatch(CODE);
  });
});
