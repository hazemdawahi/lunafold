// A pretended Cloudflare on this computer, for the tests of the hub's run: its sign-in page, and the parts of its API that
// the run and the real wrangler use, for any number of accounts. It notes every call that changes something. What wrangler
// uploads runs here under `wrangler dev`, so the hub under test is the very bundle that Cloudflare would get.
import { chmodSync, mkdirSync, writeFileSync } from "node:fs";
import { createServer, type IncomingMessage, type Server } from "node:http";
import { delimiter, join } from "node:path";
import type { ManagedProcess } from "../../src/proc.ts";
import { waitFor } from "../../src/wait.ts";
import { CLOUDFLARE, type Place } from "../lib/cloudflare.ts";
import { startHere } from "../lib/here.ts";

export interface FakeAccount {
  name: string;
  workers: string[];
  /** null: R2 is off. */
  buckets: string[] | null;
  databases?: string[];
  /** The workers.dev name. */
  subdomain: string | null;
  /** null: Cloudflare does not say. */
  subscriptions: { state: string; price: number; rate_plan: { id: string; public_name: string } }[] | null;
}

/** What wrangler sends beside the bundle. */
interface Upload {
  main_module: string;
  bindings: { name: string; type: string; text?: string }[];
}

const TOKEN = "pretended-access";

export class FakeCloudflare {
  readonly accounts = new Map<string, FakeAccount>();
  /** Every call that could change something, as "METHOD path". */
  readonly changes: string[] = [];
  /** How often a sign-in was made and ended. */
  signIns = 0;
  signOuts = 0;
  /** Refuses the calls that look like this, "METHOD path", at Cloudflare and at the hub, and says why. */
  refuse: { call: RegExp; says: string } | null = null;
  private readonly dir: string;
  private readonly port: number;
  private readonly hubPort: number;
  private readonly signInPort: number;
  private readonly server: Server;
  private hub: ManagedProcess | null = null;
  private bucketIsEmpty = false;
  private readonly undo: (() => void)[] = [];

  constructor(dir: string, port: number, hubPort: number, signInPort: number) {
    this.dir = dir;
    this.port = port;
    this.hubPort = hubPort;
    this.signInPort = signInPort;
    this.server = createServer((req, res) => {
      const parts: Buffer[] = [];
      req.on("data", (c: Buffer) => parts.push(c));
      req.on("end", () => {
        void this.answer(req, Buffer.concat(parts)).then(
          ([status, body, headers]) => res.writeHead(status, { "content-type": "application/json", ...headers }).end(JSON.stringify(body)),
          (err: unknown) => res.writeHead(500, { "content-type": "application/json" }).end(JSON.stringify({ success: false, errors: [{ code: 1, message: String(err) }] })),
        );
      });
    });
  }

  async listen(): Promise<void> {
    // The person at the browser: the program that would open the sign-in page presses Allow on it.
    const bin = join(this.dir, "bin");
    mkdirSync(bin, { recursive: true });
    // Cloudflare sends the browser back to wrangler's own port, 8976. Here wrangler listens on another one, so that a
    // person can sign in to Cloudflare beside this test.
    const back = `--connect-to localhost:8976:localhost:${this.signInPort}`;
    for (const name of ["open", "xdg-open"]) {
      writeFileSync(join(bin, name), `#!/bin/sh\nfor a in "$@"; do case "$a" in http://127.0.0.1:*) curl -s -o /dev/null -L --max-redirs 1 ${back} "$a" ;; esac; done\n`);
      chmodSync(join(bin, name), 0o755);
    }
    const path = process.env.PATH;
    process.env.PATH = `${bin}${delimiter}${path}`;
    this.undo.push(() => (process.env.PATH = path));
    await new Promise<void>((resolve) => this.server.listen(this.port, "127.0.0.1", resolve));
  }

  async close(): Promise<void> {
    for (const undo of this.undo) undo();
    await this.hub?.stop({ graceMs: 5_000, group: true });
    await new Promise((resolve) => this.server.close(resolve));
  }

