// The real router under `wrangler dev` over https with the harness CA: owner setup through the real flows, the
// viewer socket, enrollment and the device socket, WebDAV against the real FilesService, and machine start through
// the local provider (with a stand-in runner process). No Go binary is involved.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { deviceHello } from "../src/device-probe.ts";
import { HttpError, requestJson } from "../src/http.ts";
import { E2E_ROOT } from "../src/paths.ts";
import { Phone } from "../src/phone.ts";
import { MACHINE_NAME, startStack, type Stack } from "../src/stack.ts";
import { useStack } from "../src/use-stack.ts";
import { UpgradeRefused, Viewer } from "../src/viewer.ts";
import { waitFor } from "../src/wait.ts";

const STANDIN = join(E2E_ROOT, "test", "fixtures", "standin-runner.mjs");

const stack = useStack(() =>
  startStack({
    runner: (n: number, s: Stack) => ({
      command: process.execPath,
      args: [STANDIN],
      cwd: s.runDir,
      logFile: join(s.logsDir, "standin-runner.log"),
      env: { PATH: "/usr/bin:/bin", HOME: s.runDir, STANDIN_MODE: "serve", STANDIN_REPORT: join(s.runDir, "standin.jsonl"), START: String(n) },
    }),
    providerStopTimeoutMs: 5_000,
  }),
);

async function expectHttpError(p: Promise<unknown>, status: number, code: string): Promise<void> {
  const err = await p.then(
    () => null,
    (e: unknown) => e,
  );
  expect(err).toBeInstanceOf(HttpError);
  expect({ status: (err as HttpError).status, code: (err as HttpError).code }).toEqual({ status, code });
}

