// Everything that talks to Cloudflare for the hub's run (docs/integration/real-machines.md). It works in one account, the
// one that the person named, and changes nothing there but the three things that carry this run's own name: a Worker, a
// bucket and, in an account without one, the workers.dev name. The sign-in lives in a folder of its own, so the person's
// other sign-ins stay as they are.
import { spawn } from "node:child_process";
import { lookup, Resolver, resolveNs } from "node:dns/promises";
import { existsSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { NAME, say, Stopped } from "./common.ts";
import { WRANGLER, wranglerEnv } from "./here.ts";

/** Where Cloudflare is. The tests put a stand-in here. */
export interface Place {
  wrangler: string[];
  /** More words for `wrangler login`. */
  login?: string[];
  api: string;
  /** Between two looks at Cloudflare's own count, which comes some minutes late. */
  countMs: number;
  /** Whether the internet knows this workers.dev address yet. */
  knows: (host: string) => Promise<boolean>;
}
export const CLOUDFLARE: Place = { wrangler: [process.execPath, WRANGLER], api: "https://api.cloudflare.com/client/v4", countMs: 90_000, knows };

/**
 * Asks the name server of workers.dev itself. The computer's own DNS can keep a "no" for half an hour, so a new address
 * that was asked for a minute too early would seem to be gone for that long.
 */
async function knows(host: string): Promise<boolean> {
  try {
    const [server] = await resolveNs("workers.dev");
    const dns = new Resolver();
    dns.setServers([(await lookup(server!)).address]);
    return (await dns.resolve4(host)).length > 0;
  } catch {
    return false;
  }
}

/** The only names that this run ever makes or removes. */
export const OWN_NAME = /^lunafold-test-[a-z0-9]{6}$/;

export interface Account {
  id: string;
  name: string;
}

class ApiError extends Stopped {
  readonly status: number;
  readonly code: number | null;

  constructor(what: string, status: number, code: number | null, message: string) {
    super(`${what}: ${message}${code === null ? "" : ` (${code})`}`);
    this.status = status;
    this.code = code;
  }
}

/** Cloudflare's codes that are an answer and not a fault. */
const NO_R2 = 10042;
const NO_SUCH = [10006, 10007, 10090];
/** The plan with a price for Workers, as https://api.cloudflare.com/client/v4/billing/rate_plans/workers_paid names it. */
const PAID = "WORKERS_PAID";

/** What an account can hold, and where Cloudflare lists it. */
const THINGS: [string, (id: string) => string][] = [
  ["Worker", (id) => `/accounts/${id}/workers/scripts`],
  ["R2 bucket", (id) => `/accounts/${id}/r2/buckets`],
  ["D1 database", (id) => `/accounts/${id}/d1/database`],
  ["KV namespace", (id) => `/accounts/${id}/storage/kv/namespaces`],
  ["Pages project", (id) => `/accounts/${id}/pages/projects`],
  ["domain", (id) => `/zones?account.id=${id}`],
];

export class Cloudflare {
  readonly home: string;
  private readonly place: Place;
  private token: string | null = null;

  constructor(home: string, place: Place = CLOUDFLARE) {
    this.home = home;
    this.place = place;
  }

  // ---- The sign-in ----

  /** The accounts that this run's sign-in sees. Opens Cloudflare's page in the browser when there is no sign-in yet. */
  async signIn(): Promise<Account[]> {
    let accounts = await this.whoami();
    if (accounts === null) {
      say("Sign in to Cloudflare in the browser window that opens now, with the test account, and choose Allow.");
      await this.wrangler(["login", ...(this.place.login ?? [])], { show: true });
      accounts = await this.whoami();
    }
    if (accounts === null) throw new Stopped("the sign-in to Cloudflare did not finish. Run the same command again");
    return accounts;
  }

  /** Ends the sign-in and forgets it, so that the next one opens the browser again. */
  async signOut(): Promise<void> {
    if (existsSync(this.home)) await this.wrangler(["logout"]).catch(() => undefined);
    rmSync(this.home, { recursive: true, force: true });
  }

  private async whoami(): Promise<Account[] | null> {
    const who = json(await this.wrangler(["whoami", "--json"], { mayFail: true })) as { loggedIn?: boolean; accounts?: Account[] } | null;
    return who?.loggedIn === true ? (who.accounts ?? []) : null;
  }

  /** Runs wrangler with this run's own sign-in and returns what it printed. */
  private async wrangler(args: string[], o: { show?: boolean; mayFail?: boolean; env?: Record<string, string>; cwd?: string } = {}): Promise<string> {
    const [command, ...first] = this.place.wrangler as [string, ...string[]];
    const env = { ...wranglerEnv(this.home), ...o.env };
    const stream = o.show === true ? "inherit" : "pipe";
    return new Promise((resolve, reject) => {
      const child = spawn(command, [...first, ...args], { env, cwd: o.cwd ?? this.home, stdio: ["ignore", stream, stream] });
      let out = "";
      let errors = "";
      child.stdout?.on("data", (c: Buffer) => (out += c.toString("utf8")));
      child.stderr?.on("data", (c: Buffer) => (errors += c.toString("utf8")));
      child.on("error", reject);
      child.on("close", (code) => {
        if (code === 0 || o.mayFail === true) resolve(out);
        else reject(new Stopped(`wrangler ${args[0]} failed.\n${`${out}\n${errors}`.trim().split("\n").slice(-15).join("\n")}`));
      });
    });
  }

  // ---- The API ----

  private async call<T>(method: string, path: string, body?: unknown): Promise<T> {
    for (let attempt = 1; ; attempt++) {
      if (this.token === null) {
        // wrangler makes a new one by itself when the old one has ended.
        const token = (json(await this.wrangler(["auth", "token", "--json"])) as { token?: string } | null)?.token;
        if (token === undefined) throw new Stopped("wrangler gave no Cloudflare token");
        this.token = token;
      }
      let status = 0;
      let answer: { success?: boolean; result?: unknown; errors?: { code?: number; message?: string }[]; data?: unknown } = {};
      try {
        const init: RequestInit = { method, headers: { ...NAME, authorization: `Bearer ${this.token}`, "content-type": "application/json" }, signal: AbortSignal.timeout(60_000) };
        if (body !== undefined) init.body = JSON.stringify(body);
        const res = await fetch(`${this.place.api}${path}`, init);
        status = res.status;
        answer = JSON.parse((await res.text()) || "{}") as typeof answer;
      } catch (err) {
        answer = { errors: [{ message: String((err as Error).message) }] };
      }
      if (status >= 200 && status < 300 && answer.success !== false) return (answer.data ?? answer.result ?? null) as T;
      if (status === 401 && attempt === 1) {
        this.token = null;
        continue;
      }
      if ((status === 0 || status === 429 || status >= 500) && attempt < 4) {
        await new Promise((r) => setTimeout(r, attempt * 2_000));
        continue;
      }
      const first = answer.errors?.[0];
      throw new ApiError(`Cloudflare, ${method} ${path.split("?")[0]!.replace(/[0-9a-f]{32}/g, "<account>")}`, status, first?.code ?? null, first?.message ?? `HTTP ${status}`);
    }
  }

  private async names(path: string): Promise<string[]> {
    const got = await this.call<unknown>("GET", path);
    const list = Array.isArray(got) ? got : ((got as { buckets?: unknown[] } | null)?.buckets ?? []);
    return (list as { id?: string; name?: string; title?: string }[]).map((x) => x.name ?? x.title ?? x.id ?? "?");
  }

  // ---- Looking: nothing is changed ----

  /** What the account holds, as "Worker blog", and whether R2 is on. */
  async holds(id: string): Promise<{ things: string[]; r2: boolean }> {
    const things: string[] = [];
    let r2 = true;
    for (const [what, path] of THINGS) {
      try {
        things.push(...(await this.names(path(id))).map((name) => `${what} ${name}`));
      } catch (err) {
        if (!(err instanceof ApiError) || err.code !== NO_R2) throw new Stopped(`Cloudflare did not say whether the account has a ${what}, so I cannot be sure that it is empty. ${(err as Error).message}`);
        r2 = false;
      }
    }
    return { things, r2 };
  }

  /** The names of what the account pays for. Null when Cloudflare does not say. */
  async paysFor(id: string): Promise<string[] | null> {
    interface Subscription {
      state?: string;
      price?: number;
      rate_plan?: { id?: string; public_name?: string };
    }
    let all: Subscription[];
    try {
      all = await this.call<Subscription[]>("GET", `/accounts/${id}/subscriptions`);
    } catch {
      return null;
    }
    const over = ["Cancelled", "Failed", "Expired"];
    return all.filter((s) => !over.includes(s.state ?? "") && ((s.price ?? 0) > 0 || s.rate_plan?.id?.toUpperCase() === PAID)).map((s) => s.rate_plan?.public_name ?? s.rate_plan?.id ?? "a plan");
  }

  async workersDevName(id: string): Promise<string | null> {
    try {
      return (await this.call<{ subdomain?: string }>("GET", `/accounts/${id}/workers/subdomain`))?.subdomain ?? null;
    } catch (err) {
      if (err instanceof ApiError && NO_SUCH.includes(err.code ?? 0)) return null;
      throw err;
    }
  }

  /** One number out of Cloudflare's own count since `day` (UTC), or null when it does not tell. */
  async counted(id: string, day: string, dataset: string, field: string): Promise<number | null> {
    const [group, name] = field.split(".") as [string, string];
    const since = dataset.startsWith("workers") ? `datetime_geq: "${day}T00:00:00Z", datetime_leq: "${new Date().toISOString()}"` : `date_geq: "${day}"`;
    const query = `{ viewer { accounts(filter: {accountTag: "${id}"}) { all: ${dataset}(limit: 1000, filter: {${since}}) { ${group} { ${name} } } } } }`;
    try {
      const got = await this.call<{ viewer?: { accounts?: { all?: Record<string, Record<string, number>>[] }[] } }>("POST", "/graphql", { query });
      const values = (got.viewer?.accounts?.[0]?.all ?? []).map((row) => row[group]?.[name]).filter((n): n is number => typeof n === "number");
      if (values.length === 0) return null;
      return group === "sum" ? values.reduce((a, b) => a + b, 0) : Math.max(...values);
    } catch {
      return null;
    }
  }

  // ---- Changing: this run's own things in this one account ----

  private own(name: string): string {
    if (!OWN_NAME.test(name)) throw new Error(`${name} is not a name of this test`);
    return name;
  }

  async makeWorkersDevName(id: string, name: string): Promise<void> {
    await this.call("PUT", `/accounts/${id}/workers/subdomain`, { subdomain: this.own(name) });
  }

  async makeBucket(id: string, name: string): Promise<void> {
    await this.call("POST", `/accounts/${id}/r2/buckets`, { name: this.own(name) });
  }

  /** `config` names the Worker and the account; the secrets are in a file for as long as wrangler runs. */
  async deploy(id: string, config: string, secrets: Record<string, string>): Promise<void> {
    const file = join(dirname(config), "secrets.json");
    writeFileSync(file, JSON.stringify(secrets), { mode: 0o600 });
    try {
      await this.wrangler(["deploy", "--config", config, "--secrets-file", file], { cwd: dirname(config), env: { CLOUDFLARE_ACCOUNT_ID: id } });
    } finally {
      rmSync(file, { force: true });
    }
  }

  /** Removes the Worker with all that its objects store. */
  async removeWorker(id: string, name: string): Promise<void> {
    await this.remove(`/accounts/${id}/workers/scripts/${this.own(name)}?force=true`);
  }

  async removeBucket(id: string, name: string): Promise<void> {
    await this.remove(`/accounts/${id}/r2/buckets/${this.own(name)}`);
  }

  async removeWorkersDevName(id: string, name: string): Promise<void> {
    if ((await this.workersDevName(id)) === this.own(name)) await this.remove(`/accounts/${id}/workers/subdomain`);
  }

  private async remove(path: string): Promise<void> {
    try {
      await this.call("DELETE", path);
    } catch (err) {
      if (!(err instanceof ApiError) || (err.status !== 404 && !NO_SUCH.includes(err.code ?? 0) && err.code !== NO_R2)) throw err;
    }
  }
}

/** The JSON in what wrangler printed; other lines may stand before it. */
function json(out: string): unknown {
  const start = out.search(/^[{[]/m);
  if (start < 0) return null;
  try {
    return JSON.parse(out.slice(start));
  } catch {
    return null;
  }
}