  /** The real wrangler, with this server in Cloudflare's place. */
  place(): Place {
    const api = `http://127.0.0.1:${this.port}`;
    const instead = { CLOUDFLARE_API_BASE_URL: api, WRANGLER_AUTH_URL: `${api}/auth`, WRANGLER_TOKEN_URL: `${api}/token`, WRANGLER_REVOKE_URL: `${api}/revoke` };
    const wrangler = ["/usr/bin/env", ...Object.entries(instead).map(([k, v]) => `${k}=${v}`), ...CLOUDFLARE.wrangler];
    return { wrangler, login: ["--callback-port", String(this.signInPort)], api, countMs: 1, knows: async () => true };
  }

  private async answer(req: IncomingMessage, body: Buffer): Promise<[number, unknown, Record<string, string>?]> {
    const method = req.method ?? "GET";
    const url = new URL(req.url ?? "/", "http://fake");
    const ok = (result: unknown): [number, unknown] => [200, { success: true, errors: [], messages: [], result }];
    const no = (status: number, code: number, message: string): [number, unknown] => [status, { success: false, errors: [{ code, message }], messages: [], result: null }];

    // The sign-in, as an OAuth server does it.
    if (url.pathname === "/auth") return [302, {}, { location: `${url.searchParams.get("redirect_uri")}?code=pretended&state=${url.searchParams.get("state")}` }];
    if (url.pathname === "/token") {
      this.signIns += 1;
      return [200, { access_token: TOKEN, refresh_token: "pretended-refresh", expires_in: 3_600, scope: "account:read offline_access", token_type: "bearer" }];
    }
    if (url.pathname === "/revoke") {
      this.signOuts += 1;
      return [200, {}];
    }
    if (req.headers.authorization !== `Bearer ${TOKEN}`) return no(401, 10000, "Authentication error");
    if (url.pathname === "/user") return ok({ id: "someone", email: "someone@example.com" });
    if (url.pathname === "/accounts") return ok([...this.accounts].map(([id, { name }]) => ({ id, name })));
    if (url.pathname === "/memberships") return ok([...this.accounts].map(([id, { name }]) => ({ id: `member-${id}`, account: { id, name } })));

    if (url.pathname === "/graphql") {
      const { query } = JSON.parse(body.toString()) as { query: string };
      const [, group, field] = /\) \{ (\w+) \{ (\w+) \} \}/.exec(query) ?? [];
      // One field that this Cloudflare does not know, as when a name changed.
      if (field === "exceededCpuErrors") return [200, { data: null, errors: [{ message: "unknown field" }] }];
      return [200, { data: { viewer: { accounts: [{ all: [{ [group!]: { [field!]: 4_200_000 } }] }] } }, errors: null }];
    }
    if (this.refuse?.call.test(`${method} ${url.pathname}`) === true) return no(403, 10034, this.refuse.says);
    if (method !== "GET") this.changes.push(`${method} ${url.pathname}`);
    if (url.pathname === "/zones") return ok([]);
    const [, id, path] = /^\/accounts\/([0-9a-f]{32})\/(.*)$/.exec(url.pathname) ?? [];
    const account = id === undefined ? undefined : this.accounts.get(id);
    if (account === undefined || path === undefined) return no(404, 7003, "no such route");