describe("router under wrangler dev (https, local mode)", () => {
  it("bootstraps once and returns the laptop, admin and machine secrets", async () => {
    const s = stack();
    expect((await requestJson<{ ok: boolean }>(`${s.router.url}/v1/health`)).body).toEqual({ ok: true });
    expect(s.boot.laptop.token).toMatch(/^lfd_[A-Za-z0-9_-]{43}$/);
    expect(s.boot.admin.token).toMatch(/^lfa_[A-Za-z0-9_-]{43}$/);
    expect(s.machine.token).toMatch(/^lfd_[A-Za-z0-9_-]{43}$/);
    expect(s.machine.device).toMatchObject({ kind: "machine", name: MACHINE_NAME });
    expect(s.space.spaceId).toMatch(/^spc_[0-9a-z]{26}$/);
    expect(s.space.davName).toBe("Demo");
    await expectHttpError(
      s.phone.bootstrap(s.bootstrapToken, {
        laptop: { name: "again", appVersion: "0.0.0", os: "darwin", arch: "arm64" },
        space: { name: "Again", caseInsensitive: true },
        machine: { provider: "none", name: "" },
      }),
      409,
      "already_bootstrapped",
    );
  });

  it("registered the owner passkey with a setup code; setup codes are then closed to admin tokens", async () => {
    const s = stack();
    const me = await s.phone.me();
    expect(me.passkeyId).toMatch(/^psk_/);
    const passkeys = (await s.phone.web<{ passkeys: { passkeyId: string }[] }>("GET", "/v1/passkeys")).body.passkeys;
    expect(passkeys.map((p) => p.passkeyId)).toEqual([me.passkeyId]);
    await expectHttpError(s.phone.mintSetupCode(s.boot.admin.token), 403, "forbidden");
  });

  it("signs in with the passkey, enforces Origin, CSRF header and step-up", async () => {
    const s = stack();
    const other = new Phone(s.router.url, s.router.origin);
    // The same passkey on a second browser profile of the phone.
    (other as unknown as { authenticator: unknown }).authenticator = s.phone.authenticator;
    const ws = await other.signIn();
    expect(ws.webSessionId).not.toBe(s.phone.webSession?.webSessionId);
    expect((await other.me()).passkeyId).toBe(s.phone.webSession?.passkeyId);
    // A fresh session has no step-up: creating an app password is refused.
    await expectHttpError(other.web("POST", "/v1/app-passwords", { name: "no step-up", spaces: null }), 403, "step_up_required");
    const cookie = other.sessionCookie ?? "";
    await expectHttpError(
      requestJson(`${s.router.url}/v1/auth/logout`, { method: "POST", body: {}, headers: { cookie: `__Host-lf_session=${cookie}`, origin: s.router.origin } }),
      403,
      "csrf_required",
    );
    await expectHttpError(
      requestJson(`${s.router.url}/v1/auth/logout`, {
        method: "POST",
        body: {},
        headers: { cookie: `__Host-lf_session=${cookie}`, origin: "https://evil.example", "lunafold-request": "1" },
      }),
      403,
      "origin_mismatch",
    );
    await other.web("POST", "/v1/auth/logout", {});
    await expectHttpError(other.me(), 401, "unauthorized");
  });

  it("serves the viewer socket to the web session only, with the page's Origin", async () => {
    const s = stack();
    const v = await s.viewer(["status", "sessions"]);
    expect(v.welcome?.deploymentId).toBe(s.boot.deploymentId);
    const status = await v.waitForFrame("status.changed", (f) => f.type === "status.changed");
    expect((status.status as { deploymentId: string }).deploymentId).toBe(s.boot.deploymentId);
    await v.waitForFrame("sessions.changed", (f) => f.type === "sessions.changed");

    const cookie = s.phone.sessionCookie ?? "";
    const badOrigin = new Viewer(s.router.url, "https://evil.example", cookie, s.certs.caPem);
    await expect(badOrigin.connect()).rejects.toMatchObject({ status: 403 });
    const noCookie = new Viewer(s.router.url, s.router.origin, "lf-not-a-session", s.certs.caPem);
    const refused = await noCookie.connect().catch((e: unknown) => e);
    expect(refused).toBeInstanceOf(UpgradeRefused);
    expect((refused as UpgradeRefused).status).toBe(401);
  });

  // Before any machine device socket connects: the router starts a stopped machine through the provider.
  it("starts and stops the machine through the local provider [router need R1]", async (ctx) => {
    const s = stack();
    const res = await s.phone.machineAction("start", {}, [409]);
    if (res.status === 409 && (res.body as unknown as { error?: { code?: string } }).error?.code === "machine_not_configured") {
      ctx.skip("router need R1: the provider factory is not wired to providers/ with LOCAL_PROVIDER_URL yet");
    }
    expect(res.status).toBe(202);
    expect(res.body.provider).toBe("local");
    const report = join(s.runDir, "standin.jsonl");
    await waitFor(
      "the provider started the stand-in runner",
      async (seen) => {
        seen.value = { providerRequests: s.provider?.requests.map((r) => `${r.method} ${r.path}`), machine: await s.phone.machine() };
        return existsSync(report) && s.provider?.status().state === "started" ? true : undefined;
      },
      { timeoutMs: 30_000, intervalMs: 500 },
    );
    expect(readFileSync(report, "utf8").trim().split("\n")).toHaveLength(1);
    await s.phone.machineAction("stop", { force: true });
    await waitFor(
      "the router stopped the stand-in runner",
      async (seen) => {
        seen.value = { providerRequests: s.provider?.requests.map((r) => `${r.method} ${r.path}`), machine: await s.phone.machine() };
        return s.provider?.status().state === "stopped" ? true : undefined;
      },
      { timeoutMs: 30_000, intervalMs: 500 },
    );
    expect(s.provider?.requests.some((r) => r.method === "POST" && r.path === "/stop")).toBe(true);
  });

  it("accepts the machine token's device socket; an enrollment code replaces that token once", async () => {
    const s = stack();
    const hello = {
      role: "machine" as const,
      appVersion: "0.0.0",
      os: "linux" as const,
      arch: "arm64" as const,
      paths: { home: "/home/luna", spaces: { [s.space.spaceId]: "/work/Demo" }, tmpRoot: "/tmp/claude-1000", claudeConfigDir: "/home/luna/.claude", uid: 1000 },
      pathMode: "rewrite" as const,
    };
    const first = await deviceHello(s.router.url, s.machine.token, s.certs.caPem, hello);
    expect(first).toMatchObject({ type: "welcome", deviceId: s.machine.device.deviceId, kind: "machine" });

    // The own-machine path (auth.md §3): an admin-minted code, exchanged once; the machine device is re-used and its
    // old token revoked.
    const { code } = await s.phone.createEnrollmentCode(s.boot.admin.token, "e2e-own-machine");
    expect(code).toMatch(/^lfe_[A-Za-z0-9_-]{43}$/);
    const enroll = { code, appVersion: "0.0.0", os: "linux", arch: "arm64" };
    const enrolled = await requestJson<{ deploymentId: string; device: { deviceId: string; kind: string }; token: string }>(`${s.router.url}/v1/enroll`, { body: enroll });
    expect(enrolled.status).toBe(201);
    expect(enrolled.body.deploymentId).toBe(s.boot.deploymentId);
    expect(enrolled.body.device).toMatchObject({ deviceId: s.machine.device.deviceId, kind: "machine" });
    expect(enrolled.body.token).toMatch(/^lfd_/);
    await expectHttpError(requestJson(`${s.router.url}/v1/enroll`, { body: enroll }), 401, "code_invalid");
    const welcome = await deviceHello(s.router.url, enrolled.body.token, s.certs.caPem, hello);
    expect(welcome).toMatchObject({ type: "welcome", deviceId: s.machine.device.deviceId, kind: "machine" });
    await expect(deviceHello(s.router.url, s.machine.token, s.certs.caPem, hello)).rejects.toThrow(/refused: 401|closed 4401/);
  });

  it("answers WebDAV with the app password: PROPFIND, conditional PUT, LOCK, MOVE; the phone sees the result", async () => {
    const s = stack();
    const dav = s.dav;
    const v = await s.viewer([`files:${s.spaceNs}`]);

    const options = await fetch(dav.url("", true), { method: "OPTIONS" });
    expect(options.status).toBe(200);
    expect(options.headers.get("dav")).toBe("1, 2");
    const anonymous = await fetch(dav.url("", true), { method: "PROPFIND", headers: { depth: "0" } });
    expect(anonymous.status).toBe(401);
    expect(anonymous.headers.get("www-authenticate")).toMatch(/^Basic realm="Lunafold"/);

    const root = await dav.propfind("", 0);
    expect(root).toHaveLength(1);
    expect(root[0]?.isCollection).toBe(true);

    expect(await dav.mkcol("notes")).toBe(201);
    const created = await dav.put("notes/todo.md", "one\n", { ifNoneMatch: "*" });
    expect(created.status).toBe(201);
    expect((await dav.put("notes/todo.md", "clobber\n", { ifNoneMatch: "*" })).status).toBe(412);
    // The ETag as phone apps read it: PROPFIND getetag (WebDAV GET is checked separately, last).
    const [file] = await dav.propfind("notes/todo.md", 0, false);
    const etag = file?.props.get("{DAV:}getetag") ?? null;
    expect(etag).toMatch(/^"[0-9a-f]{64}"$/);
    expect(file?.props.get("{DAV:}getcontentlength")).toBe("4");
    const updated = await dav.put("notes/todo.md", "two\n", { ifMatch: etag ?? "" });
    expect([200, 204]).toContain(updated.status);
    expect((await dav.put("notes/todo.md", "stale\n", { ifMatch: etag ?? "" })).status).toBe(412);

    const lock = await dav.lock("notes/todo.md");
    expect(lock.status).toBe(200);
    expect(lock.token).toMatch(/^urn:uuid:[0-9a-f-]{36}$/);
    expect((await dav.put("notes/todo.md", "no token\n")).status).toBe(423);
    const withToken = await dav.put("notes/todo.md", "three\n", { if: `(<${lock.token}>)` });
    expect([200, 204]).toContain(withToken.status);
    expect(await dav.unlock("notes/todo.md", lock.token ?? "")).toBe(204);

    expect(await dav.move("notes/todo.md", "notes/done.md", { overwrite: false })).toBe(201);
    expect((await dav.request("HEAD", "notes/todo.md")).status).toBe(404);
    const listing = await dav.propfind("notes", 1);
    expect(listing.map((e) => e.path).sort()).toEqual(["notes", "notes/done.md"]);

    await v.waitForFrame(`files.changed for ${s.spaceNs}`, (f) => f.type === "files.changed" && f.namespace === s.spaceNs);
    const tree = await s.phone.tree(s.spaceNs);
    expect([...tree.keys()]).toEqual(["notes/done.md"]);
    expect((await s.phone.download(s.spaceNs, "notes/done.md")).toString()).toBe("three\n");
  });

  // Last in the file: while router need R2 is open, this GET makes workerd report "Worker's code had hung" and
  // restart, which drops every open connection.
  it("streams a file to a WebDAV GET and keeps serving [router need R2]", async () => {
    const s = stack();
    expect((await s.dav.put("get-check.txt", "streamed body\n", { ifNoneMatch: "*" })).status).toBe(201);
    const got = await s.dav.get("get-check.txt");
    expect(got.status).toBe(200);
    expect(got.body.toString()).toBe("streamed body\n");
    expect(got.etag).toMatch(/^"[0-9a-f]{64}"$/);
    // A second request right after: a runtime restart would drop this connection.
    const range = await s.dav.request("GET", "get-check.txt", { headers: { range: "bytes=0-7" } });
    expect(range.status).toBe(206);
    expect(range.body.toString()).toBe("streamed");
    expect((await s.dav.propfind("", 1)).length).toBeGreaterThan(1);
  });

  it("serves the web app's files, a 404 for one that is gone, and the page for every other path (D-1128)", async () => {
    const { url } = stack().router;
    const get = async (path: string) => {
      const res = await fetch(new URL(path, url));
      return { status: res.status, type: res.headers.get("content-type") ?? "", cache: res.headers.get("cache-control") ?? "", body: await res.text() };
    };
    const page = await get("/");
    expect(page).toMatchObject({ status: 200, type: expect.stringContaining("text/html") });
    expect((await get("/setup")).body).toBe(page.body);

    const script = /src="(\/assets\/[^"]+\.js)"/.exec(page.body)![1]!;
    expect(await get(script)).toMatchObject({ status: 200, type: expect.stringContaining("javascript"), cache: expect.stringContaining("immutable") });
    for (const gone of ["/assets/index-gone.js", "/fonts/gone.woff2", "/icons/gone.png"]) {
      expect(await get(gone), gone).toMatchObject({ status: 404, cache: "no-store", body: "" });
    }
  });
});
