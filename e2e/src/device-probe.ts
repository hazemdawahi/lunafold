// A device socket probe (stream.md §1, §4.1): upgrade with a device token, send `hello`, return the `welcome` (or
// error) and close. The harness uses it to check a machine token before any runner exists.
import WebSocket from "ws";
import { ulid } from "./http.ts";
import type { Frame } from "./viewer.ts";

export interface DeviceHello {
  role: "laptop" | "machine";
  appVersion: string;
  os: "darwin" | "linux";
  arch: "arm64" | "amd64";
  paths: { home: string; spaces: Record<string, string>; tmpRoot: string; claudeConfigDir: string; uid: number };
  pathMode: "mirror" | "rewrite" | null;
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
        capabilities: h.role === "machine" ? ["acp"] : ["acp", "sleep_events"],
        held: [],
        heads: {},
      }),
    );
    return await reply;
  } finally {
    ws.close(1000, "normal");
  }
}
