// Another computer joins, with signatures (trust.md §4.2 and §15): the hub is a letter box. It keeps the first text of each
// step and hands all of them to both sides, who check everything themselves: the number, the keys and the list. Nothing in
// here lets a computer in: that is a signed list alone (lists.ts), and only then its key gets a token.
import { DEFAULTS, joinedDeviceId, type JoinRequest, type Signed } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { newId } from "../lib/ids.ts";
import { sha256HexSync } from "../lib/sha256.ts";
import type { App } from "./app.ts";
import { notFound } from "./http.ts";
import { wasCut } from "./values.ts";

export const JOIN_STEPS = ["commit", "answer", "open", "ready", "no"] as const;
export type JoinStep = (typeof JOIN_STEPS)[number];

export interface JoinCommit {
  name: string;
  day: string;
  seal: string;
  commit: string;
}

/** `POST /v1/join-requests` without `numberSha256`. */
export interface JoinAsk {
  os: "darwin" | "linux" | "windows";
  arch: "arm64" | "amd64";
  appVersion: string;
  claimSha256: string;
  accountProof: string;
  roomBytes?: number;
}

interface Stored extends Omit<JoinAsk, "accountProof" | "roomBytes"> {
  requestId: string;
  /** SHA-256 of the proof that it came with. */
  key: string;
  createdAt: number;
  expiresAt: number;
  steps: Partial<Record<JoinStep, unknown>>;
  /** The computer whose person opened the question. */
  answeredBy?: string;
}

export type JoinStands = "asks" | "in" | "no" | "ended";

/** What has to be there before a step. */
const AFTER: Record<Exclude<JoinStep, "no">, JoinStep | null> = { commit: null, answer: "commit", open: "answer", ready: "open" };

const TTL = DEFAULTS.joinRequestTtlMs;
const refused = (state: string) => new FilesError("invalid_state", "the request does not stand so", { state });
const over = () => new FilesError("expired", "the request is over");
/** One answer for a wrong claim and for a request that is not there: a stranger learns nothing. */
const wrongClaim = () => new FilesError("code_invalid", "the code is unknown, used or expired");

export class JoinSteps {
  constructor(
    private readonly app: App,
    /** Counts the proof of the Cloudflare account and uses it up; false: it is none. */
    private readonly takeProof: (proof: string, at: number) => boolean,
  ) {}

  /** Whether this workspace has a list of machines: then no passkey of the hub lets a computer in. */
  on(): boolean {
    return this.app.lists.newest() !== null;
  }

  /** `null`: the proof is none, or is used already. */
  ask(b: JoinAsk, at: number): Record<string, unknown> | null {
    const { accountProof, roomBytes, ...asked } = b;
    const key = sha256HexSync(accountProof);
    return this.app.run(() => {
      this.clean(at);
      const rows = this.rows();
      // The answer was lost, and the same computer asks again.
      const same = rows.find((j) => j.key === key && j.claimSha256 === b.claimSha256);
      if (same !== undefined && this.stands(same, at) === "asks") return this.opened(same);
      const open = rows.filter((j) => this.stands(j, at) === "asks");
      if (open.length >= DEFAULTS.joinRequestsOpenMax) {
        throw new FilesError("rate_limited", "other computers wait for the owner already", { retryAfterMs: Math.max(1000, Math.min(...open.map((j) => j.expiresAt)) - at) });
      }
      if (!this.takeProof(accountProof, at)) return null;
      if (!this.on()) throw refused("no_list");
      if (roomBytes !== undefined && this.app.keep.bytesFor(this.app.files.firstSpace()) > roomBytes) throw refused("disk_too_small");
      const j: Stored = { requestId: newId("jrq_", at), ...asked, key, createdAt: at, expiresAt: at + TTL, steps: {} };
      this.save(j);
      return this.opened(j);
    });
  }

  private opened(j: Stored): Record<string, unknown> {
    return { requestId: j.requestId, host: this.app.rpId, expiresAt: j.expiresAt, deploymentId: this.app.deployment()!.deploymentId, deviceId: joinedDeviceId(j.requestId) };
  }

  /** The request with this claim, for the computer that made it; throws for any other. */
  mine(id: string, claim: string | undefined): Stored {
    const j = this.find(id);
    if (j === null || claim === undefined || sha256HexSync(claim) !== j.claimSha256) throw wrongClaim();
    return j;
  }

  /** For `DeploymentStatus.joins`: those that a computer can open a question for. */
  waiting(at: number): JoinRequest[] {
    return this.rows()
      .filter((j) => this.stands(j, at) === "asks" && j.steps.commit !== undefined)
      .map((j) => ({ requestId: j.requestId, via: "account", state: "asks", name: (j.steps.commit as JoinCommit).name, os: j.os, arch: j.arch, createdAt: j.createdAt, expiresAt: j.expiresAt }));
  }

