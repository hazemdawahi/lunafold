// The router as a sender of pushes (push.md §6): its key, the browsers' addresses, its signed tokens and one delivery.
// Whoever has an address can write to that browser, so it goes into no log and no answer.
import { DEFAULTS, type PushAddress, type PushKeys, type PushMessage } from "../../../../contracts/ts/src/index.ts";
import { now } from "../../lib/clock.ts";
import { base64url } from "../../lib/crypto.ts";
import { newId } from "../../lib/ids.ts";
import type { Db } from "../db.ts";
import { encrypt, localPushUrl, newKeyPair, post, publicKeyOf, pushUrl, signToken, type Answer } from "./webpush.ts";

export interface StoredAddress extends PushAddress, PushKeys {
  endpoint: string;
  /** The web session that sent it last, and that session's passkey: the address goes with either (auth.md §5). */
  wssId: string;
  passkeyId: string;
}

/** What is left of an address whose browser the owner turned off from another one, until that browser learns it. */
interface Removed {
  pushId: string;
  seenAt: number;
  removed: true;
}

/** The signed tokens by push service, each with the key that signed it. */
type Tokens = Record<string, { token: string; exp: number; key: string }>;

export interface Delivery {
  title: string;
  body: string;
  /** The page a tap opens: a path of this origin. */
  path: string;
  /** What the notification is about: a newer one about the same takes its place where the system does that. */
  about: string;
  urgency: "high" | "normal";
  ttlS: number;
}

export class Sender {
  private readonly local: string | null;

  constructor(
    private readonly db: Db,
    private readonly origin: string,
    localUrl: string | undefined,
  ) {
    this.local = localPushUrl(localUrl);
  }

  // -- addresses ----------------------------------------------------------------------------------------

  /** By their ids, so the oldest comes first. */
  private rows(): (StoredAddress | Removed)[] {
    return this.db.all<{ data: string }>("SELECT data FROM push_addr ORDER BY id").map((r) => JSON.parse(r.data) as StoredAddress | Removed);
  }

  addresses(): StoredAddress[] {
    return this.rows().filter((a): a is StoredAddress => !("removed" in a));
  }

  /** The ids of the browsers that were turned off from another one and do not know it yet. */
  removed(): string[] {
    return this.rows().flatMap((a) => ("removed" in a ? [a.pushId] : []));
  }

  get(pushId: string): StoredAddress | null {
    return this.addresses().find((a) => a.pushId === pushId) ?? null;
  }

  private save(a: StoredAddress | Removed): void {
    this.db.run("INSERT INTO push_addr (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", a.pushId, JSON.stringify(a));
  }

  /**
   * A browser sent its address: the endpoint is the key. Sent again it writes a row only when something changed or
   * `pushSeenIntervalMs` has passed. One row more than `pushAddressesMax` takes the place of the one seen the longest ago.
   */
  put(a: Omit<StoredAddress, "pushId" | "seenAt" | "refused">, at: number): { address: StoredAddress; created: boolean } {
    const old = this.addresses().find((x) => x.endpoint === a.endpoint);
    const seenAt = old !== undefined && at - old.seenAt < DEFAULTS.pushSeenIntervalMs ? old.seenAt : at;
    const address: StoredAddress = { pushId: old?.pushId ?? newId("psh_", at), seenAt, ...a };
    if (old === undefined) {
      const all = this.rows().sort((x, y) => x.seenAt - y.seenAt);
      const longest = all.slice(0, Math.max(0, all.length + 1 - DEFAULTS.pushAddressesMax));
      this.drop((x) => longest.some((l) => l.pushId === x.pushId));
    }
    if (JSON.stringify(address) !== JSON.stringify(old)) this.save(address);
    return { address, created: old === undefined };
  }

