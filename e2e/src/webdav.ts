// A WebDAV client as a phone app uses it (webdav.md): Basic auth with an app password, PROPFIND, GET, PUT with
// If-Match / If-None-Match / If headers, LOCK and UNLOCK, MOVE, DELETE, MKCOL. Multistatus bodies are parsed with
// saxes (the parser the router uses).
import { SaxesParser } from "saxes";
import { ANSWER_MS } from "./http.ts";

const DAV = "DAV:";

export interface DavResponse {
  status: number;
  headers: Headers;
  body: Buffer;
}

export interface DavEntry {
  href: string;
  /** Path below the space root, decoded (`""` = the space root). */
  path: string;
  isCollection: boolean;
  /** `{namespace}localName` → text of the properties found with status 200. */
  props: Map<string, string>;
}

export class DavClient {
  readonly base: string;
  readonly davName: string;
  private readonly auth: string;

  /** `base` = router URL; requests go to `/dav/<davName>/…`. */
  constructor(base: string, davName: string, password: string, username = "lunafold") {
    this.base = base;
    this.davName = davName;
    this.auth = `Basic ${Buffer.from(`${username}:${password}`).toString("base64")}`;
  }

  /** Absolute URL of `path` (slash-separated, relative to the space root). */
  url(path: string, collection = false): string {
    const segs = path.split("/").filter((s) => s !== "").map(encodeURIComponent);
    const rel = segs.join("/");
    return `${this.base}/dav/${encodeURIComponent(this.davName)}/${rel}${collection && rel !== "" ? "/" : ""}`;
  }

  /** A ReadableStream body goes out chunked (no Content-Length), as clients that stream uploads send it. */
  async request(
    method: string,
    path: string,
    opts: { headers?: Record<string, string>; body?: string | Buffer | ReadableStream<Uint8Array>; collection?: boolean } = {},
  ): Promise<DavResponse> {
    const headers: Record<string, string> = { authorization: this.auth, "user-agent": "Owlfiles/12.4 (iPhone; Lunafold-E2E)", ...opts.headers };
    const init: RequestInit & { duplex?: "half" } = { method, headers, redirect: "manual", signal: AbortSignal.timeout(ANSWER_MS) };
    if (opts.body instanceof ReadableStream) {
      init.body = opts.body;
      init.duplex = "half";
    } else if (opts.body !== undefined) init.body = typeof opts.body === "string" ? opts.body : new Uint8Array(opts.body);
    const res = await fetch(this.url(path, opts.collection ?? false), init);
    return { status: res.status, headers: res.headers, body: Buffer.from(await res.arrayBuffer()) };
  }

  async propfind(path: string, depth: 0 | 1, collection = true): Promise<DavEntry[]> {
    const body =
      '<?xml version="1.0" encoding="utf-8"?><D:propfind xmlns:D="DAV:"><D:prop><D:resourcetype/><D:getetag/>' +
      "<D:getcontentlength/><D:getlastmodified/><D:lockdiscovery/></D:prop></D:propfind>";
    const res = await this.request("PROPFIND", path, {
      headers: { depth: String(depth), "content-type": "application/xml; charset=utf-8" },
      body,
      collection,
    });
    if (res.status !== 207) throw new Error(`PROPFIND ${path}: ${res.status} ${res.body.toString("utf8").slice(0, 300)}`);
    return parseMultistatus(res.body.toString("utf8"), this.davName);
  }

  async get(path: string): Promise<{ status: number; etag: string | null; body: Buffer }> {
    const res = await this.request("GET", path);
    return { status: res.status, etag: res.headers.get("etag"), body: res.body };
  }

  async put(path: string, body: string | Buffer, h: { ifMatch?: string; ifNoneMatch?: string; if?: string } = {}): Promise<{ status: number; etag: string | null }> {
    const headers: Record<string, string> = { "content-type": "application/octet-stream" };
    if (h.ifMatch !== undefined) headers["if-match"] = h.ifMatch;
    if (h.ifNoneMatch !== undefined) headers["if-none-match"] = h.ifNoneMatch;
    if (h.if !== undefined) headers.if = h.if;
    const res = await this.request("PUT", path, { headers, body });
    return { status: res.status, etag: res.headers.get("etag") };
  }

