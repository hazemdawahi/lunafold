// The routes of a folder that is kept on one computer (files-api.md §6.2; keep-here.md §5, §7, §8).
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError, validatePath } from "../../../contracts/ts/src/files-service.ts";
import { bodyOf, int, invalid, notFound, reply, route, str, type Req, type Route } from "./http.ts";
import { knowsKeep, takeAnswer } from "./keep.ts";

const KEPT_ID = /^kep_[0-7][0-9a-hjkmnp-tv-z]{25}$/;

function place(req: Req): { id: string; spaceId: string } {
  const { ns, id } = req.params as { ns: string; id: string };
  if (!KEPT_ID.test(id)) throw invalid("id", "format");
  if (req.app.files.nsRow(ns)?.kind !== "space") notFound("no such workspace");
  return { id, spaceId: ns };
}

function close(req: Req) {
  const { app, at } = req;
  const { id, spaceId } = place(req);
  const b = bodyOf(req);
  const path = str(b, "path", { max: 4096 });
  try {
    validatePath(path);
  } catch {
    throw invalid("path", "path");
  }
  return reply(200, { rev: app.keep.close(app.devices.get(req.principal!.id)!, id, spaceId, path, int(b, "seenSeq", { min: 0 }), at) });
}

function open(req: Req) {
  const { id, spaceId } = place(req);
  return reply(200, { rev: req.app.keep.open(id, spaceId) });
}

/** A page asks a computer; the answer is that computer's own word. */
async function ask(req: Req) {
  const { app, at } = req;
  const deviceId = str(bodyOf(req), "deviceId");
  const project = app.files.spaces().flatMap((s) => app.projects.view(s.spaceId, at)).find((p) => p.projectId === req.params["projectId"]) ?? notFound("no such project");
  if (project.root === "") throw invalid("projectId", "linked_folder");
  const d = app.devices.get(deviceId);
  if (d === null || d.revokedAt !== null) return notFound("no such device");
  if (d.kind !== "laptop") throw invalid("deviceId", "server");
  if (!knowsKeep(d)) throw new FilesError("not_supported", "the Lunafold of this computer has to be updated", { capability: "keep_here" });
  const answer = takeAnswer(await app.ask.ask(deviceId, { type: "folder.keep", spaceId: project.spaceId, path: project.root }, DEFAULTS.keepHereAskMs));
  if (answer === null) throw new FilesError("unavailable", "the device does not answer");
  return reply(200, answer);
}

export const keepRoutes = (): Route[] => [
  route("PUT", "/v1/ns/{ns}/keep/{id}", ["laptop"], close),
  route("DELETE", "/v1/ns/{ns}/keep/{id}", ["laptop"], open),
  route("POST", "/v1/projects/{projectId}/keep", ["web"], ask),
];
