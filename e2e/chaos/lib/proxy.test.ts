// Unit test of the chaos suite's TCP fault proxy (chaos/lib/proxy.ts) against a plain TCP server on 127.0.0.1.
// Ports: LUNAFOLD_E2E_PORT_BASE + 50 (upstream) and + 51 (proxy).
import { connect, createServer, type Server, type Socket } from "node:net";
import { afterEach, describe, expect, it } from "vitest";
import { harnessEnv } from "../../src/paths.ts";
import { sleep, waitFor } from "../../src/wait.ts";
import { FaultProxy, startProxy } from "./proxy.ts";

const base = harnessEnv().portBase;
const UPSTREAM_PORT = base + 50;
const PROXY_PORT = base + 51;
/** How long a test waits to be sure nothing arrives. */
const QUIET_MS = 300;

interface End {
  sock: Socket;
  data: string;
  ended: boolean;
  error: string | null;
  closed: boolean;
}

function track(sock: Socket): End {
  const e: End = { sock, data: "", ended: false, error: null, closed: false };
  sock.setEncoding("utf8");
  sock.on("data", (c: string) => (e.data += c));
  sock.on("end", () => (e.ended = true));
  sock.on("error", (err: NodeJS.ErrnoException) => (e.error = err.code ?? err.message));
  sock.on("close", () => (e.closed = true));
  return e;
}

class Upstream {
  readonly conns: End[] = [];
  private server: Server | null = null;

  async listen(): Promise<void> {
    const server = createServer({ allowHalfOpen: true }, (sock) => this.conns.push(track(sock)));
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(UPSTREAM_PORT, "127.0.0.1", () => resolve());
    });
    this.server = server;
  }

  async close(): Promise<void> {
    for (const c of this.conns) c.sock.destroy();
    const s = this.server;
    this.server = null;
    if (s !== null) await new Promise<void>((resolve) => s.close(() => resolve()));
  }

  conn(i: number): End {
    const c = this.conns[i];
    if (c === undefined) throw new Error(`no upstream connection ${i}`);
    return c;
  }
}

async function client(): Promise<End> {
  const sock = connect({ port: PROXY_PORT, host: "127.0.0.1", allowHalfOpen: true });
  const e = track(sock);
  await new Promise<void>((resolve, reject) => {
    sock.once("connect", () => resolve());
    sock.once("error", reject);
  });
  return e;
}

const until = <T>(what: string, probe: () => T | undefined, timeoutMs = 5_000): Promise<T> => waitFor(what, probe, { timeoutMs, intervalMs: 10 });

