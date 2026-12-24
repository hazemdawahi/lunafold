// Dev harness, never deployed: the WebDAV handler on the in-memory FilesService fake under `wrangler dev`, for litmus,
// rclone and the Worker-side hashing measurement (webdav.md §8, IM-22). State lives in the isolate and resets when
// wrangler restarts. How to run it: docs/build/B3.md ("Dev harness").
import { crc32 as jsCrc32, InMemoryFilesService } from "../../../../contracts/ts/src/files-service.ts";
import { capsFor, DEFAULTS, type Settings } from "../../../../contracts/ts/src/index.ts";
import { normalizeAppPassword, sha256Hex } from "../auth.ts";
import { handleWebDav, type AppPasswordPrincipal, type WebDavContext } from "../index.ts";

interface Env {
  /** `free` or `paid`: the plan caps the fake reports (config.md §8). */
  HARNESS_PLAN?: string;
}

/** Obviously fake test credentials (a Worker module exports handlers only); user name: any non-empty string. */
const HARNESS_PASSWORD = "lfp-fake-test-0000-0000-0000-0000-0000";

const PRINCIPAL: AppPasswordPrincipal = { kind: "app_password", id: "apw_harness", name: "Harness", spaces: null, readOnly: false };
const SETTINGS: Settings = {
  mode: "laptop",
  pathMode: "mirror",
  sessionRecentDays: DEFAULTS.sessionRecentDays,
  massDeleteMinFiles: DEFAULTS.massDeleteMinFiles,
  massDeletePercent: DEFAULTS.massDeletePercent,
  historyRetentionDays: DEFAULTS.historyRetentionDays,
  webdavLockTimeoutDefaultS: DEFAULTS.webdavLockTimeoutDefaultS,
  storageBudgetBytes: DEFAULTS.storageBudgetBytes,
  awaitingInputMaxS: DEFAULTS.awaitingInputMaxS,
  turnMaxDurationS: DEFAULTS.turnMaxDurationS,
  machineDailyRunMaxS: DEFAULTS.machineDailyRunMaxS,
  apiSpendDailyMaxUsd: DEFAULTS.apiSpendDailyMaxUsd,
  machineSize: "small",
  machineRegion: null,
};

let files: InMemoryFilesService | null = null;
const passwordHash = sha256Hex(normalizeAppPassword(HARNESS_PASSWORD)!);

function filesFor(env: Env): InMemoryFilesService {
  files ??= new InMemoryFilesService({
    caps: capsFor(env.HARNESS_PLAN === "free" ? "free" : "paid"),
    spaces: [
      { spaceId: "spc_litmus", name: "Litmus", davName: "litmus" },
      { spaceId: "spc_rclone", name: "Rclone", davName: "rclone", caseInsensitive: false },
    ],
  });
  return files;
}

function context(env: Env, request: Request): WebDavContext {
  return {
    files: filesFor(env),
    appPasswords: {
      verify: async (hash) => (hash !== null && hash === (await passwordHash) ? PRINCIPAL : null),
      revokeExposed: async (id) => console.log(`harness: revokeExposed(${id})`),
    },
    settings: async () => SETTINGS,
    origin: new URL(request.url).origin,
    now: () => Date.now(),
  };
}

type Crc32 = (data: Uint8Array, value?: number) => number;

async function nodeCrc32(): Promise<Crc32 | null> {
  try {
    const zlib = (await import("node:zlib" as string)) as { crc32?: Crc32 };
    return typeof zlib.crc32 === "function" ? zlib.crc32 : null;
  } catch {
    return null;
  }
}

/**
 * `POST /bench/hash[?crc=js]`: hashes the body as webdav.md §8 describes (workerChunkBytes buffers, SHA-256 each,
 * CRC-32 continued with node:zlib when present) and stores nothing. Time it from outside against an empty body.
 */
async function benchHash(request: Request): Promise<Response> {
  const native = new URL(request.url).searchParams.get("crc") === "js" ? null : await nodeCrc32();
  const crc32: Crc32 = native ?? ((data, value) => jsCrc32(data, value));
  const buffer = new Uint8Array(DEFAULTS.workerChunkBytes);
  let fill = 0;
  let size = 0;
  let crc = 0;
  let chunks = 0;
  const flush = async () => {
    const part = buffer.subarray(0, fill);
    await crypto.subtle.digest("SHA-256", part);
    crc = crc32(part, crc);
    chunks++;
    fill = 0;
  };
  const reader = (request.body ?? new ReadableStream<Uint8Array>({ start: (c) => c.close() })).getReader();
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    for (let offset = 0; offset < value.byteLength; ) {
      const n = Math.min(buffer.byteLength - fill, value.byteLength - offset);
      buffer.set(value.subarray(offset, offset + n), fill);
      fill += n;
      offset += n;
      size += n;
      if (fill === buffer.byteLength) await flush();
    }
  }
  if (fill > 0) await flush();
  return Response.json({ size, chunks, crc32: (crc >>> 0).toString(16).padStart(8, "0"), crcSource: native ? "node:zlib" : "files-service.ts" });
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    if (new URL(request.url).pathname === "/bench/hash" && request.method === "POST") return benchHash(request);
    return handleWebDav(request, context(env, request));
  },
} satisfies ExportedHandler<Env>;