    if (path === "subscriptions") return account.subscriptions === null ? no(403, 9109, "Unauthorized") : ok(account.subscriptions);
    if (path === "d1/database") return ok((account.databases ?? []).map((name) => ({ name })));
    if (path === "storage/kv/namespaces" || path === "pages/projects") return ok([]);
    if (path === "workers/scripts") return ok(account.workers.map((name) => ({ id: name })));
    if (path === "workers/subdomain") {
      if (method === "PUT") account.subdomain = (JSON.parse(body.toString()) as { subdomain: string }).subdomain;
      if (method === "DELETE") account.subdomain = null;
      return account.subdomain === null && method === "GET" ? no(404, 10007, "no workers.dev name") : ok({ subdomain: account.subdomain });
    }
    if (path === "r2/buckets") {
      if (account.buckets === null) return no(403, 10042, "Please enable R2 through the Cloudflare Dashboard.");
      if (method === "POST") {
        const { name } = JSON.parse(body.toString()) as { name: string };
        if (account.buckets.includes(name)) return no(409, 10004, "The bucket you tried to create already exists, and you own it.");
        account.buckets.push(name);
      }
      return ok({ buckets: account.buckets.map((name) => ({ name })) });
    }
    if (path.startsWith("r2/buckets/")) {
      const bucket = path.slice("r2/buckets/".length);
      if (account.buckets?.includes(bucket) !== true) return no(404, 10006, "The specified bucket does not exist.");
      if (method === "GET") return ok({ name: bucket });
      if (!this.bucketIsEmpty) return no(409, 10008, "The bucket you tried to delete is not empty.");
      account.buckets = account.buckets.filter((b) => b !== bucket);
      return ok({});
    }

    // What the real `wrangler deploy` asks.
    const [, name = "", rest = ""] = /^workers\/(?:scripts|services|workers)\/([^/]+)(\/.*)?$/.exec(path) ?? [];
    if (name === "") return no(404, 7003, "no such route");
    if (method === "PUT" && rest === "") {
      await this.run(name, req, body);
      account.workers.push(name);
      return ok({ id: name, startup_time_ms: 5 });
    }
    if (method === "DELETE" && account.workers.includes(name)) {
      account.workers = account.workers.filter((w) => w !== name);
      await this.hub?.stop({ graceMs: 5_000, group: true });
      return ok(null);
    }
    if (rest === "/assets-upload-session") return ok({ jwt: "e30.e30.x", buckets: [] });
    if (rest === "/subdomain") return ok({ enabled: true, previews_enabled: false });
    if (path.startsWith("workers/workers/")) return ok({ id: name, name, subdomain: { enabled: false, previews_enabled: false } });
    return no(404, 10007, "This Worker does not exist on your account.");
  }

  /** Runs an uploaded Worker here, and lets this process reach it under its own address. */
  private async run(name: string, req: IncomingMessage, body: Buffer): Promise<void> {
    const form = await new Response(new Uint8Array(body), { headers: { "content-type": req.headers["content-type"] ?? "" } }).formData();
    const upload = JSON.parse(String(form.get("metadata"))) as Upload;
    const text = (binding: string): string => upload.bindings.find((b) => b.name === binding)?.text ?? "";
    const bundle = new Uint8Array(await (form.get(upload.main_module) as File).arrayBuffer());
    const origin = text("LUNAFOLD_ORIGIN");
    const secrets = { LUNAFOLD_BOOTSTRAP_SHA256: text("LUNAFOLD_BOOTSTRAP_SHA256"), LUNAFOLD_TEST_KEY: text("LUNAFOLD_TEST_KEY") };
    this.hub = startHere(this.dir, { name, origin, bucket: upload.bindings.some((b) => b.type === "r2_bucket") }, this.hubPort, secrets, bundle).process;

    const real = globalThis.fetch;
    const here = `https://localhost:${this.hubPort}`;
    globalThis.fetch = async (input, init) => {
      if (typeof input !== "string" || !input.startsWith(origin)) return real(input, init);
      if (this.refuse?.call.test(`${init?.method ?? "GET"} ${input.slice(origin.length)}`) === true) return new Response(this.refuse.says, { status: 403 });
      const res = await real(input.replace(origin, here), init);
      if (input.endsWith("/empty-bucket")) this.bucketIsEmpty = !((await res.clone().json()) as { more: boolean }).more;
      return res;
    };
    this.undo.push(() => (globalThis.fetch = real));
    await waitFor("the uploaded hub runs", async () => (await real(`${here}/v1/health`).catch(() => null))?.status === 200 || undefined, { timeoutMs: 60_000 });
  }
}