describe("fault proxy", () => {
  let upstream: Upstream;
  let proxy: FaultProxy;
  const clients: End[] = [];

  async function setup(): Promise<void> {
    upstream = new Upstream();
    await upstream.listen();
    proxy = await startProxy({ port: PROXY_PORT, targetPort: UPSTREAM_PORT });
  }

  async function open(): Promise<{ c: End; u: End }> {
    const before = upstream.conns.length;
    const c = await client();
    clients.push(c);
    const u = await until("the upstream connection", () => upstream.conns[before]);
    return { c, u };
  }

  afterEach(async () => {
    for (const c of clients.splice(0)) c.sock.destroy();
    await proxy?.close();
    await upstream?.close();
  });

  it("passes bytes both ways, then the FIN", async () => {
    await setup();
    const { c, u } = await open();
    c.sock.write("hello");
    await until("upstream gets hello", () => (u.data === "hello" ? true : undefined));
    u.sock.write("world");
    await until("client gets world", () => (c.data === "world" ? true : undefined));
    c.sock.end();
    await until("upstream sees the FIN", () => (u.ended ? true : undefined));
    expect(proxy.links()[0]).toMatchObject({ bytes: { up: 5, down: 5 }, dropped: { up: 0, down: 0 } });
  });

  it("drops one direction only, counting the lost bytes", async () => {
    await setup();
    const { c, u } = await open();
    expect(proxy.drop("up")).toEqual([1]);
    c.sock.write("lost");
    u.sock.write("kept");
    await until("client gets kept", () => (c.data === "kept" ? true : undefined));
    await sleep(QUIET_MS);
    expect(u.data).toBe("");
    expect(proxy.links()[0]?.dropped.up).toBe(4);
    expect(proxy.faults.map((f) => f.action)).toEqual(["flow up drop"]);
  });

  it("stalls a direction and then delivers every held byte in order", async () => {
    await setup();
    const { c, u } = await open();
    proxy.stall("down");
    u.sock.write("a");
    await sleep(50);
    u.sock.write("b");
    c.sock.write("up still flows");
    await until("upstream gets the client's bytes", () => (u.data === "up still flows" ? true : undefined));
    await sleep(QUIET_MS);
    expect(c.data).toBe("");
    proxy.heal();
    u.sock.write("c");
    await until("client gets abc in order", () => (c.data === "abc" ? true : undefined));
    expect(proxy.links()[0]?.dropped).toEqual({ up: 0, down: 0 });
  });

  it("holds a FIN behind stalled bytes", async () => {
    await setup();
    const { c, u } = await open();
    proxy.stall("down");
    u.sock.end("last words");
    await sleep(QUIET_MS);
    expect([c.data, c.ended]).toEqual(["", false]);
    proxy.heal();
    await until("client gets the bytes, then the FIN", () => (c.ended ? true : undefined));
    expect(c.data).toBe("last words");
  });

  it("slows a direction to a byte rate without losing bytes", async () => {
    await setup();
    const { c, u } = await open();
    proxy.slow(20_000, "down");
    const payload = "x".repeat(10_000);
    const started = Date.now();
    u.sock.write(payload);
    await until("client gets all bytes", () => (c.data.length === payload.length ? true : undefined));
    // 10 000 bytes at 20 000 B/s: about 500 ms (ticks of 50 ms).
    expect(Date.now() - started).toBeGreaterThanOrEqual(400);
    expect(c.data).toBe(payload);
  });

  it("resets both ends of the open links, and new links pass", async () => {
    await setup();
    const { c, u } = await open();
    expect(proxy.reset()).toEqual([1]);
    await until("client sees the reset", () => (c.closed ? true : undefined));
    await until("upstream sees the reset", () => (u.closed ? true : undefined));
    expect(c.error).toBe("ECONNRESET");
    expect(u.error).toBe("ECONNRESET");
    expect(proxy.links()[0]).toMatchObject({ clientEnd: "reset by proxy", upstreamEnd: "reset by proxy" });
    const again = await open();
    again.c.sock.write("again");
    await until("the new link passes", () => (again.u.data === "again" ? true : undefined));
  });

  it("makes links half-open: nothing passes, and neither end hears of the other's FIN or RST", async () => {
    await setup();
    const { c, u } = await open();
    proxy.halfOpen();
    c.sock.write("into the void");
    u.sock.write("nor this");
    c.sock.end();
    await sleep(QUIET_MS);
    expect([u.data, u.ended, u.closed, c.data, c.closed]).toEqual(["", false, false, "", false]);
    c.sock.resetAndDestroy();
    await sleep(QUIET_MS);
    expect([u.ended, u.closed, u.error]).toEqual([false, false, null]);
    expect(proxy.openLinks().map((l) => [l.id, l.flow])).toEqual([[1, { up: "drop", down: "drop" }]]);
    // A new connection is a fresh path: it passes.
    const fresh = await open();
    fresh.c.sock.write("fresh");
    await until("the new link passes", () => (fresh.u.data === "fresh" ? true : undefined));
  });

  it("refuses new connections with an RST, or hangs them until it passes again", async () => {
    await setup();
    proxy.setAccept("refuse");
    const refused = track(connect({ port: PROXY_PORT, host: "127.0.0.1" }));
    await until("the refused client is closed", () => (refused.closed ? true : undefined));
    expect(refused.error).toBe("ECONNRESET");
    expect(upstream.conns).toHaveLength(0);

    proxy.setAccept("hang");
    const hung = await client();
    clients.push(hung);
    hung.sock.write("early");
    await sleep(QUIET_MS);
    expect(upstream.conns).toHaveLength(0);
    expect(proxy.openLinks().map((l) => l.hung)).toEqual([true]);
    proxy.setAccept("pass");
    const u = await until("the hung link connects", () => upstream.conns[0]);
    await until("its early bytes arrive", () => (u.data === "early" ? true : undefined));
  });

  it("partitions (open links drop, new ones hang) and heals", async () => {
    await setup();
    const { c, u } = await open();
    expect(proxy.partition()).toEqual([1]);
    c.sock.write("lost in the partition");
    const late = await client();
    clients.push(late);
    late.sock.write("waits");
    await sleep(QUIET_MS);
    expect([u.data, upstream.conns.length]).toEqual(["", 1]);
    proxy.heal();
    c.sock.write("after");
    await until("the old link passes again", () => (u.data === "after" ? true : undefined));
    const u2 = await until("the hung link connects", () => upstream.conns[1]);
    await until("its bytes arrive", () => (u2.data === "waits" ? true : undefined));
  });

  it("loses packets: every byte still comes, in order and once, only later", async () => {
    await setup();
    const { c, u } = await open();
    proxy.lossy(0.2, "up");
    const text = Array.from({ length: 30_000 }, (_, i) => String(i)).join(" ");
    const at = Date.now();
    c.sock.write(text);
    await until("all of it is there", () => (u.data.length >= text.length ? true : undefined), 60_000);
    expect(u.data).toBe(text);
    const { sent, lost } = proxy.links()[0]!.packets.up;
    expect(sent - lost, "packets that got through").toBeGreaterThanOrEqual(Math.ceil(text.length / 1_460));
    expect(lost / sent, `${lost} of ${sent} packets were lost`).toBeGreaterThan(0.1);
    expect(Date.now() - at, "each of them cost a timeout").toBeGreaterThan(lost * 150);
    proxy.heal();
    c.sock.write(" and on");
    await until("the healed link passes", () => (u.data === `${text} and on` ? true : undefined));
  });
});
