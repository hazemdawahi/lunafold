// Test bed: the handler on the in-memory FilesService fake (webdav.md §12.4) with fake app passwords and a manual clock.
import { FilesError, InMemoryFilesService, symlinkContentIdOf, type FilesPrincipal } from "../../../../contracts/ts/src/files-service.ts";
import { capsFor, DEFAULTS, type Caps, type Entry, type Settings } from "../../../../contracts/ts/src/index.ts";
import { normalizeAppPassword, sha256Hex } from "../auth.ts";
import { handleWebDav, type AppPasswordPrincipal, type WebDavContext } from "../index.ts";
import { parseXml, type XmlElement } from "../xml.ts";

export const ORIGIN = "https://router.test";
export const T0 = Date.UTC(2026, 0, 2, 3, 4, 5);
export const SPACE = "spc_docs";
export const OTHER_SPACE = "spc_other";

/** Obviously fake app passwords (28 alphabet characters after normalization). */
export const PASSWORDS = {
  a: "lfp-fake-aaaa-aaaa-aaaa-aaaa-aaaa-aaaa",
  b: "lfp-fake-bbbb-bbbb-bbbb-bbbb-bbbb-bbbb",
  ro: "lfp-fake-cccc-cccc-cccc-cccc-cccc-cccc",
  other: "lfp-fake-dddd-dddd-dddd-dddd-dddd-dddd",
} as const;
export type User = keyof typeof PASSWORDS;

export const PRINCIPALS: Record<User, AppPasswordPrincipal> = {
  a: { kind: "app_password", id: "apw_a", name: "Phone A", spaces: null, readOnly: false },
  b: { kind: "app_password", id: "apw_b", name: "Tablet B", spaces: null, readOnly: false },
  ro: { kind: "app_password", id: "apw_ro", name: "Reader", spaces: null, readOnly: true },
  other: { kind: "app_password", id: "apw_other", name: "Other only", spaces: [OTHER_SPACE], readOnly: false },
};

export const LAPTOP: FilesPrincipal = { kind: "device", id: "dev_laptop", name: "Laptop", deviceKind: "laptop" };
export const OWNER: FilesPrincipal = { kind: "web_session", id: "wss_owner", name: "Owner", stepUpAt: T0 };

export const basic = (user: string, password: string) => `Basic ${btoa(`${user}:${password}`)}`;

export interface DavInit {
  headers?: Record<string, string>;
  body?: BodyInit | null;
  /** Credentials; null sends none. Default `a`. */
  user?: User | null;
  /** Full URL instead of `ORIGIN + path`. */
  url?: string;
}

export interface BedOptions {
  caps?: Caps;
  caseInsensitive?: boolean;
  massDeleteMinFiles?: number;
  ingestChunkBytes?: number;
}

export class Bed {
  now = T0;
  readonly files: InMemoryFilesService;
  readonly ctx: WebDavContext;
  settings: Settings;
  readonly verifyCalls: { hash: string | null; ip: string | null }[] = [];
  readonly exposed: string[] = [];
  /** Throw this from `verify` instead of answering. */
  verifyError: FilesError | null = null;
  private hashes = new Map<string, AppPasswordPrincipal>();
  private ready: Promise<void>;

