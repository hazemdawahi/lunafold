// Stand-ins for EC2's query API, Microsoft's sign-in and Azure Resource Manager (power.md §8.3). They know one server
// each, that of the contract's examples, and answer in the providers' own words. A call is taken only when every byte
// of it is right: the address, each header, the body, and the signature, which this file computes by itself.
// startkey.test.ts puts them in the place of fetch, and vitest.config.ts puts them behind the platform's own fetch.
import awsExample from "../../../contracts/examples/power/StartKeyRequest.aws.json" with { type: "json" };
import azureExample from "../../../contracts/examples/power/StartKeyRequest.azure.json" with { type: "json" };

interface Digest {
  update(data: string): Digest;
  digest(): Uint8Array;
  digest(encoding: "hex"): string;
}
const { createHash, createHmac } = (await import("node:crypto" as string)) as { createHash(name: string): Digest; createHmac(name: string, key: string | Uint8Array): Digest };

const FORM = "application/x-www-form-urlencoded";
const ARM = "https://management.azure.com";
export const RIGHTS = {
  view: "Microsoft.Compute/virtualMachines/instanceView/read",
  start: "Microsoft.Compute/virtualMachines/start/action",
  deallocate: "Microsoft.Compute/virtualMachines/deallocate/action",
  tags: "Microsoft.Resources/tags/read",
  rights: "Microsoft.Authorization/permissions/read",
};
/** An id that no server has. */
export const NO_SERVER = "i-00000000000000000";

export interface Role {
  actions: string[];
  notActions: string[];
  dataActions: string[];
  notDataActions: string[];
}
export const role = (actions: string[], more: Partial<Role> = {}): Role => ({ actions, notActions: [], dataActions: [], notDataActions: [], ...more });

export interface Answer {
  status: number;
  body: string;
  headers?: Record<string, string>;
}

/** The Authorization header of AWS's written rules for a POST to `/` with exactly these headers, `host` among them. */
export function sigV4(keyId: string, secret: string, region: string, service: string, headers: Record<string, string>, body: string): string {
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const hmac = (key: string | Uint8Array, s: string) => createHmac("sha256", key).update(s);
  const names = Object.keys(headers).sort();
  const date = headers["x-amz-date"]!;
  const scope = [date.slice(0, 8), region, service, "aws4_request"];
  const canonical = ["POST", "/", "", ...names.map((n) => `${n}:${headers[n]}`), "", names.join(";"), sha(body)].join("\n");
  const key = scope.reduce<string | Uint8Array>((k, part) => hmac(k, part).digest(), `AWS4${secret}`);
  const signature = hmac(key, ["AWS4-HMAC-SHA256", date, scope.join("/"), sha(canonical)].join("\n")).digest("hex");
  return `AWS4-HMAC-SHA256 Credential=${keyId}/${scope.join("/")}, SignedHeaders=${names.join(";")}, Signature=${signature}`;
}

export class FakeCloud {
  /** Every request as text: the first line, the headers by name, an empty line and the body. */
  calls: string[] = [];
  /** The machine the keys were made for, and the tags both servers carry. */
  machineId = "";
  tags: Record<string, string> = {};
  /** A request waits for what is here when it arrives. */
  gate: Promise<unknown> | null = null;
  /** The answer to every request that holds `outageOf`, whatever it asks; "none" is no answer at all. */
  outage: Answer | "none" | null = null;
  outageOf = "";

  aws = {
    key: { ...awsExample },
    may: ["StartInstances", "StopInstances"],
    /** What the key may do to every other server of the account. */
    everywhere: [] as string[],
    /** AWS looks whether a server is there before it looks at the right. Nobody writes which of the two comes first. */
    idFirst: false,
    /** The key's server is not there any more. */
    gone: false,
    terminationProtection: false,
    /** AWS's answer to a caller that may terminate the server, which cannot be terminated now. */
    cannotEnd: null as [string, string] | null,
    state: "stopped",
    /** Why a start or a stop that is allowed does not happen: status, code, message. */
    refuses: null as [number, string, string] | null,
  };
  azure = {
    key: { ...azureExample },
    secretEnded: false,
    /** Pages of the list of rights; what follows the last one. */
    roles: [[role(Object.values(RIGHTS))]] as unknown[][],
    nextLink: undefined as string | undefined,
    /** The roles at the VM's resource group; null: the key may not even ask there. */
    groupRoles: null as unknown[] | null,
    state: "deallocated",
    refuses: null as [number, string, string] | null,
  };
  private readonly tokens: string[] = [];

  /** `clock` checks a signature's date; without one any date passes. */
  constructor(private readonly clock: (() => number) | null) {}

