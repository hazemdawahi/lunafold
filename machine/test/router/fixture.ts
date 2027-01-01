// The router of the machine image tests: the real router under `wrangler dev` (local mode, https) with the owner set
// up through the e2e harness library (bootstrap with an own machine, setup code, passkey), reachable from containers
// at https://host.docker.internal:<port> (Docker Desktop forwards that name to the host's loopback; on Linux, give the
// container --add-host host.docker.internal:host-gateway). The router keeps running and answers one JSON command per
// stdin line until stdin closes.
//
//   node machine/test/router/fixture.ts <state dir> <port> <inspector port> [none]
//
// With `none` it is a router as `npx lunafold init` makes one without a server: its own address is SERVER_HOST, and the
// command `release` makes it one that offers the line to paste. A second one with the certificates of the first
// (<state dir>/tls) takes that one's place.
//
// stdout, one JSON line each: {"ready": Info} once, then {"id", "result"} or {"id", "error"} per command
// {"id", "op", "args"}. The router logs to <state dir>/router.log. Every token here belongs to this throwaway router.
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { DEFAULTS, type Device, type JobStartResult, type Signed } from "../../../contracts/ts/src/index.ts";
import { adoptingLaptop, deviceHello } from "../../../e2e/src/device-probe.ts";
import { Elsewhere } from "../../../e2e/src/elsewhere.ts";
import { requestJson } from "../../../e2e/src/http.ts";
import { OwnerList } from "../../../e2e/src/owner-list.ts";
import { newBootstrapToken, Phone, type BootstrapResult } from "../../../e2e/src/phone.ts";
import { startRouter, type RouterInstance } from "../../../e2e/src/router.ts";
import { trustCa } from "../../../e2e/src/tls.ts";
import { DavClient } from "../../../e2e/src/webdav.ts";

/** The name containers use for the host (Docker Desktop; host-gateway on Linux). */
const CONTAINER_HOST = "host.docker.internal";

/**
 * The router's name for a server in a box (imagetest's own-server test). Setup takes a router URL without a port, so
 * there a forwarder under this name answers on 443 and hands the connection to this router.
 */
const SERVER_HOST = "router.lunafold.test";
/** The name of somebody else's hub, for a server that belongs to another one. */
const OTHER_HUB_HOST = "other-hub.lunafold.test";
/** The linked folder of the computer that made the hub (imagetest's laptopSpace). */
const LAPTOP_SPACE = "/Users/alice/Demo";

interface Info {
  url: string;
  containerUrl: string;
  serverUrl: string;
  caFile: string;
  spaceId: string;
  davName: string;
  laptopDeviceId: string;
}

type Args = Record<string, unknown>;

/** A CA (valid 2 days) and a server certificate for localhost, the loopback addresses and the three names above. */
function makeCertificates(dir: string): { caFile: string; caPem: string; keyPath: string; certPath: string } {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const caKey = join(dir, "ca.key");
  const caFile = join(dir, "ca.pem");
  const keyPath = join(dir, "server.key");
  const certPath = join(dir, "server.pem");
  const csr = join(dir, "server.csr");
  const caExt = join(dir, "ca.ext");
  const ext = join(dir, "server.ext");
  const made = () => ({ caFile, caPem: readFileSync(caFile, "utf8"), keyPath, certPath });
  if (existsSync(certPath)) return made();
  writeFileSync(caExt, "[req]\ndistinguished_name = dn\nx509_extensions = v3_ca\nprompt = no\n[dn]\nCN = Lunafold image test CA\n" +
    "[v3_ca]\nbasicConstraints = critical, CA:TRUE\nkeyUsage = critical, keyCertSign, cRLSign\nsubjectKeyIdentifier = hash\n");
  writeFileSync(ext, "basicConstraints = critical, CA:FALSE\nkeyUsage = critical, digitalSignature, keyEncipherment\n" +
    `extendedKeyUsage = serverAuth\nsubjectAltName = DNS:localhost, DNS:${CONTAINER_HOST}, DNS:${SERVER_HOST}, DNS:${OTHER_HUB_HOST}, IP:127.0.0.1, IP:::1\n` +
    "subjectKeyIdentifier = hash\nauthorityKeyIdentifier = keyid\n");
  const openssl = (args: string[]): void => {
    execFileSync("openssl", args, { cwd: dir, stdio: ["ignore", "ignore", "pipe"] });
  };
  openssl(["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", caKey, "-out", caFile, "-days", "2", "-config", caExt]);
  openssl(["req", "-new", "-newkey", "rsa:2048", "-nodes", "-keyout", keyPath, "-out", csr, "-subj", "/CN=localhost"]);
  openssl(["x509", "-req", "-in", csr, "-CA", caFile, "-CAkey", caKey, "-CAcreateserial", "-days", "2", "-sha256", "-extfile", ext, "-out", certPath]);
  return made();
}