  /** `GET /v1/join-requests/{id}`. What stands beside the steps is a hint: neither side acts on it. */
  view(j: Stored, at: number): Record<string, unknown> {
    const state = this.stands(j, at);
    // One that is over says how it ended, and nothing else.
    if (state === "no" || state === "ended") return { state, expiresAt: j.expiresAt, deviceId: joinedDeviceId(j.requestId), on: [], icon: [], steps: j.steps.no === undefined ? {} : { no: j.steps.no } };
    const list = this.app.lists.newest();
    const isOn = (id: string): boolean => this.app.hub.connected(id) || wasCut(this.app, id);
    const on = (list?.machines ?? []).filter((m) => m.kind === "computer" && m.id !== joinedDeviceId(j.requestId) && isOn(m.id));
    const icon = on.filter((m) => ["darwin", "windows"].includes(this.app.devices.get(m.id)?.os ?? "")); // the words there can name Lunafold's icon
    const names = (of: typeof on): string[] => of.map((m) => m.name);
    return { state, expiresAt: j.expiresAt, deviceId: joinedDeviceId(j.requestId), on: names(on), icon: names(icon), ...(j.answeredBy === undefined ? {} : { answeredBy: j.answeredBy }), steps: j.steps, ...(state === "in" ? this.app.joins.about() : {}) };
  }

  find(id: string): Stored | null {
    const row = this.app.db.one<{ data: string }>("SELECT data FROM joinstep WHERE id = ?", id);
    return row === null ? null : (JSON.parse(row.data) as Stored);
  }

  /** `PUT /v1/join-requests/{id}/steps/{step}`. `by`: the computer that is on; absent: the new one. */
  put(j: Stored, step: JoinStep, body: unknown, by: string | undefined, at: number): void {
    const has = j.steps[step];
    if (has !== undefined) {
      if (JSON.stringify(has) === JSON.stringify(body)) return; // the answer was lost
      throw new FilesError("already_resolved", "this step is there already", { resolvedBy: j.answeredBy ?? "joined" });
    }
    const stands = this.stands(j, at);
    if (stands === "ended") throw over();
    if (stands !== "asks") throw refused(stands);
    if (step !== "no") {
      const before = AFTER[step];
      if (before !== null && j.steps[before] === undefined) throw refused(before);
    }
    this.app.run(() => {
      this.save({ ...j, steps: { ...j.steps, [step]: body }, ...(step === "answer" && by !== undefined ? { answeredBy: by } : {}) });
      this.tell();
    });
  }

  /** The computer that joined as this device, for the record that the hub makes of it from the list. */
  joined(deviceId: string): Pick<Stored, "os" | "arch" | "appVersion"> | null {
    const j = this.rows().find((r) => joinedDeviceId(r.requestId) === deviceId);
    return j === undefined ? null : { os: j.os, arch: j.arch, appVersion: j.appVersion };
  }

  /** Only for a request that is open, or whose computer is on the list. */
  listsAfter(j: Stored, n: number, at: number): { lists: Signed[]; more?: true } {
    if (["no", "ended"].includes(this.stands(j, at))) throw over();
    return this.app.lists.after(n);
  }

  /** A computer that no list names yet may only bring one that the recovery code signed. */
  async putList(j: Stored, n: number, signed: Signed, at: number): Promise<void> {
    if (this.stands(j, at) !== "asks") throw refused(this.stands(j, at));
    if (signed.with !== "recovery") throw new FilesError("forbidden", "only the recovery code signs here", { reason: "rights" });
    await this.app.lists.put(n, signed, at);
    this.tell();
  }

  /** A recovery ends every request. */
  wipe(): void {
    this.app.db.run("DELETE FROM joinstep");
  }

  private stands(j: Stored, at: number): JoinStands {
    if (j.steps.no !== undefined) return "no";
    const id = joinedDeviceId(j.requestId);
    const machine = this.app.lists.newest()?.machines.find((m) => m.id === id);
    const commit = j.steps.commit as JoinCommit | undefined;
    if (machine !== undefined && (commit === undefined || commit.day === machine.day)) return "in";
    // It was in, and a later list took it off: its request opens no question again.
    if (machine === undefined && this.app.devices.get(id) !== null) return "ended";
    return at >= j.expiresAt ? "ended" : "asks";
  }

  private tell(): void {
    this.app.hub.toLaptops({ type: "joins.changed" });
    this.app.statusChanged();
  }

  /** One that is over stays a while, so that its computer reads how it ended. */
  private clean(at: number): void {
    for (const j of this.rows()) if (at >= j.expiresAt + TTL) this.app.db.run("DELETE FROM joinstep WHERE id = ?", j.requestId);
  }

  private rows(): Stored[] {
    return this.app.db.all<{ data: string }>("SELECT data FROM joinstep ORDER BY id").map((r) => JSON.parse(r.data) as Stored);
  }

  private save(j: Stored): void {
    this.app.db.run("INSERT INTO joinstep (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", j.requestId, JSON.stringify(j));
  }
}
