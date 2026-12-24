// A stand-in for wrangler 4.175.0 as a real process: its words, its exit statuses, and the place where it keeps a login. It
// talks to nobody. A test copies it into a folder of its own, says in `plan.json` beside it how the calls of each command go
// ({"login": ["denied", "allow"]}: the first one is refused, the second one works), and reads what was asked of it in
// `calls.jsonl`. Neither comes from the environment, because setup hands only a short list of variables on. `hub` in the
// plan is the address of a test that takes an upload, or new secrets, and runs the hub (test/clean): it answers with the
// hub's addresses.
import { spawn } from "node:child_process";
import { appendFileSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

const here = dirname(process.argv[1]);
const args = process.argv.slice(2);
const [command] = args;
const { env } = process;

// Setup asks for it before every use: it is no call that a test looks for.
if (command === "--version") {
  process.stdout.write("4.175.0\n");
  process.exit(0);
}

const text = (path) => (existsSync(path) ? readFileSync(path, "utf8") : "");
const calls = join(here, "calls.jsonl");
const before = text(calls).split("\n").filter((line) => line !== "" && JSON.parse(line).args?.[0] === command).length;
const plan = JSON.parse(text(join(here, "plan.json")) || "{}");
const does = plan[command]?.[before] ?? "works";
const note = (what) => appendFileSync(calls, `${JSON.stringify(what)}\n`);
note({ args, env, cwd: process.cwd(), pid: process.pid });

const say = (line) => process.stdout.write(`${line}\n`);
/** What the test at `plan.hub` answers. */
const tell = async (what) => (await fetch(plan.hub, { method: "POST", body: JSON.stringify(what) })).json();
const fail = (message, status = 1) => {
  const home = env.HOME ?? "";
  process.stderr.write(
    `\u001b[31m✘ \u001b[41;31m[\u001b[41;97mERROR\u001b[41;31m]\u001b[0m \u001b[1m${message}\u001b[0m\n\n\n🪵  Logs were written to "${home}/.wrangler/logs/wrangler-1.log"\n`,
  );
  process.exitCode = status;
};
/** Another program under this one, started as the real one starts its own. It does not end when it is asked to. */
const hang = async () => {
  const code = 'process.on("SIGTERM", () => undefined); process.stdout.write("."); setInterval(() => undefined, 1000)';
  const child = spawn(process.execPath, [...process.execArgv, "-e", code], { stdio: ["inherit", "pipe", "ignore"] });
  await new Promise((resolve) => child.stdout.once("data", resolve));
  note({ child: child.pid });
  await new Promise(() => undefined);
};

/** ~/.wrangler where that is a folder already, else the place that XDG names, else the system's. */
const settings = existsSync(join(env.HOME, ".wrangler"))
  ? join(env.HOME, ".wrangler")
  : join(env.XDG_CONFIG_HOME || join(env.HOME, process.platform === "darwin" ? "Library/Preferences" : ".config"), ".wrangler");
const file = join(settings, "config", "default.toml");
const login = /oauth_token = "(.+)"/.exec(text(file))?.[1];

const commands = {
  async login() {
    const device = args.includes("--device");
    const scopes = args.slice(args.indexOf("--scopes") + 1);
    if (device) {
      say("Attempting to login via OAuth Device Authorization Grant...");
      say("To authorize Wrangler, please visit:\n\n  https://dash.cloudflare.com/oauth2/device\n\nand enter the code:\n\n  WXYZ-1234\n\nYou have 5 minutes to approve this request.");
    } else {
      say("Attempting to login via OAuth...");
      const link = `https://dash.cloudflare.com/oauth2/auth?response_type=code&client_id=stand-in&redirect_uri=http%3A%2F%2Flocalhost%3A8976%2Foauth%2Fcallback&scope=${encodeURIComponent([...scopes, "offline_access"].join(" "))}&state=s-1`;
      const line = `Visit this link to authenticate: ${link}\n`;
      if (does === "in pieces") {
        process.stdout.write(line.slice(0, 90));
        await sleep(400);
        process.stdout.write(line.slice(90));
      } else process.stdout.write(line);
    }
    const ends = {
      denied: () =>
        fail("Error: Consent denied. You must grant consent to Wrangler in order to login.\nIf you don't want to do this consider passing an API token via the `CLOUDFLARE_API_TOKEN` environment variable"),
      timeout: () => fail("Timed out waiting for authorization code, please try again."),
      expired: () => fail("Device code expired before the request was approved. Please run `wrangler login` again."),
      "gave up": () => fail("Gave up waiting for device authorization after 300 seconds."),
      port: () =>
        fail("The OAuth callback server could not bind to localhost:8976 because the port is already in use. Stop the process using that port or pass a different `--callback-port`."),
      odd: () => fail("A request to the Cloudflare API (/oauth2/token) failed.\n\n  the login of sam@example.com is not ready [code: 1234]\n\n  If you think this is a bug, please open an issue at: https://github.com/cloudflare/workers-sdk/issues/new/choose", 7),
      silent: () => void (process.exitCode = 3),
      hang,
    };
    // It finds out at once that its port is in use; for everything else the person takes a while.
    if (does !== "port") await sleep(500);
    if (ends[does] !== undefined) return ends[does]();
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, `oauth_token = "cf-oauth-standin-${before + 1}"\nrefresh_token = "cf-refresh-standin-${before + 1}"\nscopes = ${JSON.stringify(scopes)}\n`, { mode: 0o600 });
    say("Successfully logged in.");
  },

  whoami() {
    if (env.CLOUDFLARE_API_TOKEN !== undefined) {
      if (does === "refused") return fail("A request to the Cloudflare API (/accounts) failed.\n\n  Invalid access token [code: 9109]");
      if (does === "no list") return fail("Failed to automatically retrieve account IDs for the logged in user.\nIn a non-interactive environment, it is mandatory to specify an account ID");
      return say(JSON.stringify({ loggedIn: true, authType: "User API Token", accounts: [{ id: "a".repeat(32), name: "Acme" }] }));
    }
    if (login === undefined) {
      say(JSON.stringify({ loggedIn: false }));
      process.exitCode = 1;
      return undefined;
    }
    const tokenPermissions = JSON.parse(/scopes = (.+)/.exec(text(file))?.[1] ?? "[]");
    return say(JSON.stringify({ loggedIn: true, authType: "OAuth Token", email: "sam@example.com", accounts: [{ id: "a".repeat(32), name: "Acme" }], tokenPermissions }));
  },

  auth() {
    if (does === "leaks") return fail(`something broke with ${login}`, 5);
    if (login === undefined) return fail("Not logged in. Please run `wrangler login` to authenticate.");
    return say(JSON.stringify({ type: "oauth", token: login }));
  },

  logout() {
    if (login === undefined) return say("Not logged in, exiting...");
    // Without an answer it stops before it deletes its file.
    if (does === "offline") return fail("fetch failed");
    rmSync(file);
    return say("Successfully logged out.");
  },

  async deploy() {
    if (login === undefined && env.CLOUDFLARE_API_TOKEN === undefined) return fail("Not logged in.");
    if (does === "refused") return fail("A request to the Cloudflare API (/accounts/a/workers/scripts/lunafold) failed.\n\n  Your upload is too big [code: 10027]\n\n  If you think this is a bug, please open an issue at: https://github.com/cloudflare/workers-sdk/issues/new/choose");
    const after = (name) => (args.includes(name) ? args[args.indexOf(name) + 1] : null);
    const secrets = JSON.parse(text(after("--secrets-file") ?? "") || "{}");
    const targets = plan.hub === undefined ? ["https://lunafold.sam.workers.dev"] : await tell({ config: after("--config"), secrets });
    writeFileSync(env.WRANGLER_OUTPUT_FILE_PATH, `${JSON.stringify({ type: "deploy", version_id: "v-1", targets })}\n`);
    return say("Uploaded lunafold");
  },

  /** `secret bulk --name <hub>`: the new values come in on stdin, null for one that goes. */
  async secret() {
    if (login === undefined && env.CLOUDFLARE_API_TOKEN === undefined) return fail("Not logged in.");
    await tell({ name: args[args.indexOf("--name") + 1], secrets: JSON.parse(readFileSync(0, "utf8")) });
    return say("Finished processing secrets file");
  },
};

if (command !== "whoami" && command !== "auth") say("\n ⛅️ wrangler 4.175.0\n────────────────────");
await commands[command]();