  constructor(opts: BedOptions = {}) {
    this.files = new InMemoryFilesService({
      now: () => this.now,
      caps: opts.caps ?? capsFor("paid"),
      spaces: [
        { spaceId: SPACE, name: "Docs", davName: "docs", caseInsensitive: opts.caseInsensitive ?? false, createdAt: T0 - 1000 },
        { spaceId: OTHER_SPACE, name: "Other things", davName: "other", createdAt: T0 - 500 },
      ],
      ...(opts.massDeleteMinFiles !== undefined ? { massDeleteMinFiles: opts.massDeleteMinFiles } : {}),
      ...(opts.ingestChunkBytes !== undefined ? { ingestChunkBytes: opts.ingestChunkBytes } : {}),
    });
    this.settings = {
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
    this.ready = (async () => {
      for (const user of Object.keys(PASSWORDS) as User[]) {
        this.hashes.set(await sha256Hex(normalizeAppPassword(PASSWORDS[user])!), PRINCIPALS[user]);
      }
    })();
    this.ctx = {
      files: this.files,
      appPasswords: {
        verify: async (hash, ip) => {
          this.verifyCalls.push({ hash, ip });
          if (this.verifyError) throw this.verifyError;
          return hash === null ? null : (this.hashes.get(hash) ?? null);
        },
        revokeExposed: async (id) => {
          this.exposed.push(id);
        },
      },
      settings: async () => this.settings,
      origin: ORIGIN,
      now: () => this.now,
    };
  }

  request(method: string, path: string, init: DavInit = {}): Request {
    const headers = new Headers(init.headers);
    const user = init.user === undefined ? "a" : init.user;
    if (user !== null && !headers.has("Authorization")) headers.set("Authorization", basic("lunafold", PASSWORDS[user]));
    return new Request(init.url ?? ORIGIN + path, { method, headers, body: init.body ?? null });
  }

  async dav(method: string, path: string, init: DavInit = {}): Promise<Response> {
    await this.ready;
    return handleWebDav(this.request(method, path, init), this.ctx);
  }

  /** PUT a text body as `user`; returns the response. */
  put(path: string, text: string, init: DavInit = {}): Promise<Response> {
    return this.dav("PUT", path, { ...init, body: text });
  }

  /** LOCK and return the token (throws when the LOCK fails). */
  async lock(path: string, init: DavInit & { depth?: string; scope?: "exclusive" | "shared"; owner?: string; timeout?: string } = {}): Promise<string> {
    const res = await this.lockResponse(path, init);
    if (res.status !== 200 && res.status !== 201) throw new Error(`LOCK ${path} → ${res.status}: ${await res.text()}`);
    return lockTokenOf(res);
  }

  lockResponse(path: string, init: DavInit & { depth?: string; scope?: "exclusive" | "shared"; owner?: string; timeout?: string } = {}): Promise<Response> {
    const owner = init.owner === undefined ? "" : `<D:owner>${init.owner}</D:owner>`;
    const body =
      `<?xml version="1.0" encoding="utf-8"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:${init.scope ?? "exclusive"}/></D:lockscope>` +
      `<D:locktype><D:write/></D:locktype>${owner}</D:lockinfo>`;
    const headers: Record<string, string> = { "Content-Type": "application/xml", ...init.headers };
    if (init.depth !== undefined) headers.Depth = init.depth;
    if (init.timeout !== undefined) headers.Timeout = init.timeout;
    return this.dav("LOCK", path, { ...init, headers, body });
  }

  /** Writes a file directly through FilesService as `principal` (default: the laptop). */
  async seed(path: string, text: string, principal: FilesPrincipal = LAPTOP, extra: { exec?: boolean; mtimeMs?: number } = {}): Promise<Entry> {
    const blob = await this.files.ingest(principal, new Response(text).body ?? emptyStream(), { declaredLength: null, maxBytes: DEFAULTS.webdavPutMaxBytes });
    const current = await this.files.stat(principal, SPACE, path);
    const result = await this.files.commit(principal, SPACE, {
      idempotencyKey: `seed-${path}-${this.now}-${Math.random()}`,
      changes: [
        {
          op: "put",
          path,
          base: current ? { any: true } : { absent: true },
          kind: "file",
          size: blob.size,
          chunks: blob.chunks,
          crc32: blob.crc32,
          contentId: blob.contentId,
          exec: extra.exec ?? false,
          mtimeMs: extra.mtimeMs ?? this.now,
        },
      ],
      options: { autoParents: true, force: principal.kind === "web_session" },
    });
    return result.results[0]!.entry!;
  }

  async seedDir(path: string, principal: FilesPrincipal = LAPTOP): Promise<void> {
    await this.files.commit(principal, SPACE, {
      idempotencyKey: `seed-dir-${path}-${Math.random()}`,
      changes: [{ op: "mkdir", path, base: { absent: true }, mtimeMs: this.now }],
      options: { autoParents: true },
    });
  }

  async seedSymlink(path: string, target: string): Promise<void> {
    await this.files.commit(LAPTOP, SPACE, {
      idempotencyKey: `seed-link-${path}-${Math.random()}`,
      changes: [{ op: "put", path, base: { absent: true }, kind: "symlink", size: target.length, contentId: await symlinkContentIdOf(target), target, mtimeMs: this.now }],
      options: { autoParents: true },
    });
  }

  stat(path: string): Promise<Entry | null> {
    return this.files.stat(LAPTOP, SPACE, path);
  }

  async content(path: string): Promise<string> {
    const read = await this.files.openRead(LAPTOP, SPACE, path);
    return new Response(read.body).text();
  }
}

export const emptyStream = () => new ReadableStream<Uint8Array>({ start: (c) => c.close() });

export function lockTokenOf(res: Response): string {
  const header = res.headers.get("Lock-Token");
  if (header === null) throw new Error("no Lock-Token header");
  return header.replace(/^<|>$/g, "");
}

// -- multistatus parsing ---------------------------------------------------------------------------------------

export interface PropResult {
  status: number;
  el: XmlElement;
}
export interface MsResponse {
  href: string;
  props: Map<string, PropResult>;
  errors: string[];
}

const kids = (el: XmlElement) => el.children.filter((c): c is XmlElement => c.kind === "element");
const text = (el: XmlElement): string => el.children.map((c) => (c.kind === "text" ? c.text : text(c))).join("");
const child = (el: XmlElement, local: string) => kids(el).find((c) => c.uri === "DAV:" && c.local === local);

/** `{ns}name` keys, e.g. `{DAV:}getetag`. */
export async function multistatus(res: Response): Promise<MsResponse[]> {
  const root = parseXml(new TextEncoder().encode(await res.text()));
  if (root.local !== "multistatus") throw new Error(`not a multistatus: ${root.local}`);
  return kids(root).map((r) => {
    const props = new Map<string, PropResult>();
    const errors: string[] = [];
    for (const ps of kids(r).filter((c) => c.local === "propstat")) {
      const status = Number(/HTTP\/1\.1 (\d+)/.exec(text(child(ps, "status")!))![1]);
      for (const p of kids(child(ps, "prop")!)) props.set(`{${p.uri}}${p.local}`, { status, el: p });
      const err = child(ps, "error");
      if (err) errors.push(...kids(err).map((e) => e.local));
    }
    return { href: text(child(r, "href")!), props, errors };
  });
}

export const propText = (r: MsResponse, key: string) => {
  const p = r.props.get(key);
  return p && p.status === 200 ? text(p.el) : undefined;
};
export const xmlText = text;
export const xmlKids = kids;

export const propfindBody = (inner: string) => `<?xml version="1.0" encoding="utf-8"?><D:propfind xmlns:D="DAV:">${inner}</D:propfind>`;
export const proppatchBody = (inner: string) => `<?xml version="1.0" encoding="utf-8"?><D:propertyupdate xmlns:D="DAV:">${inner}</D:propertyupdate>`;