  async lock(path: string, timeoutS = 600): Promise<{ status: number; token: string | null }> {
    const body =
      '<?xml version="1.0" encoding="utf-8"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope>' +
      "<D:locktype><D:write/></D:locktype><D:owner>e2e phone</D:owner></D:lockinfo>";
    const res = await this.request("LOCK", path, {
      headers: { depth: "0", timeout: `Second-${timeoutS}`, "content-type": "application/xml; charset=utf-8" },
      body,
    });
    const header = res.headers.get("lock-token");
    return { status: res.status, token: header === null ? null : header.replace(/^<|>$/g, "") };
  }

  async unlock(path: string, token: string): Promise<number> {
    return (await this.request("UNLOCK", path, { headers: { "lock-token": `<${token}>` } })).status;
  }

  async move(from: string, to: string, h: { overwrite?: boolean; if?: string } = {}): Promise<number> {
    const headers: Record<string, string> = { destination: this.url(to) };
    if (h.overwrite !== undefined) headers.overwrite = h.overwrite ? "T" : "F";
    if (h.if !== undefined) headers.if = h.if;
    return (await this.request("MOVE", from, { headers })).status;
  }

  async delete(path: string): Promise<number> {
    return (await this.request("DELETE", path)).status;
  }

  async mkcol(path: string): Promise<number> {
    return (await this.request("MKCOL", path, { collection: true })).status;
  }
}

/** Parses a 207 multistatus into entries (properties with a 200 propstat only). */
export function parseMultistatus(xml: string, davName: string): DavEntry[] {
  const parser = new SaxesParser({ xmlns: true });
  const out: DavEntry[] = [];
  const stack: string[] = [];
  let text = "";
  let cur: { href: string; props: Map<string, string>; collection: boolean } | null = null;
  let propstat: { props: Map<string, string>; collection: boolean; status: number } | null = null;
  parser.on("opentag", (tag) => {
    const name = `{${tag.uri}}${tag.local}`;
    stack.push(name);
    text = "";
    if (name === `{${DAV}}response`) cur = { href: "", props: new Map(), collection: false };
    else if (name === `{${DAV}}propstat`) propstat = { props: new Map(), collection: false, status: 0 };
    else if (name === `{${DAV}}collection` && stack.includes(`{${DAV}}resourcetype`) && propstat !== null) propstat.collection = true;
  });
  parser.on("text", (t) => {
    text += t;
  });
  parser.on("closetag", (tag) => {
    const name = `{${tag.uri}}${tag.local}`;
    stack.pop();
    const parent = stack[stack.length - 1];
    if (name === `{${DAV}}href` && parent === `{${DAV}}response` && cur !== null) cur.href = text.trim();
    else if (name === `{${DAV}}status` && parent === `{${DAV}}propstat` && propstat !== null) propstat.status = Number(text.trim().split(" ")[1]);
    else if (parent === `{${DAV}}prop` && propstat !== null) propstat.props.set(name, text.trim());
    else if (name === `{${DAV}}propstat` && cur !== null && propstat !== null) {
      if (propstat.status === 200) {
        for (const [k, v] of propstat.props) cur.props.set(k, v);
        if (propstat.collection) cur.collection = true;
      }
      propstat = null;
    } else if (name === `{${DAV}}response` && cur !== null) {
      out.push({ href: cur.href, path: hrefPath(cur.href, davName), isCollection: cur.collection, props: cur.props });
      cur = null;
    }
    text = "";
  });
  parser.write(xml).close();
  return out;
}

function hrefPath(href: string, davName: string): string {
  const p = href.startsWith("http") ? new URL(href).pathname : href;
  const segs = p.split("/").filter((s) => s !== "").map(decodeURIComponent);
  if (segs[0] !== "dav" || segs[1]?.toLowerCase() !== davName.toLowerCase()) throw new Error(`href ${href} is outside /dav/${davName}/`);
  return segs.slice(2).join("/");
}
