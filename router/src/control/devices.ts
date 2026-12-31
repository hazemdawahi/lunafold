// Device registry (files-api.md §12, stream.md §3, §7.6).
import { DEFAULTS, type AgentAuthStatus, type Capability, type Device, type PathProfile, type Presence, type StorageWaiting } from "../../../contracts/ts/src/index.ts";
import { SLEEPING_CAPABILITIES, type Awake } from "../../../contracts/ts/src/launch.ts";
import type { ValuesApart } from "../../../contracts/ts/src/values.ts";
import { newId } from "../lib/ids.ts";
import type { Db } from "./db.ts";
import type { SocketInfo } from "./hub.ts";
import { waitsForYes } from "./whole-folder.ts";
import { showReport, type Report, type SyncReport } from "./reports.ts";

export interface StoredDevice {
  deviceId: string;
  kind: "laptop" | "machine";
  name: string;
  primary: boolean;
  createdAt: number;
  lastSeenAt: number | null;
  appVersion: string | null;
  os: string | null;
  arch: string | null;
  agents: AgentAuthStatus[];
  claudeCodeVersion: string | null;
  revokedAt: number | null;
  /** Laptop awake flag (presence.sleeping / presence.awake / hello). */
  awake: boolean;
  /** Laptop: its last word was that it falls asleep, and no shutdown or stop: it is there again when somebody wakes it (D-837). */
  sleeps?: true;
  /**
   * Laptop: the end of the sleep it announced (`sleepDeadline`, D-185); its leases end then at the latest. Set by
   * `presence.sleeping`, cleared by `presence.awake` and `hello`; null or absent when none.
   */
  sleepDeadline?: number | null;
  /** Socket closed at (wsCloseGraceMs keeps the device online for a while). */
  closedAt: number | null;
  /** When the router noticed that a restart of its own had ended the connection; absent after the next hello (forwards.ts). */
  lostAt?: number;
  /** The whole last `device.status`, until version 0.1.3; the next one takes it away. */
  runtime?: null;
  /** What is right in its reports so far (reports.ts); absent before the first one. */
  report?: Report;
  /** How its files stood in its newest report; the stored one can be older (D-683). Absent before the first one. */
  sync?: SyncReport;
  paths: PathProfile | null;
  instanceId: string | null;
  /** The system its last welcomed `hello` came from (`hello.bootId`, modes.md §2); null or absent when it did not say. */
  bootId?: string | null;
  /**
   * D-403: processes on another system that said `hello` while this device was connected, and when each first did. One
   * that comes back after the device was seen again runs on a second computer with the same identity.
   */
  newcomers?: { instanceId: string; at: number }[];
  /** The process that a newer one took the place of last (modes.md §2); when it says `hello` again, two run (D-1134). */
  replaced?: string;
  capabilities: string[];
  /**
   * Machine: when the runner process `instanceId` first said `hello {setup: "running"}`; null or absent once it sent
   * `presence.awake` or a hello without it (modes.md §8, D-133).
   */
  settingUpSince?: number | null;
  /**
   * Laptop: whether somebody uses it (`presence.owner`, push.md §4), false after `hello` and `presence.sleeping`; and its
   * last use, known once nobody does. Only push notifications read them. Absent until the first message.
   */
  ownerActive?: boolean;
  ownerUsedAt?: number;
  /** Laptop: the name that it asked to join with (auth.md §4.7); absent for the one that made the deployment. */
  joinedAs?: string;
  /** The public half of its seal key, from its join or its `hello` (values.md §3.2, §10.1); absent until it sent one. */
  sealKey?: string;
  /** Laptop (values.md §10.3): the network of its join or its last `hello`, and until when its values wait. */
  network?: string;
  valuesHeldUntil?: number;
  /** Laptop: why it takes no values by itself (values.md §10.4), from its `hello`. */
  valuesApart?: ValuesApart;
  /** Laptop: when another computer got this id by a recovery; what was sent under it before says nothing of its disk. */
  valuesSince?: number;
  /** Machine: how it came in, the computer that added it, and the address it has there for SSH (auth.md §3.1). */
  addedVia?: "ssh" | "line";
  addedBy?: string;
  address?: string;
  /** Machine: the person's yes to the whole folder there, and the computer that it came from (whole-folder.md §1). */
  wholeFolder?: { at: number; by: string };
}

export class Devices {
  private cache = new Map<string, StoredDevice>();
  private loaded = false;

  /** `kept`: what the hub keeps with a device's connection, null without one. */
  constructor(
    private readonly db: Db,
    private readonly kept: (deviceId: string) => SocketInfo | null = () => null,
    private readonly awake: Awake = () => true,
  ) {}

  /** Without the capabilities of what sleeps, which a device of another version names (launch.md §3). */
  known(capabilities: string[]): string[] {
    return capabilities.filter((c) => {
      const feature = SLEEPING_CAPABILITIES[c as Capability];
      return feature === undefined || this.awake(feature);
    });
  }

  private loadAll(): void {
    if (this.loaded) return;
    for (const row of this.db.all<{ data: string }>("SELECT data FROM device")) {
      const d = JSON.parse(row.data) as StoredDevice;
      d.capabilities = this.known(d.capabilities);
      this.takeKept(d, this.kept(d.deviceId));
      this.cache.set(d.deviceId, d);
    }
    this.loaded = true;
  }

