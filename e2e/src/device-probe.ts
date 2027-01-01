// A device socket probe (stream.md §1, §4.1): upgrade with a device token, send `hello`, return the `welcome` (or
// error) and close. The harness uses it to check a machine token before any runner exists.
import { createHash } from "node:crypto";
import WebSocket from "ws";
import { DEFAULTS, type PowerAdopted, type PowerPlan } from "../../contracts/ts/src/index.ts";
import { ulid } from "./http.ts";
import type { Frame } from "./viewer.ts";

export interface DeviceHello {
  role: "laptop" | "machine";
  appVersion: string;
  os: "darwin" | "linux";
  arch: "arm64" | "amd64";
  paths: { home: string; spaces: Record<string, string>; tmpRoot: string; claudeConfigDir: string; uid: number };
  pathMode: "mirror" | "rewrite" | null;
  /** Without it those of a device that takes no values. */
  capabilities?: string[];
  sealKey?: string;
}

export async function deviceHello(url: string, token: string, ca: string, h: DeviceHello): Promise<Frame> {
  const ws = new WebSocket(`${url.replace(/^http/, "ws")}/v1/ws/device`, "lunafold.v1", {
    headers: { authorization: `Bearer ${token}`, "user-agent": `lunafold/${h.appVersion} (${h.os}/${h.arch}; ${h.role}) +https://github.com/hazemdawahi/lunafold` },
    ca,
    handshakeTimeout: 15_000,
  });
  try {
    await new Promise<void>((resolve, reject) => {
      ws.once("open", () => resolve());
      ws.once("unexpected-response", (_req, res) => reject(new Error(`device upgrade refused: ${res.statusCode}`)));
      ws.once("error", reject);
    });
    const id = ulid();
    const reply = new Promise<Frame>((resolve, reject) => {
      ws.on("message", (data) => {
        const f = JSON.parse(data.toString()) as Frame;
        if (f.replyTo === id) resolve(f);
      });
      ws.once("close", (code, reason) => reject(new Error(`device socket closed ${code} ${reason.toString()}`)));
    });
    ws.send(
      JSON.stringify({
        v: 1,
        type: "hello",
        id,
        ts: Date.now(),
        instanceId: ulid(),
        role: h.role,
        appVersion: h.appVersion,
        os: h.os,
        arch: h.arch,
        agents: [],
        paths: h.paths,
        pathMode: h.pathMode,
        capabilities: h.capabilities ?? (h.role === "machine" ? ["acp"] : ["acp", "sleep_events"]),
        ...(h.sealKey !== undefined && { sealKey: h.sealKey }),
        held: [],
        heads: {},
      }),
    );
    return await reply;
  } finally {
    ws.close(1000, "normal");
  }
}

/** `PowerPlan.Hash` (power.md §5.2): which server a plan names. */
export function planHash(plan: { machineId: string; provider: string; id?: string; region?: string; zone?: string; project?: string; account?: string; card?: { mac: string } }): string {
  const { machineId, provider, id, region, zone, project, account, card } = plan;
  const ids = Object.entries({ account, id, mac: card?.mac, machineId, project, provider, region, zone }).filter(([, v]) => v !== undefined); // sorted by name
  return createHash("sha256").update(JSON.stringify(Object.fromEntries(ids))).digest("hex");
}

/**
 * A laptop that stays connected and says that it has adopted every server the router names (`machine.plans`, power.md
 * §13), so that the router offers the stop of one that powers itself off. It carries out nothing.
 */
export async function adoptingLaptop(url: string, token: string, ca: string, spaces: Record<string, string>): Promise<WebSocket> {
  const ws = new WebSocket(`${url.replace(/^http/, "ws")}/v1/ws/device`, "lunafold.v1", { headers: { authorization: `Bearer ${token}` }, ca, handshakeTimeout: 15_000 });
  const send = (type: string, more: Record<string, unknown>): void => ws.send(JSON.stringify({ v: 1, type, id: ulid(), ts: Date.now(), ...more }));
  let powers: PowerAdopted[] = [];
  let next = 0;
  let later: NodeJS.Timeout | undefined;
  // The router drops a status that comes too soon after the last one, so the newest list waits for its turn.
  const status = (): void => {
    later = undefined;
    next = Date.now() + DEFAULTS.deviceStatusMinIntervalMs + 1_000;
    send("device.status", { status: { sync: { state: "idle", namespaces: [], guards: [] }, agents: [], diskFreeBytes: 1e11, uptimeS: 60, warnings: [], powers } });
  };
  ws.on("message", (data) => {
    const m = JSON.parse(data.toString()) as Frame & { servers?: { plan: PowerPlan }[] };
    if (m.type !== "machine.plans") return;
    send("ack", { replyTo: m.id });
    powers = (m.servers ?? []).map(({ plan }) => ({ machineId: plan.machineId, planHash: planHash(plan) }));
    later ??= setTimeout(status, Math.max(0, next - Date.now()));
  });
  await new Promise<void>((resolve, reject) => {
    ws.once("open", () => resolve());
    ws.once("error", reject);
  });
  send("hello", {
    instanceId: ulid(),
    role: "laptop",
    appVersion: "0.0.0",
    os: "darwin",
    arch: "arm64",
    agents: [],
    paths: { home: "/Users/alice", spaces, tmpRoot: "/private/tmp/claude-501", claudeConfigDir: "/Users/alice/.claude", uid: 501 },
    pathMode: null,
    capabilities: ["acp", "sleep_events", "power"],
    held: [],
    heads: {},
  });
  const pings = setInterval(() => ws.readyState === WebSocket.OPEN && ws.send('{"v":1,"type":"ping"}'), 25_000);
  ws.once("close", () => {
    clearInterval(pings);
    clearTimeout(later);
  });
  return ws;
}
