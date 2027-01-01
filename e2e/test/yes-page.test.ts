// The page for the owner's yes on his own computer (contracts/trust.md §13) in a real Chromium: a passkey of a virtual
// authenticator, then a browser without one, which leaves the password. The program's side is TestInABrowser in
// app/internal/runtime/yes, which checks each signature as another machine does.
import { spawn } from "node:child_process";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { join } from "node:path";
import { chromium, webkit } from "playwright-core";
import { expect, it } from "vitest";
import { REPO_ROOT } from "../src/paths.ts";

const CODE = "0W3G-E1R7-0W3G-E1R7-0W3G-E1R7-0W3G-E1R7";

/** The program with its questions: a code, then for each kind a key and a yes with it, then a no. */
function start(kinds: string) {
  const program = spawn("go", ["test", "-count=1", "-timeout=5m", "-run", "^TestInABrowser$", "-v", "./internal/runtime/yes/"], {
    cwd: join(REPO_ROOT, "app"),
    env: { ...process.env, LUNAFOLD_YES_IN_A_BROWSER: kinds },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let output = "";
  program.stdout.on("data", (d) => (output += String(d)));
  program.stderr.on("data", (d) => (output += String(d)));
  const ended = new Promise<number | null>((resolve) => program.on("exit", resolve));
  const said = async (words: RegExp) => {
    await expect.poll(() => output, { timeout: 150_000, interval: 50 }).toMatch(words);
    return words.exec(output)!;
  };
  return { program, ended, said, output: () => output };
}

it("asks for the finger, and for a password where the browser has none", async () => {
  const { program, ended, said, output } = start("passkey password");
  const browser = await chromium.launch({ headless: true });
  try {
    const address = (await said(/^@ page (\S+)$/m))[1]!;
    const context = await browser.newContext({ acceptDownloads: true });
    const page = await context.newPage();
    page.setDefaultTimeout(30_000);
    const wrong: string[] = [];
    page.on("pageerror", (e) => wrong.push(String(e)));
    page.on("console", (m) => m.type() === "error" && !m.text().includes("403") && wrong.push(m.text()));
    const cdp = await context.newCDPSession(page);
    await cdp.send("WebAuthn.enable", { enableUI: false });
    const { authenticatorId } = await cdp.send("WebAuthn.addVirtualAuthenticator", {
      options: { protocol: "ctap2", transport: "internal", hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
    });
    const title = (words: string) => page.getByRole("heading", { name: words, exact: true }).waitFor();
    const press = (words: string) => page.getByRole("button", { name: words, exact: true }).click();

    await page.goto(address);
    await title("This is your recovery code");
    expect(await page.locator("#code").textContent()).toBe(CODE);
    const [download] = await Promise.all([page.waitForEvent("download"), press("Save as a file")]);
    expect(readFileSync(await download.path(), "utf8")).toBe(`Lunafold recovery code\n${CODE}\n\nOnly the window that Lunafold opens here asks for this code. Its address begins with localhost.\n`);
    await press("I saved it");

    await title("Choose your yes on this computer");
    expect(await page.getByText(CODE).count()).toBe(0);
    await press("Use your fingerprint or your Mac's password");
    await said(/^@ made passkey$/m);
    await title("Remove My PC?");
    await page.getByText("The files that it has stay on it.").waitFor();
    // A finger that is not the person's says no, and a second try works.
    await cdp.send("WebAuthn.setUserVerified", { authenticatorId, isUserVerified: false });
    await press("Remove My PC");
    await page.getByText("Your computer did not say that it is you. Nothing was changed.").waitFor();
    expect(await page.locator("#address").textContent()).toBe(address);
    await cdp.send("WebAuthn.setUserVerified", { authenticatorId, isUserVerified: true });
    await press("Remove My PC");
    await said(/^@ yes passkey$/m);

    await title("Choose your yes on this computer");
    await cdp.send("WebAuthn.removeVirtualAuthenticator", { authenticatorId });
    await press("Use your fingerprint or your Mac's password");
    await title("Choose a password for your yes on this computer");
    await page.getByText("This browser cannot ask for your finger").waitFor();
    const fields = page.locator("input[type=password]");
    await fields.nth(0).fill("four words are good");
    await fields.nth(1).fill("four words are goof");
    await press("Use this password");
    await page.getByText("The two are not the same. Try again.").waitFor();
    await fields.nth(0).fill("four words are good");
    await fields.nth(1).fill("four words are good");
    await fields.nth(1).press("Enter");
    await said(/^@ made password$/m);
    await title("Remove My PC?");
    await fields.nth(0).fill("not the password");
    await press("Remove My PC");
    await page.getByText("This is not the password for your yes.").waitFor();
    await fields.nth(0).fill("four words are good");
    await press("Remove My PC");
    await said(/^@ yes password$/m);

    await expect.poll(() => page.locator("input[type=password]").inputValue()).toBe("");
    // The last sentence is slow on its way to the page, and the program is gone by then.
    await page.route("**/next", async (route) => {
      const got = await route.fetch().catch(() => null);
      if (got === null) return route.abort("connectionrefused");
      if ((await got.text()).includes("My PC stays.")) await new Promise((r) => setTimeout(r, 2_000));
      await route.fulfill({ response: got });
    });
    await press("Keep it");
    await title("My PC stays.");
    await page.getByText("You can close it.").waitFor();
    expect(wrong.filter((w) => !w.includes("ERR_CONNECTION_REFUSED"))).toEqual([]);
    expect(await ended, output()).toBe(0);
    expect(output()).not.toContain("four words");
  } finally {
    await browser.close();
    program.kill();
  }
});

it("takes a password in WebKit, which has no passkey of the system here", async () => {
  const { program, ended, said, output } = start("password");
  const browser = await webkit.launch({ headless: true });
  try {
    const page = await browser.newPage();
    page.setDefaultTimeout(30_000);
    const press = (words: string) => page.getByRole("button", { name: words, exact: true }).click();
    const fields = page.locator("input[type=password]");
    await page.goto((await said(/^@ page (\S+)$/m))[1]!);
    await press("I saved it");
    await press("Use your fingerprint or your Mac's password");
    await page.getByText("This browser cannot ask for your finger").waitFor();
    await fields.nth(0).fill("four words are good");
    await fields.nth(1).fill("four words are good");
    await press("Use this password");
    await said(/^@ made password$/m);
    await page.getByRole("heading", { name: "Remove My PC?", exact: true }).waitFor();
    await fields.nth(0).fill("four words are good");
    await fields.nth(0).press("Enter");
    await said(/^@ yes password$/m);
    await press("Keep it");
    await page.getByRole("heading", { name: "My PC stays.", exact: true }).waitFor();
    expect(await ended, output()).toBe(0);
  } finally {
    await browser.close();
    program.kill();
  }
});

// Another user of this computer can see which port the page has, wait until the program has ended, and answer there in its name.
it("gives another program that gets its port nothing that was typed", async () => {
  const { program, said } = start("over");
  const browser = await chromium.launch({ headless: true });
  const got: string[] = [];
  const servers = ["127.0.0.1", "::1"].map((host) => ({
    host,
    server: createServer(async (r, w) => {
      let body = "";
      for await (const part of r) body += String(part);
      got.push(`${r.method} ${r.url!.split("/").at(-1)} ${body}`);
      w.setHeader("Content-Type", "application/json");
      w.end(r.url!.endsWith("/next") ? JSON.stringify({ id: "q2", title: "Your password once more", lines: [], field: "Password", buttons: [{ do: "0", text: "Go on", need: "password" }] }) : "{}");
    }),
  }));
  try {
    const address = (await said(/^@ page (\S+)$/m))[1]!;
    const page = await browser.newPage();
    page.setDefaultTimeout(30_000);
    await page.goto(address);
    await page.getByRole("heading", { name: "Remove My PC?", exact: true }).waitFor();
    const field = page.locator("input[type=password]");
    await field.fill("four words are good");
    const taken = servers.map(({ host, server }) => new Promise<void>((resolve) => {
      const listen = () => void server.listen({ port: Number(new URL(address).port), host, ipv6Only: host === "::1" });
      server.on("error", () => setTimeout(listen, 1));
      server.on("listening", () => resolve());
      listen();
    }));
    await said(/^@ over$/m);
    await Promise.all(taken);
    await page.getByRole("heading", { name: "This page is over. Nothing was changed.", exact: true }).waitFor();
    expect([await field.count(), await page.getByRole("button").count()]).toEqual([0, 0]);
    const asked = got.length;
    await new Promise((r) => setTimeout(r, 2_500));
    expect(got.length, "it goes on asking").toBe(asked);
    expect(got.join("\n")).not.toContain("four words");
  } finally {
    await browser.close();
    for (const { server } of servers) server.close();
    program.kill();
  }
});