  /** A report that moved only counts is not stored at once, and an own commit never (D-683): the connection has the newest. */
  takeKept(d: StoredDevice, info: SocketInfo | null): void {
    const stored = d.sync?.at ?? 0;
    if (info === null || info.statusAt === 0 || info.statusAt < stored || (info.sync === undefined && info.statusAt === stored)) return;
    d.lastSeenAt = Math.max(d.lastSeenAt ?? 0, info.statusAt);
    if (d.report?.keptHere !== info.keptHere) {
      const { keptHere: _was, ...report } = d.report ?? {};
      d.report = { ...report, ...(info.keptHere !== undefined && { keptHere: info.keptHere }) };
    }
    const before = d.sync?.namespaces ?? [];
    d.sync = {
      at: info.statusAt,
      namespaces:
        info.sync === undefined
          ? before.map(({ state: _state, ...n }) => n) // there was no room for it, so nobody knows how it stands
          : info.sync.map((n) => {
              const row = before.find((b) => b.ns === n.ns);
              const problems = n.problemCount === undefined ? undefined : row?.problems;
              return { ...n, ...(problems !== undefined && { problems }), ...(row?.projects !== undefined && { projects: row.projects }) };
            }),
    };
  }

  get(id: string): StoredDevice | null {
    this.loadAll();
    return this.cache.get(id) ?? null;
  }

  /** The oldest first; two of the same moment by their ids, so that a restart of the hub changes no order. */
  list(): StoredDevice[] {
    this.loadAll();
    return [...this.cache.values()].sort((a, b) => a.createdAt - b.createdAt || (a.deviceId < b.deviceId ? -1 : 1));
  }

  active(): StoredDevice[] {
    return this.list().filter((d) => d.revokedAt === null);
  }

  create(kind: "laptop" | "machine", name: string, at: number, extra: Partial<StoredDevice> = {}): StoredDevice {
    const d: StoredDevice = {
      deviceId: newId("dev_", at),
      kind,
      name,
      primary: false,
      createdAt: at,
      lastSeenAt: null,
      appVersion: null,
      os: null,
      arch: null,
      agents: [],
      claudeCodeVersion: null,
      revokedAt: null,
      awake: true,
      closedAt: null,
      paths: null,
      instanceId: null,
      capabilities: [],
      ...extra,
    };
    this.save(d);
    return d;
  }

  /** `name`, or with ` 2`, ` 3` and so on when a device other than `but` has it, in upper or lower case (D-618). */
  freeName(name: string, but?: StoredDevice): string {
    const taken = new Set(this.active().filter((d) => d.deviceId !== but?.deviceId).map((d) => d.name.toLowerCase()));
    let free = name;
    for (let n = 2; taken.has(free.toLowerCase()); n++) free = `${name.slice(0, DEFAULTS.deviceNameMaxChars - ` ${n}`.length).trimEnd()} ${n}`;
    return free;
  }

  save(d: StoredDevice): void {
    this.loadAll();
    this.db.run(
      "INSERT INTO device (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data",
      d.deviceId,
      JSON.stringify(d),
    );
    this.cache.set(d.deviceId, d);
  }

  /** Drops the in-memory copy (after a rolled-back transaction). */
  reset(): void {
    this.cache.clear();
    this.loaded = false;
  }

  /** The servers that said how their files in a space stand, and the projects that each has; null: all (server-projects.md §6). */
  serversOf(ns: string): { deviceId: string; projects: string[] | null }[] {
    return this.active().flatMap(({ kind, deviceId, sync, wholeFolder }) => {
      const said = kind === "machine" && wholeFolder !== undefined ? sync?.namespaces.find((n) => n.ns === ns) : undefined;
      return said === undefined ? [] : [{ deviceId, projects: said.projects ?? null }];
    });
  }

  /** The most that waits on one device (files-api.md §14.1, D-810): two of them can wait with the same files, so no sum. */
  waiting(): StorageWaiting | null {
    let most: StorageWaiting | null = null;
    for (const { deviceId, report } of this.active()) {
      if (report?.waiting !== undefined && report.waiting.bytes > (most?.bytes ?? -1)) most = { ...report.waiting, deviceId };
    }
    return most;
  }

  primaryLaptop(): StoredDevice | null {
    return this.active().find((d) => d.kind === "laptop" && d.primary) ?? this.active().find((d) => d.kind === "laptop") ?? null;
  }

  /** Every server that is there, the oldest first. */
  servers(): StoredDevice[] {
    return this.active().filter((d) => d.kind === "machine");
  }

  /** The oldest server that ever connected (modes.md §8): a copy whose enrollment answer was lost leaves one that never does. */
  machine(): StoredDevice | null {
    const servers = this.servers();
    return servers.find((d) => d.lastSeenAt !== null) ?? servers[0] ?? null;
  }

  view(d: StoredDevice, presence: Presence): Device {
    const view: Device = {
      deviceId: d.deviceId,
      kind: d.kind,
      name: d.name,
      primary: d.primary,
      createdAt: d.createdAt,
      lastSeenAt: d.lastSeenAt,
      presence,
      appVersion: d.appVersion as Device["appVersion"],
      os: d.os as Device["os"],
      arch: d.arch as Device["arch"],
      agents: d.agents,
      claudeCodeVersion: d.claudeCodeVersion as Device["claudeCodeVersion"],
      revokedAt: d.revokedAt,
      capabilities: d.capabilities,
      ...showReport(d.report),
    };
    if (d.revokedAt === null && d.report?.restore !== undefined) view.restore = d.report.restore;
    if (d.revokedAt === null && d.sleeps !== undefined) view.asleep = d.sleeps;
    if (d.sealKey !== undefined) view.sealKey = d.sealKey;
    if (d.addedBy !== undefined) view.addedBy = d.addedBy as Device["deviceId"];
    if (d.addedVia !== undefined) view.addedVia = d.addedVia;
    if (d.revokedAt === null && waitsForYes(d)) view.waitsForYes = d.address === undefined ? {} : { address: d.address };
    return view;
  }
}
