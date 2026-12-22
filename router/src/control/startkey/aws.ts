// A start key at AWS (power.md §8.3, §8.4): EC2's query API, each call signed with Signature Version 4.
import { AwsV4Signer } from "aws4fetch";
import type { PowerAction, PowerClass, PowerError, ServerState, StartKeyRequest } from "../../../../contracts/ts/src/index.ts";
import { now } from "../../lib/clock.ts";
import { ask, OK, tooMany, worst, type Outcome, type Reply } from "./cloud.ts";

export type AwsKey = Extract<StartKeyRequest, { provider: "aws" }>;

const STATES = new Map<string, ServerState>([
  ["pending", "starting"],
  ["running", "running"],
  ["stopping", "stopping"],
  ["shutting-down", "stopping"],
  ["stopped", "stopped"],
  ["terminated", "gone"],
]);
const ENTITIES: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'" };

const words = (xml: string): [string, string] => [
  /<Code>([^<]*)</.exec(xml)?.[1] ?? "",
  (/<Message>([^<]*)</.exec(xml)?.[1] ?? "").replace(/&(amp|lt|gt|quot|apos);/g, (_, e: string) => ENTITIES[e]!),
];

async function send(k: AwsKey, action: string, dryRun: boolean): Promise<Reply> {
  const url = `https://ec2.${k.region}.amazonaws.com/`;
  const body = `Action=${action}&Version=2016-11-15&InstanceId.1=${k.id}${dryRun ? "&DryRun=true" : ""}`;
  const { headers } = await new AwsV4Signer({
    method: "POST",
    url,
    headers: { "Content-Type": "application/x-www-form-urlencoded; charset=utf-8" },
    body,
    accessKeyId: k.keyId,
    secretAccessKey: k.secret,
    service: "ec2",
    region: k.region,
    datetime: new Date(now()).toISOString().replace(/[:-]|\.\d{3}/g, ""),
    allHeaders: true,
  }).sign();
  return ask("aws", url, { method: "POST", headers, body }, words, [k.secret, k.keyId]);
}

/** An id that no server has. */
const NO_SERVER = "i-00000000000000000";
/** What AWS says of a server only to a caller that may do the thing: the dry run passed, or the server stands against it. */
const ALLOWED = new Set<PowerClass>(["ok", "protected", "busy", "no_way"]);

/** Six dry runs (power.md §8.4): start and stop must be allowed, terminate and describe must not, and no other server started. */
export async function awsCheck(k: AwsKey): Promise<PowerError> {
  const may = async (action: string): Promise<PowerError> => {
    const r = await send(k, action, true);
    if (r.code === "DryRunOperation") return OK;
    return r.error.class === "ok" ? { class: "failed", message: "AWS did not take a dry run as one." } : r.error;
  };
  const mayNot = async (action: string): Promise<PowerError> => {
    const r = await send(k, action, true);
    if (r.code === "UnauthorizedOperation") return OK;
    return r.code === "DryRunOperation" || ALLOWED.has(r.error.class) ? tooMany(`ec2:${action}`) : r.error;
  };
  // Whether AWS looks at the right or at the id first is written nowhere. So a start and an end of the server that does not
  // exist are compared: where only the end is refused, the right to start is not only for this one.
  const onlyThisServer = async (): Promise<PowerError> => {
    const other = { ...k, id: NO_SERVER };
    const [start, end] = await Promise.all([send(other, "StartInstances", true), send(other, "TerminateInstances", true)]);
    const wide = start.code === "DryRunOperation" || (start.error.class === "not_found" && end.code === "UnauthorizedOperation");
    if (wide) return tooMany("ec2:StartInstances on other servers");
    return [start.error, end.error].find((e) => e.class === "unreachable") ?? OK;
  };
  const calls = [may("StartInstances"), may("StopInstances"), mayNot("TerminateInstances"), mayNot("DescribeInstances"), onlyThisServer()];
  return worst(await Promise.all(calls));
}

/** The policy asks for the tag, and gives no right to read: the state comes only from the answer to a start or a stop. */
export async function awsRun(k: AwsKey, action: PowerAction): Promise<Outcome> {
  if (action === "read") return { class: "no_way", message: "A start key at AWS cannot read the server's state.", state: "unknown" };
  const r = await send(k, action === "start" ? "StartInstances" : "StopInstances", false);
  if (r.error.class !== "ok") return { ...r.error, state: "unknown" };
  const state = (part: string): ServerState => STATES.get(new RegExp(`<${part}>[^]*?<name>([^<]*)<`).exec(r.text)?.[1] ?? "") ?? "unknown";
  const there: ServerState[] = action === "start" ? ["running", "starting"] : ["stopped", "stopping"];
  return { class: there.includes(state("previousState")) ? "already" : "ok", message: "", state: state("currentState") };
}