  /** Deletes the rows that match; returns how many. What was removed has only its id and its time. */
  drop(which: (a: Partial<StoredAddress> & Pick<StoredAddress, "pushId" | "seenAt">) => boolean): number {
    const gone = this.rows().filter(which);
    for (const a of gone) this.db.run("DELETE FROM push_addr WHERE id = ?", a.pushId);
    return gone.length;
  }

  /** The owner turns that browser off from another one: its address goes, and its id tells it at its next opening. */
  turnOff(pushId: string, at: number): boolean {
    const known = this.get(pushId) !== null;
    if (known) this.save({ pushId, seenAt: at, removed: true });
    return known;
  }

  // -- key and tokens -------------------------------------------------------------------------------------

  /** The key pair, made at its first use. Two first calls can meet at the await: the pair stored first stays. */
  private async key(): Promise<JsonWebKey> {
    const kept = this.db.getMeta<JsonWebKey>("push_key");
    if (kept !== null) return kept;
    const made = await newKeyPair();
    const first = this.db.getMeta<JsonWebKey>("push_key");
    if (first === null) this.db.setMeta("push_key", made);
    return first ?? made;
  }

  async publicKey(): Promise<string> {
    return publicKeyOf(await this.key());
  }

  /** Kept in the database and used until shortly before its end: Apple asks for no new one more than once an hour. */
  private async token(key: JsonWebKey, aud: string): Promise<string> {
    const kept = () => {
      const s = now() / 1000 + DEFAULTS.pushTokenRenewBeforeS;
      const all = Object.entries(this.db.getMeta<Tokens>("push_tokens") ?? {});
      return Object.fromEntries(all.filter(([, t]) => t.exp > s && t.key === key.x));
    };
    const known = kept()[aud];
    if (known !== undefined) return known.token;
    const exp = Math.floor(now() / 1000) + DEFAULTS.pushTokenTtlS;
    const token = await signToken(key, aud, exp);
    const others = kept(); // another delivery can have signed one meanwhile
    if (others[aud] === undefined) this.db.setMeta("push_tokens", { ...others, [aud]: { token, exp, key: key.x! } } satisfies Tokens);
    return others[aud]?.token ?? token;
  }

  /** Recovery (auth.md §6): the key goes, and every address with it. */
  wipe(): void {
    for (const k of ["push_key", "push_tokens"]) this.db.deleteMeta(k);
    this.drop(() => true);
  }

  // -- delivery --------------------------------------------------------------------------------------------

  /** One push to one browser. Whatever goes wrong on the way counts as no answer, which is tried again. */
  async deliver(to: StoredAddress, d: Delivery): Promise<Answer> {
    const answer = await this.send(to, d).catch((): Answer => ({ result: "unreachable", retryAfterMs: 0 }));
    const kept = this.get(to.pushId);
    if (kept === null || answer.result === "unreachable") return answer;
    if (answer.result === "gone") this.drop((a) => a.pushId === to.pushId);
    else if (answer.result === "refused") this.save({ ...kept, refused: true });
    else if (kept.refused === true) {
      delete kept.refused;
      this.save(kept);
    }
    return answer;
  }

  private async send(to: StoredAddress, d: Delivery): Promise<Answer> {
    const url = pushUrl(to.endpoint);
    if (url === null) return { result: "refused", retryAfterMs: 0 };
    const about = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(d.about));
    const tag = base64url(new Uint8Array(about)).slice(0, 32);
    const message: PushMessage = { web_push: 8030, notification: { title: d.title, body: d.body, navigate: this.origin + d.path, tag, renotify: true } };
    const key = await this.key();
    const headers = {
      "Content-Type": "application/octet-stream",
      "Content-Encoding": "aes128gcm",
      TTL: String(d.ttlS),
      Urgency: d.urgency,
      Topic: tag,
      Authorization: `vapid t=${await this.token(key, url.origin)}, k=${publicKeyOf(key)}`,
    };
    return post(url, headers, await encrypt(to, JSON.stringify(message)), this.local, now());
  }
}
