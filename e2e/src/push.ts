// The makers' push services and the browsers behind them, as one HTTP server on 127.0.0.1 (push.md §9). The router sends
// every push here (LOCAL_PUSH_URL) and names the real address in `Lunafold-Push-To`; no push leaves this machine. The
// server has the browsers' private keys: a push counts only when its token verifies (RFC 8292) and its text decrypts
// (RFC 8291), as in the browser.
import { randomBytes, webcrypto } from "node:crypto";
import { createServer, type IncomingHttpHeaders, type IncomingMessage } from "node:http";
import type { AddPushAddressRequest, PushKeys, PushMessage } from "../../contracts/ts/src/index.ts";

export interface Push {
  at: number;
  headers: IncomingHttpHeaders;
  message: PushMessage;
}

interface Browser {
  privateKey: webcrypto.CryptoKey;
  keys: PushKeys;
  /** The router's key the browser subscribed with. */
  publicKey: string;
}

const { subtle } = webcrypto;
const ECDH = { name: "ECDH", namedCurve: "P-256" };
const base64url = (b: ArrayBuffer | Buffer) => Buffer.from(b as ArrayBuffer).toString("base64url");
const bytes = (s: string) => Buffer.from(s, "base64url");

export class FakePushService {
  /** Every push, in the order it came. */
  readonly got: Push[] = [];
  /** What was wrong with a request; the router sees a refusal. */
  readonly wrong: unknown[] = [];
  readonly url: string;
  private readonly port: number;
  private readonly browsers = new Map<string, Browser>();
  private readonly server = createServer((req, res) => {
    this.read(req).then(
      (push) => {
        this.got.push(push);
        res.writeHead(201).end();
      },
      (err: unknown) => {
        this.wrong.push(err);
        res.writeHead(400).end();
      },
    );
  });

  constructor(port: number) {
    this.port = port;
    this.url = `http://127.0.0.1:${port}`;
  }

  async listen(): Promise<void> {
    await new Promise<void>((resolve, reject) => {
      this.server.once("error", reject);
      this.server.listen(this.port, "127.0.0.1", resolve);
    });
  }

  async close(): Promise<void> {
    this.server.closeAllConnections();
    await new Promise<void>((resolve) => this.server.close(() => resolve()));
  }

  /** A new browser: what its `pushManager.subscribe({ applicationServerKey: publicKey })` gives the page. */
  async subscribe(publicKey: string): Promise<AddPushAddressRequest> {
    const pair = (await subtle.generateKey(ECDH, true, ["deriveBits"])) as webcrypto.CryptoKeyPair;
    const keys = { p256dh: base64url((await subtle.exportKey("raw", pair.publicKey)) as ArrayBuffer), auth: base64url(randomBytes(16)) };
    const endpoint = `https://web.push.apple.com/${base64url(randomBytes(24))}`;
    this.browsers.set(endpoint, { privateKey: pair.privateKey, keys, publicKey });
    return { endpoint, keys };
  }

  private async read(req: IncomingMessage): Promise<Push> {
    const at = Date.now();
    const body: Buffer[] = [];
    for await (const part of req) body.push(part as Buffer);
    const endpoint = String(req.headers["lunafold-push-to"]);
    const browser = this.browsers.get(endpoint);
    if (browser === undefined) throw new Error(`a push to ${endpoint}, which no browser has`);
    await checkToken(String(req.headers.authorization), new URL(endpoint).origin, browser.publicKey);
    return { at, headers: req.headers, message: JSON.parse(await decrypt(Buffer.concat(body), browser)) as PushMessage };
  }
}

async function checkToken(authorization: string, service: string, publicKey: string): Promise<void> {
  const [, token = "", key] = /^vapid t=([\w.-]+), k=([\w-]+)$/.exec(authorization) ?? [];
  const [head = "", claims = "", signature = ""] = token.split(".");
  if (key !== publicKey) throw new Error("the token is not of the key the browser subscribed with");
  const verify = await subtle.importKey("raw", bytes(publicKey), { name: "ECDSA", namedCurve: "P-256" }, false, ["verify"]);
  if (!(await subtle.verify({ name: "ECDSA", hash: "SHA-256" }, verify, bytes(signature), Buffer.from(`${head}.${claims}`)))) throw new Error("the token's signature is wrong");
  const { aud, exp } = JSON.parse(bytes(claims).toString()) as { aud: string; exp: number };
  if (aud !== service || exp * 1000 < Date.now()) throw new Error(`the token is for ${aud} until ${exp}`);
}

async function decrypt(body: Buffer, browser: Browser): Promise<string> {
  // RFC 8188 §2.1: the salt, the record size, the length of the sender's key and that key; then the one record.
  const [salt, sender, record] = [body.subarray(0, 16), body.subarray(21, 86), body.subarray(86)];
  const hkdf = async (from: Uint8Array, ikm: Uint8Array, info: Uint8Array, length: number): Promise<ArrayBuffer> =>
    subtle.deriveBits({ name: "HKDF", hash: "SHA-256", salt: from, info }, await subtle.importKey("raw", ikm, "HKDF", false, ["deriveBits"]), length * 8);
  const shared = await subtle.deriveBits({ name: "ECDH", public: await subtle.importKey("raw", sender, ECDH, false, []) }, browser.privateKey, 256);
  const info = Buffer.concat([Buffer.from("WebPush: info\0"), bytes(browser.keys.p256dh), sender]);
  const ikm = new Uint8Array(await hkdf(bytes(browser.keys.auth), new Uint8Array(shared), info, 32));
  const key = await subtle.importKey("raw", await hkdf(salt, ikm, Buffer.from("Content-Encoding: aes128gcm\0"), 16), "AES-GCM", false, ["decrypt"]);
  const iv = await hkdf(salt, ikm, Buffer.from("Content-Encoding: nonce\0"), 12);
  const text = Buffer.from(await subtle.decrypt({ name: "AES-GCM", iv }, key, record));
  // The text ends at the delimiter 2 of the last record; zeros follow it.
  return text.subarray(0, text.lastIndexOf(2)).toString();
}
