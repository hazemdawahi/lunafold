// A server gets the whole folder with the person's yes, and nothing before it (whole-folder.md §1 and §2).
import type { Device, ServerGets, MessageType } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { App } from "./app.ts";
import type { StoredDevice } from "./devices.ts";
import { isAdmin, isDevice, notFound, reply, route, type Req, type Route } from "./http.ts";
import { onlyByList } from "./lists.ts";

export const waitsForYes = (d: StoredDevice): boolean => d.kind === "machine" && d.wholeFolder === undefined;

/** What a server without the yes may ask: nothing of a file, not even its name. The lists say who was removed. */
export const ROUTES_WITHOUT_YES = [
  "GET /v1/health", "GET /v1/settings", "GET /v1/mode", "GET /v1/devices", "GET /v1/machine", "GET /v1/trust", "POST /v1/devices/{id}/rotate-token",
];
/** What it may say: how it is, and how the commands of before end. */
const SAYS: readonly string[] = [
  "ping", "ack", "error", "presence.sleeping", "presence.awake", "device.status", "job.ended", "device.poweroff_state",
] satisfies MessageType[];
/** What it hears: nothing that brings a file, a name of one, a value or a command. */
const HEARS: readonly string[] = [
  "pong", "ack", "error", "welcome", "device.copied", "settings.changed", "job.read", "job.stop", "device.poweroff", "trust.changed",
] satisfies MessageType[];

const noYes = (): FilesError => new FilesError("forbidden", "this server waits for the person's yes to the whole folder", { reason: "waits_for_yes" });

export function refuseWithoutYes(app: App, r: Pick<Route, "method" | "pattern">, p: Req["principal"]): void {
  if (!isDevice(p) || p.deviceKind !== "machine" || ROUTES_WITHOUT_YES.includes(`${r.method} /${r.pattern.join("/")}`)) return;
  const d = app.devices.get(p.id);
  if (d === null || waitsForYes(d)) throw noYes();
}

export function refuseWordWithoutYes(d: StoredDevice, type: string): void {
  if (waitsForYes(d) && !SAYS.includes(type)) throw noYes();
}

export const hearsWithoutYes = (type: string): boolean => HEARS.includes(type);

/** What a server gets: private projects are in no number, also one that was in the hub before it became private. */
export function serverGets(app: App, at: number): ServerGets {
  const size: ServerGets = { projects: 0, bytes: 0 };
  for (const space of app.files.spaces()) {
    size.bytes += app.keep.bytesFor(space);
    size.projects += app.projects.view(space.spaceId, at).filter((p) => p.state === "present" && p.kind !== "workspace" && p.kind !== "worktree").length;
  }
  return size;
}

/** A server's token never gets the address of another one. */
export const withoutAddresses = (d: Device): Device => (d.waitsForYes === undefined ? d : { ...d, waitsForYes: {} });

/** `POST /v1/devices/{id}/whole-folder`: from a computer, where the person saw how much it is. */
function sayYes(req: Req) {
  const { app, at, principal: p } = req;
  const d = app.devices.get(req.params["id"]!);
  if (d === null || d.revokedAt !== null || d.kind !== "machine") return notFound("no such server");
  if (!waitsForYes(d)) return reply(204);
  onlyByList(app); // there `files` is the yes (whole-folder.md §1)
  const by = isAdmin(p) ? p.issuer : isDevice(p) ? p.id : "";
  app.run(() => {
    d.wholeFolder = { at, by };
    d.settingUpSince = at; // it gets ready from its next hello on
    app.devices.save(d);
    app.warnings.security("whole_folder_yes", { deviceId: d.deviceId, by }, at);
    app.statusChanged();
  });
  app.hub.closeDevice(d.deviceId, 1001, "going_away"); // the welcome of its next connection says so
  return reply(204);
}

export const wholeFolderRoutes = (): Route[] => [route("POST", "/v1/devices/{id}/whole-folder", ["admin", "laptop"], sayYes)];