function str(args: Args, key: string): string {
  const v = args[key];
  if (typeof v !== "string" || v === "") throw new Error(`argument ${key} must be a non-empty string`);
  return v;
}

class Fixture {
  readonly router: RouterInstance;
  readonly phone: Phone;
  readonly boot: BootstrapResult;
  readonly caPem: string;
  private adopts = false;
  private dav: DavClient | null = null;
  private readonly dir: string;
  /** The state folder of the computer that made this hub: its keys. */
  private computer: string;
  /** Null: nobody began a list. */
  private list: OwnerList | null = null;
  /** The server that `letIn` put on the list last. */
  private server = "";
  private readonly starts = new Map<string, Signed>();
  private servers = 0;
  private yes: NodeJS.Timeout | null = null;

  constructor(router: RouterInstance, phone: Phone, boot: BootstrapResult, caPem: string, dir: string) {
    this.router = router;
    this.phone = phone;
    this.boot = boot;
    this.caPem = caPem;
    this.dir = dir;
    this.computer = join(dir, "computer");
  }

  /** The next look comes soon, so an answer that failed is only told: a hub that restarts, or one that has ended. */
  private async saysYes(): Promise<void> {
    try {
      const { body } = await this.phone.bearer<{ devices: Device[] }>(this.boot.laptop.token, "GET", "/v1/devices");
      for (const d of body.devices) {
        if (d.waitsForYes !== undefined) await this.phone.bearer(this.boot.laptop.token, "POST", `/v1/devices/${d.deviceId}/whole-folder`, {}, [204]);
      }
    } catch (err) {
      process.stderr.write(`fixture: the yes to a server: ${err instanceof Error ? err.message : String(err)}\n`);
    }
  }

  /** What signs in the owner's place (app/cmd/fake-owner). */
  private owner(): Promise<OwnerList> {
    const { router, boot, dir } = this;
    return OwnerList.make(join(dir, "bin"),
      { hub: router.url, caFile: join(dir, "tls", "ca.pem"), workspace: boot.deploymentId, space: { id: boot.space.spaceId, name: boot.space.name } },
      () => boot.laptop.token);
  }