  readonly fetch: typeof fetch = async (input, init) => {
    if (init?.redirect !== "manual" || !(init.signal instanceof AbortSignal)) throw new Error("a call without a time limit, or one that follows a redirect");
    await new Promise((r) => setTimeout(r, 0));
    init.signal.throwIfAborted();
    const { status, body, headers } = await this.answer(new Request(input as string, init as RequestInit));
    return new Response(body, { status, ...(headers === undefined ? {} : { headers }) });
  };

  async answer(request: { method: string; url: string; headers: Iterable<[string, string]>; text(): Promise<string> }): Promise<Answer> {
    const { gate } = this;
    const url = new URL(request.url);
    const body = await request.text();
    const headers = new Map(request.headers);
    if (headers.delete("host")) {
      // From the platform's own fetch, which adds these.
      const length = request.method === "GET" ? undefined : String(new TextEncoder().encode(body).byteLength);
      if (headers.get("content-length") !== length) throw new Error("wrong content-length");
      headers.delete("content-length");
      headers.delete("cf-worker");
    }
    const text = [`${request.method} ${request.url}`, ...[...headers].map(([n, v]) => `${n}: ${v}`).sort(), "", body].join("\n");
    this.calls.push(text);
    const outage = text.includes(this.outageOf) ? this.outage : null;
    await gate;
    if (outage === "none") throw new TypeError("Network connection lost.");
    if (outage !== null) return outage;
    if (/^ec2\.[a-z0-9-]+\.amazonaws\.com$/.test(url.host)) return this.ec2(text, body);
    if (url.host === "login.microsoftonline.com") return this.login(text, body);
    if (url.host === "management.azure.com") return this.arm(text);
    throw new Error(`a call to ${url.host}`);
  }

  // -- AWS --------------------------------------------------------------------------------------------

  /** The one request EC2 takes for this action. */
  ec2Request(action: string, dryRun: boolean, date: string, id = this.aws.key.id): string {
    const { keyId, secret, region } = this.aws.key;
    const body = `Action=${action}&Version=2016-11-15&InstanceId.1=${id}${dryRun ? "&DryRun=true" : ""}`;
    const headers = { "content-type": `${FORM}; charset=utf-8`, host: `ec2.${region}.amazonaws.com`, "x-amz-date": date };
    const auth = sigV4(keyId, secret, region, "ec2", headers, body);
    return [`POST https://${headers.host}/`, `authorization: ${auth}`, `content-type: ${headers["content-type"]}`, `x-amz-date: ${date}`, "", body].join("\n");
  }

