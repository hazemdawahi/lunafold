// What another machine knows of the files (state.md §18.10): a computer asks it through the hub, and checks the signed answer
// itself. The hub passes both on and keeps neither.
import type { SignedAnswer } from "../../../contracts/ts/src/index.ts";
import { validatePath } from "../../../contracts/ts/src/files-service.ts";
import { bodyOf, invalid, notFound, optStr, reply, route, str, type Req, type Route } from "./http.ts";
import { answerOf, askOf } from "./job-signed.ts";
import { SPACE_ID } from "./jobs.ts";
import { askDevice, type JobsApi } from "./routes-jobs.ts";

async function compare(req: Req, api: JobsApi) {
  const b = bodyOf(req);
  const after = optStr(b, "after", { min: 0 });
  if (after !== undefined) validatePath(after, true);
  const what = { spaceId: str(b, "spaceId", { pattern: SPACE_ID }), ask: askOf(b), ...(after !== undefined && { after }) };
  if (req.app.files.nsRow(what.spaceId)?.kind !== "space") notFound("no such workspace");
  const deviceId = req.params["deviceId"]!;
  if (deviceId === req.principal!.id) throw invalid("deviceId", "itself");
  if (api.jobs.host.device(deviceId) === null) notFound("no such device");
  const result = await askDevice(api, deviceId, { type: "state.compare", ...what }, api.jobs.limits.answerMs);
  return reply(200, { answer: answerOf(result) } satisfies SignedAnswer, { headers: [["Cache-Control", "no-store"]] });
}

export const compareRoutes = (of: (req: Req) => JobsApi): Route[] => [route("POST", "/v1/devices/{deviceId}/compare", ["laptop"], (req) => compare(req, of(req)))];