  async run(op: string, args: Args): Promise<unknown> {
    const p = this.phone;
    switch (op) {
      case "enrollmentCode": {
        const c = await p.createEnrollmentCode(this.boot.admin.token, "image-machine");
        return { code: c.code, expiresAt: c.expiresAt };
      }
      case "machineToken": {
        // A fresh machine device token, as a runner gets it by enrolling (auth.md §6).
        const code = (await p.createEnrollmentCode(this.boot.admin.token, "image-machine")).code;
        const res = await requestJson<{ token: string }>(`${this.router.url}/v1/enroll`, {
          body: { code, appVersion: "0.0.0", os: "linux", arch: process.arch === "arm64" ? "arm64" : "amd64" },
        });
        return { token: res.body.token };
      }
      case "saysYes":
        // From here on every server that comes in gets the owner's yes to the whole folder from his computer, as a hub without a
        // list of machines takes it (whole-folder.md §1). Without it a server gets no file and no command.
        this.yes ??= setInterval(() => void this.saysYes(), 300);
        this.yes.unref();
        return {};
      case "beginsList": {
        // From here on the hub is one as people have it: its computer began the signed list of machines (trust.md §3), only what is on
        // the list comes in, and that computer signs each file that `putFile` saves and each command that `start` asks for.
        this.list = await this.owner();
        await this.list.add({ id: this.boot.laptop.device.deviceId, name: "image-laptop", kind: "computer", state: this.computer, folder: LAPTOP_SPACE });
        return {};
      }
      case "usesList":
        // `lunafold trust first` began the list on the test's own computer, whose state folder is `state`: from here on `putFile` and
        // `start` sign with its keys. Who comes in and who goes is for that computer alone.
        this.computer = str(args, "state");
        this.list = await this.owner();
        return {};
      case "letIn": {
        // The owner's yes to a server and to the whole folder on it: `state` becomes what its state folder has then. Tests run
        // side by side, and a name stands on the list once. `machine`
        // is about this one from here on.
        const list = this.list!;
        const state = str(args, "state");
        const { id, token } = (await list.add({ name: `image-machine-${++this.servers}`, kind: "server", state, files: true }))[0]!;
        writeFileSync(join(state, "device-token"), `${token}\n`, { mode: 0o600 });
        this.server = id;
        return { deviceId: id };
      }
      case "start": {
        // A command for a server, as `lunafold run` on the computer sends it (jobs.md §15.1): signed once, and the same text again
        // when the same job is asked for again. The answer is the server's own, which the hub passes on.
        const [job, to] = [str(args, "job"), str(args, "to")];
        const at = Date.now();
        const text = { ...args, spaceId: this.boot.space.spaceId, at, until: at + DEFAULTS.orderValidMs };
        const signed = this.starts.get(job) ?? (await this.list!.signed(this.computer, "start", text));
        this.starts.set(job, signed);
        const { body } = await p.bearer<{ answer: Signed }>(this.boot.laptop.token, "PUT", `/v1/devices/${to}/jobs/${job}`,
          { signed, ask: randomBytes(16).toString("base64url") });
        return (JSON.parse(body.answer.text) as { result: JobStartResult }).result;
      }
      case "setMode": {
        const mode = str(args, "mode");
        if (mode !== "auto" && mode !== "laptop" && mode !== "cloud") throw new Error(`mode ${mode}`);
        await p.setMode(mode);
        return {};
      }
      case "laptopHello": {
        // The primary laptop's hello with its PathProfile: the machine's mirror layout comes from it (machine.md §1.3).
        const home = str(args, "home");
        const space = str(args, "spacePath");
        const f = await deviceHello(this.router.url, this.boot.laptop.token, this.caPem, {
          role: "laptop", appVersion: "0.0.0", os: "darwin", arch: "arm64", pathMode: null,
          paths: { home, spaces: { [this.boot.space.spaceId]: space }, tmpRoot: "/private/tmp/claude-501", claudeConfigDir: `${home}/.claude`, uid: 501 },
        });
        return { type: f.type };
      }
      case "laptopAdopts":
        // A laptop that stays connected and has adopted every server with a plan (power.md §13), so a stop is offered.
        if (!this.adopts) await adoptingLaptop(this.router.url, this.boot.laptop.token, this.caPem, { [this.boot.space.spaceId]: LAPTOP_SPACE });
        this.adopts = true;
        return {};
      case "stopServer": {
        const body = args.endPrograms === true ? { endPrograms: true as const } : {};
        const res = await p.stopServer(str(args, "deviceId"), body, [409]);
        return { status: res.status, body: res.body };
      }
      case "restartServer": {
        const res = await p.web("POST", `/v1/machines/${str(args, "deviceId")}/restart`, {}, [409]);
        return { status: res.status, body: res.body };
      }
      case "addAgent":
        return { agents: await p.addAgent(str(args, "kind")) };
      case "removeAgent":
        return { agents: await p.removeAgent(str(args, "kind")) };
      case "createSession":
        return p.createSession(this.boot.space.spaceId, str(args, "prompt"), args.cwd === undefined ? "" : str(args, "cwd"), undefined,
          args.deviceId === undefined ? this.server || undefined : str(args, "deviceId")); // one that ended stays on the list until its test ends
      case "sessionRequest":
        return p.sessionRequest(str(args, "requestId"));
      case "trustRequest": {
        // The owner's yes to the card of a request that waits for it, after Face ID; it returns the card's groups.
        const id = str(args, "requestId");
        const { trust } = await p.sessionRequest(id);
        if (trust === undefined || trust === null) throw new Error("the request has no card");
        await p.trustRequest(id, trust);
        return trust.groups;
      }
      case "session":
        return p.session(str(args, "sessionId"));
      case "events":
        return p.allEvents(str(args, "sessionId"));
      case "machine": {
        const { machines } = (await p.status()) as { machines?: { deviceId: string | null }[] };
        return machines?.find((m) => m.deviceId === this.server) ?? p.machine();
      }
      case "status":
        // GET /v1/status: the devices' warnings and the namespaces' head seqs.
        return p.status();
      case "devices":
        return p.devices();
      case "files":
        return [...(await p.tree(this.boot.space.spaceId)).keys()].sort();
      case "adminToken":
        // The bootstrap's admin token, which setup holds in the run that installs the machine (setup's router client).
        return { token: this.boot.admin.token };
      case "fileText":
        // A file of the space as the phone downloads it (files-api.md §9.1).
        return { text: (await p.download(this.boot.space.spaceId, str(args, "path"))).toString("utf8") };
      case "prompt":
        // One more prompt for a session that exists (files-api.md §10.6).
        return p.prompt(str(args, "sessionId"), str(args, "text"));
      case "putFile": {
        // A file of the space, as the computer of the list sends it, or as an app of the phone saves it (webdav.md). `computer`: as the
        // computer sends it while there is no list.
        if (this.list !== null || args.computer === true) {
          const computer = new Elsewhere({ phone: p, spaceNs: this.boot.space.spaceId, list: this.list }, this.computer, this.boot.laptop.token);
          await computer.saves(str(args, "path"), str(args, "text"));
          return {};
        }
        if (this.dav === null) {
          const { password } = await p.createAppPassword("image test files");
          this.dav = new DavClient(this.router.url, this.boot.space.davName, password);
        }
        const path = str(args, "path");
        const folders = path.split("/").slice(0, -1);
        for (let i = 1; i <= folders.length; i++) await this.dav.mkcol(folders.slice(0, i).join("/"));
        const { status } = await this.dav.put(path, str(args, "text"));
        if (status !== 201 && status !== 204) throw new Error(`PUT ${path}: ${status}`);
        return { status };
      }
      case "computer":
        // What `init` leaves on the computer that made this router (config.md §1, §2).
        return { deploymentId: this.boot.deploymentId, deviceId: this.boot.laptop.device.deviceId, token: this.boot.laptop.token };
      case "release": {
        // A deploy of a release: its version in the bundle, and the variables of the line to paste (config.md §4).
        const file = join(this.router.options.dir, "wrangler.json");
        const config = JSON.parse(readFileSync(file, "utf8")) as { vars: Record<string, string>; define?: Record<string, string> };
        config.define = { LUNAFOLD_ROUTER_VERSION: JSON.stringify(str(args, "version")) };
        config.vars.LUNAFOLD_MACHINE_IMAGE = str(args, "image");
        config.vars.LUNAFOLD_INSTALL_SHA256 = str(args, "installSha256");
        writeFileSync(file, JSON.stringify(config, null, 2));
        await this.router.restart();
        return {};
      }
      case "serverLine":
        // "Connect a machine" on the phone: the line for a server without SSH, after Face ID (auth.md §3.1).
        await p.stepUp();
        return (await p.web("POST", "/v1/enrollment-codes", { kind: "machine", for: "new", via: "line" })).body;
      case "answerAdd":
        // The owner's answer to the word.
        if (args.yes === true) await p.stepUp();
        await p.web("POST", `/v1/adds/${str(args, "addId")}/answer`, { yes: args.yes === true });
        return {};
      case "removeDevice":
        // `lunafold remove` with a list, else a tap on the page.
        if (this.list !== null) {
          await this.list.remove(str(args, "deviceId"));
          return {};
        }
        await p.stepUp();
        await p.web("DELETE", `/v1/devices/${str(args, "deviceId")}`);
        return {};
      case "enroll": {
        // Whoever has a code asks to be let in, from anywhere: the status and the answer, whatever they are.
        const res = await requestJson<unknown>(`${this.router.url}/v1/enroll`, {
          body: { code: str(args, "code"), claim: str(args, "claim"), hostname: str(args, "hostname"), appVersion: "0.0.1", os: "linux", arch: "amd64" },
          accept: [201, 202, 401],
        });
        return { status: res.status, body: res.body };
      }
      default:
        throw new Error(`unknown op ${op}`);
    }
  }
}