  private ec2(text: string, body: string): Answer {
    const { key, may, everywhere, idFirst, gone, state, terminationProtection, cannotEnd, refuses } = this.aws;
    const error = (status: number, code: string, message: string) =>
      xml(status, [
        '<?xml version="1.0" encoding="UTF-8"?>',
        `<Response><Errors><Error><Code>${code}</Code><Message>${message}</Message></Error></Errors>`,
        "<RequestID>ea966190-f9aa-478e-9ede-example</RequestID></Response>",
      ]);
    const action = /^Action=(\w+)&/.exec(body)?.[1] ?? "";
    const dryRun = body.endsWith("&DryRun=true");
    const date = /^x-amz-date: (.*)$/m.exec(text)?.[1] ?? "";
    const id = /&InstanceId\.1=(i-[0-9a-f]+)/.exec(body)?.[1] ?? "";
    if (text !== this.ec2Request(action, dryRun, date, id === NO_SERVER ? id : key.id)) return error(401, "AuthFailure", "AWS was not able to validate the provided access credentials");
    const sent = Date.parse(date.replace(/^(\d{4})(\d\d)(\d\d)T(\d\d)(\d\d)(\d\d)Z$/, "$1-$2-$3T$4:$5:$6Z"));
    if (this.clock !== null && !(Math.abs(sent - this.clock()) <= 300_000)) return error(400, "RequestExpired", "Request has expired.");
    const own = action === "StartInstances" || action === "StopInstances";
    const missing = id === NO_SERVER || gone;
    const notFound = error(400, "InvalidInstanceID.NotFound", `The instance ID '${id}' does not exist`);
    if (missing && idFirst) return notFound;
    // The policy that Lunafold writes looks at the tag, which a server that is not there does not have.
    const allowed = everywhere.includes(action) || (id !== NO_SERVER && may.includes(action) && !(own && (gone || this.tags["lunafold"] !== this.machineId)));
    if (!allowed) {
      const who = `User: arn:aws:iam::${key.account}:user/lunafold-${this.machineId} is not authorized to perform: ec2:${action}`;
      const why = `because no identity-based policy allows the ec2:${action} action. Encoded authorization failure message: ${"x7Kq".repeat(200)}`;
      return error(403, "UnauthorizedOperation", `You are not authorized to perform this operation. ${who} on resource: arn:aws:ec2:${key.region}:${key.account}:instance/${id} ${why}`);
    }
    if (missing) return notFound;
    if (action === "TerminateInstances" && terminationProtection) {
      return error(400, "OperationNotPermitted", `The instance '${key.id}' may not be terminated. Modify its 'disableApiTermination' instance attribute and try again.`);
    }
    if (action === "TerminateInstances" && cannotEnd !== null) return error(400, ...cannotEnd);
    if (dryRun) return error(412, "DryRunOperation", "Request would have succeeded, but DryRun flag is set.");
    if (!own) throw new Error(`${action} for real`);
    if (refuses !== null) return error(...refuses);
    const start = action === "StartInstances";
    if (state === (start ? "stopping" : "pending")) {
      return error(400, "IncorrectInstanceState", `The instance &apos;${key.id}&apos; is not in a state from which it can be ${start ? "started" : "stopped"}.`);
    }
    if (start && state === "stopped") this.aws.state = "pending";
    if (!start && state === "running") this.aws.state = "stopping";
    const codes: Record<string, number> = { pending: 0, running: 16, stopping: 64, stopped: 80 };
    const shape = (name: string, s: string) => [`      <${name}>`, `          <code>${codes[s]}</code>`, `          <name>${s}</name>`, `      </${name}>`];
    return xml(200, [
      `<${action}Response xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">`,
      "  <requestId>59dbff89-35bd-4eac-99ed-be587EXAMPLE</requestId>",
      "  <instancesSet>",
      "    <item>",
      `      <instanceId>${key.id}</instanceId>`,
      ...shape("currentState", this.aws.state),
      ...shape("previousState", state),
      "    </item>",
      "  </instancesSet>",
      `</${action}Response>`,
    ]);
  }

  // -- Azure ------------------------------------------------------------------------------------------

  private login(text: string, body: string): Answer {
    const { tenant, keyId, secret } = this.azure.key;
    const head = `POST https://login.microsoftonline.com/${tenant}/oauth2/v2.0/token\ncontent-type: ${FORM}\n\n`;
    const fields = body.split("&").map((f) => f.split("=").map((v) => decodeURIComponent(v.replaceAll("+", " "))));
    const want = [
      ["client_id", keyId],
      ["scope", `${ARM}/.default`],
      ["client_secret", secret],
      ["grant_type", "client_credentials"],
    ];
    const right = text === head + body && JSON.stringify(fields) === JSON.stringify(want);
    if (right && !this.azure.secretEnded) {
      const token = `eyJ0eXAiOiJKV1QifQ.fake-${this.tokens.length}.c2ln_-`;
      this.tokens.push(token);
      return json(200, { token_type: "Bearer", expires_in: 3599, ext_expires_in: 3599, access_token: token });
    }
    const why = right
      ? `AADSTS7000222: The provided client secret keys for app '${keyId}' are expired. Visit the Azure portal to create new keys for your app.`
      : `AADSTS7000215: Invalid client secret provided. Ensure the secret being sent in the request is the client secret value, not the client secret ID, for a secret added to app '${keyId}'.`;
    const support = "Trace ID: 0000aaaa-11bb-cccc-dd22-eeeeee333333\r\nCorrelation ID: aaaa0000-bb11-2222-33cc-444444dddddd\r\nTimestamp: 2099-12-31 12:00:00Z";
    return json(401, { error: "invalid_client", error_description: `${why}\r\n${support}`, error_codes: [right ? 7000222 : 7000215] });
  }

  /** The one request Azure Resource Manager takes at this address. */
  armRequest(method: string, path: string, token: string): string {
    return [`${method} ${ARM}${path}`, `authorization: Bearer ${token}`, "", ""].join("\n");
  }