async function main(): Promise<void> {
  const [stateArg, portArg, inspectorArg, kindArg = "own"] = process.argv.slice(2);
  const port = Number(portArg);
  const inspectorPort = Number(inspectorArg);
  if (stateArg === undefined || !Number.isInteger(port) || !Number.isInteger(inspectorPort) || (kindArg !== "own" && kindArg !== "none")) {
    throw new Error("usage: fixture.ts <state dir> <port> <inspector port> [none]");
  }
  const none = kindArg === "none";
  const dir = resolve(stateArg);
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const certs = makeCertificates(join(dir, "tls"));
  trustCa(certs.caPem);
  const bootstrap = newBootstrapToken();
  const router = await startRouter({
    dir: join(dir, "router"), logFile: join(dir, "router.log"), port, inspectorPort, host: "localhost",
    keyPath: certs.keyPath, certPath: certs.certPath, bootstrapSha256: bootstrap.sha256,
    vars: none
      ? { LUNAFOLD_MACHINE_PROVIDER: "none", LUNAFOLD_ORIGIN: `https://${SERVER_HOST}`, LUNAFOLD_RP_ID: SERVER_HOST }
      : { LUNAFOLD_MACHINE_PROVIDER: "own" },
  });
  let closing: Promise<void> | null = null;
  const close = (): Promise<void> => (closing ??= router.stop());
  for (const sig of ["SIGINT", "SIGTERM"] as const) process.once(sig, () => void close().finally(() => process.exit(0)));
  try {
    const phone = new Phone(router.url, none ? `https://${SERVER_HOST}` : router.origin);
    const boot = await phone.bootstrap(bootstrap.token, {
      laptop: { name: "image-laptop", appVersion: "0.0.0", os: "darwin", arch: "arm64" },
      space: { name: "Demo", caseInsensitive: true },
      machine: none ? { provider: "none", name: "" } : { provider: "own", name: "image-machine" },
    });
    await phone.registerPasskey((await phone.mintSetupCode(boot.admin.token)).code, "image test phone");
    const fx = new Fixture(router, phone, boot, certs.caPem, dir);
    const info: Info = {
      url: router.url, containerUrl: router.url.replace("//localhost:", `//${CONTAINER_HOST}:`), serverUrl: `https://${SERVER_HOST}`,
      caFile: certs.caFile,
      spaceId: boot.space.spaceId, davName: boot.space.davName, laptopDeviceId: boot.laptop.device.deviceId,
    };
    process.stdout.write(`${JSON.stringify({ ready: info })}\n`);
    const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
    for await (const line of lines) {
      if (line.trim() === "") continue;
      let id: unknown = null;
      try {
        const cmd = JSON.parse(line) as { id?: unknown; op?: unknown; args?: unknown };
        id = cmd.id ?? null;
        if (typeof cmd.op !== "string") throw new Error("a command needs an op");
        const args = typeof cmd.args === "object" && cmd.args !== null ? (cmd.args as Args) : {};
        process.stdout.write(`${JSON.stringify({ id, result: (await fx.run(cmd.op, args)) ?? null })}\n`);
      } catch (err) {
        process.stdout.write(`${JSON.stringify({ id, error: err instanceof Error ? err.message : String(err) })}\n`);
      }
    }
  } finally {
    await close();
  }
}

main().then(
  () => process.exit(0),
  (err: unknown) => {
    process.stderr.write(`fixture: ${err instanceof Error ? (err.stack ?? err.message) : String(err)}\n`);
    process.exit(1);
  },
);