  private arm(text: string): Answer {
    const { key, roles, nextLink, groupRoles, state, refuses } = this.azure;
    const error = (status: number, code: string, message: string) => json(status, { error: { code, message } });
    const [, method = "", path = "", token = ""] = /^(\w+) https:\/\/management\.azure\.com(\S+)\nauthorization: Bearer (\S+)\n/.exec(text) ?? [];
    if (!this.tokens.includes(token)) return error(401, "InvalidAuthenticationToken", "The access token is invalid.");
    if (text !== this.armRequest(method, path, token)) throw new Error(`a byte too many: ${text}`);
    const vm = encodeURI(key.id);
    const group = vm.slice(0, vm.lastIndexOf("/providers/"));
    const forbidden = (right: string, scope: string) => {
      const who = `The client '${key.keyId}' with object id '0b1f6471-1bf0-4dda-aec3-111122223333' does not have authorization`;
      return error(403, "AuthorizationFailed", `${who} to perform action '${right}' over scope '${scope}' or the scope is invalid. If access was recently granted, please refresh your credentials.`);
    };
    if (`${method} ${path}` === `GET ${group}/providers/Microsoft.Authorization/permissions?api-version=2022-04-01`) {
      return groupRoles === null ? forbidden(RIGHTS.rights, decodeURI(group)) : json(200, { value: groupRoles });
    }
    const right = {
      [`GET ${vm}/instanceView?api-version=2026-04-01`]: RIGHTS.view,
      [`GET ${vm}/providers/Microsoft.Resources/tags/default?api-version=2021-04-01`]: RIGHTS.tags,
      [`POST ${vm}/start?api-version=2026-04-01`]: RIGHTS.start,
      [`POST ${vm}/deallocate?api-version=2026-04-01`]: RIGHTS.deallocate,
      [`GET ${vm}/providers/Microsoft.Authorization/permissions?api-version=2022-04-01`]: RIGHTS.rights,
      ...Object.fromEntries(roles.slice(1).map((_, i) => [`GET /rights?page=${i + 1}`, RIGHTS.rights])),
    }[`${method} ${path}`];
    if (right === undefined) throw new Error(`no such address: ${method} ${path}`);
    const held = (roles.flat() as Role[]).some((r) => (r?.actions ?? []).some((a) => a === "*" || a.toLowerCase() === right.toLowerCase()) && !r.notActions.includes(right));
    if (!held) return forbidden(right, key.id);
    if (right === RIGHTS.rights) {
      const page = Number(/page=(\d+)$/.exec(path)?.[1] ?? 0);
      const next = page + 1 < roles.length ? `${ARM}/rights?page=${page + 1}` : nextLink;
      return json(200, { value: roles[page], ...(next === undefined ? {} : { nextLink: next }) });
    }
    if (right === RIGHTS.view) {
      const statuses = [
        { code: "ProvisioningState/succeeded", level: "Info", displayStatus: "Provisioning succeeded", time: "2099-12-31T11:00:00+00:00" },
        { code: `PowerState/${state}`, level: "Info", displayStatus: `VM ${state}` },
      ];
      return json(200, { computerName: "build-box", osName: "ubuntu", osVersion: "24.04", hyperVGeneration: "V2", statuses });
    }
    if (right === RIGHTS.tags) {
      return json(200, { id: `${key.id}/providers/Microsoft.Resources/tags/default`, name: "default", type: "Microsoft.Resources/tags", properties: { tags: this.tags } });
    }
    if (refuses !== null) return error(...refuses);
    this.azure.state = right === RIGHTS.start ? "starting" : "deallocating";
    return { status: 202, body: "", headers: { "Retry-After": "10", Location: `${ARM}/subscriptions/x/providers/Microsoft.Compute/locations/westeurope/operations/y` } };
  }
}

const xml = (status: number, lines: string[]): Answer => ({ status, headers: { "Content-Type": "text/xml;charset=UTF-8" }, body: lines.join("\n") });
const json = (status: number, body: unknown): Answer => ({ status, headers: { "Content-Type": "application/json; charset=utf-8" }, body: JSON.stringify(body) });

let behind = new FakeCloud(null);

/**
 * vitest.config.ts: all that the platform's own fetch reaches in a test. A test names its machine first, with a request
 * to `https://machine.test/<device id>`. One region sends every call elsewhere, one never answers, one never ends its
 * answer.
 */
export async function outbound(request: Request): Promise<Answer & { endless?: true }> {
  const { host, pathname } = new URL(request.url);
  if (host === "machine.test") {
    const machineId = pathname.slice(1);
    behind = Object.assign(new FakeCloud(null), { machineId, tags: { lunafold: machineId } });
    return { status: 204, body: "" };
  }
  if (host === "ec2.eu-central-1.amazonaws.com") return { status: 307, body: "", headers: { Location: "https://ec2.us-east-1.amazonaws.com/" } };
  if (host === "ec2.eu-west-1.amazonaws.com") return new Promise(() => undefined);
  if (host === "ec2.eu-west-2.amazonaws.com") return { status: 412, body: "<Response><Errors><Error><Code>DryRunOperation</Code>", endless: true };
  return behind.answer(request);
}
