// Schema conformance: every schema compiles in strict mode, every valid example
// validates against its def, every invalid example fails, and every top-level
// document def of every schema file has at least one valid example.
//
// Example files live in contracts/examples/<schema-file-stem>/ and are named
// <DefName>[.<label>].json or invalid-<DefName>[.<label>].json; they are
// validated against <$id of the stem>#/$defs/<DefName>.
import { createHash, createPublicKey, verify } from "node:crypto";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import {
  ACP_SCHEMA_FILE,
  ASK_FIRST_AGENT_MODES,
  DEFAULT_REMOTE_SESSION_MODES,
  DEFAULT_SESSION_MODE,
  NEVER_REMOTE_SESSION_MODES,
  isNeverSynced,
  type CopyNames,
  isProtected,
  PATH_RULES,
  capsFor,
  DEFAULTS,
  ERROR_CODES,
  EVENT_TYPES,
  FREE_PLAN_DEFAULTS,
  PROJECT_DEFAULTS,
  MESSAGE_TYPES,
  OWNER_YES_MODES,
  ownerYesStatement,
  POWER_CLASSES,
  POWER_ERRORS,
  POWER_PROVIDERS,
  PUSH_HOSTS,
  classifyPower,
  joinNumberText,
  joinText,
  parseJoin,
  SCHEMA_BASE,
  SESSION_MODE_NAMES,
  TRUST_GROUPS,
  WARNING_CODES,
  type CreateJoinRequest,
  type JoinDeviceRequest,
  type JoinStatement,
  type JoinWaitResponse,
  type JoinYes,
  type LoginOptionsResponse,
  type OwnerProof,
  type OwnerYesStatement,
} from "../src/index.ts";
import { AGENT_LIST, listedAgent } from "../src/agent-list.ts";
import { AGENT_PROFILES, agentName, agentProfile, OWN_AGENT_PREFIX, ownerAnswers } from "../src/agent-profiles.ts";
import { isNeverSyncedIn } from "../src/files-service.ts";

const here = dirname(fileURLToPath(import.meta.url));
const contractsDir = join(here, "..", "..");
const schemaDir = join(contractsDir, "schema");
const examplesDir = join(contractsDir, "examples");

type Json = null | boolean | number | string | Json[] | { [key: string]: Json };
type SchemaFile = { stem: string; id: string; schema: { [key: string]: any } };

const readJson = (path: string): any => JSON.parse(readFileSync(path, "utf8"));

const schemaFiles: SchemaFile[] = readdirSync(schemaDir)
  .filter((f) => f.endsWith(".json"))
  .sort()
  .map((f) => {
    const schema = readJson(join(schemaDir, f));
    return { stem: f.slice(0, -".json".length), id: schema.$id, schema };
  });

// Keywords and formats used by the vendored ACP schema that are not part of
// JSON Schema 2020-12 or ajv-formats. They are annotations here.
const ACP_ANNOTATION_KEYWORDS = [
  "discriminator",
  "x-method",
  "x-side",
  "x-deserialize-default-on-error",
  "x-deserialize-default-on-null",
  "x-deserialize-skip-invalid-items",
  "x-docs-ignore",
];
const UNSIGNED_MAX: Record<string, number> = {
  uint16: 0xffff,
  uint32: 0xffffffff,
  uint64: Number.MAX_VALUE,
};

function makeAjv() {
  const ajv = new Ajv2020({
    strict: true,
    strictTypes: false,
    strictTuples: false,
    strictRequired: false,
    allowUnionTypes: true,
    allErrors: true,
  });
  addFormats(ajv);
  for (const [name, max] of Object.entries(UNSIGNED_MAX)) {
    ajv.addFormat(name, {
      type: "number",
      validate: (n: number) => Number.isInteger(n) && n >= 0 && n <= max,
    });
  }
  for (const keyword of ACP_ANNOTATION_KEYWORDS) ajv.addKeyword({ keyword });
  ajv.addSchema(readJson(join(schemaDir, ACP_SCHEMA_FILE)), SCHEMA_BASE + ACP_SCHEMA_FILE);
  for (const file of schemaFiles) ajv.addSchema(file.schema);
  return ajv;
}

const ajv = makeAjv();

const rootDefs = (file: SchemaFile): string[] =>
  (file.schema.anyOf ?? []).map((s: { $ref: string }) => s.$ref.replace("#/$defs/", ""));

type Example = { stem: string; file: string; def: string; valid: boolean; data: Json };
const EXAMPLE_NAME = /^(invalid-)?([A-Z][A-Za-z0-9]*)(?:\.([a-z0-9][a-z0-9-]*))?\.json$/;

const exampleStems = readdirSync(examplesDir).filter((d) => statSync(join(examplesDir, d)).isDirectory());
const examples: Example[] = exampleStems.flatMap((stem) =>
  readdirSync(join(examplesDir, stem))
    .filter((f) => f.endsWith(".json"))
    .sort()
    .map((file) => {
      const m = EXAMPLE_NAME.exec(file);
      if (!m) throw new Error(`bad example file name: ${stem}/${file}`);
      return { stem, file, def: m[2]!, valid: !m[1], data: readJson(join(examplesDir, stem, file)) };
    }),
);

const idOf = (stem: string) => schemaFiles.find((f) => f.stem === stem)?.id;
const validatorFor = (ex: Pick<Example, "stem" | "def">) => {
  const id = idOf(ex.stem);
  if (!id) throw new Error(`no schema file for example directory ${ex.stem}`);
  const v = ajv.getSchema(`${id}#/$defs/${ex.def}`);
  if (!v) throw new Error(`no def ${ex.def} in ${ex.stem}.json`);
  return v;
};

describe("schemas", () => {
  it.each(schemaFiles.map((f) => [f.stem, f] as const))("%s.json has the placeholder $id and compiles every def", (_stem, file) => {
    expect(file.id).toBe(`${SCHEMA_BASE}${file.stem}.json`);
    expect(file.schema.$schema).toBe("https://json-schema.org/draft/2020-12/schema");
    expect(ajv.getSchema(file.id)).toBeTypeOf("function");
    for (const def of Object.keys(file.schema.$defs ?? {})) {
      expect(ajv.getSchema(`${file.id}#/$defs/${def}`), def).toBeTypeOf("function");
    }
  });

  it("the vendored ACP schema is registered under its versioned file name", () => {
    expect(ajv.getSchema(`${SCHEMA_BASE}${ACP_SCHEMA_FILE}#/$defs/SessionUpdate`)).toBeTypeOf("function");
  });
});

describe("examples", () => {
  const valid = examples.filter((e) => e.valid);
  const invalid = examples.filter((e) => !e.valid);

  it.each(valid.map((e) => [`${e.stem}/${e.file}`, e] as const))("%s is valid", (_name, ex) => {
    const validate = validatorFor(ex);
    const ok = validate(ex.data);
    expect(validate.errors ?? [], JSON.stringify(validate.errors, null, 2)).toEqual([]);
    expect(ok).toBe(true);
  });

  it.each(invalid.map((e) => [`${e.stem}/${e.file}`, e] as const))("%s is rejected", (_name, ex) => {
    const validate = validatorFor(ex);
    expect(validate(ex.data)).toBe(false);
    if (process.env.LF_SHOW_INVALID) console.log(ex.file, JSON.stringify(validate.errors));
  });

  it.each(schemaFiles.map((f) => [f.stem, f] as const))("every top-level def of %s.json has a valid example", (stem, file) => {
    const covered = new Set(valid.filter((e) => e.stem === stem).map((e) => e.def));
    expect(rootDefs(file).filter((d) => !covered.has(d))).toEqual([]);
  });

  it("every example directory names a schema file", () => {
    expect(exampleStems.filter((s) => !idOf(s))).toEqual([]);
  });
});

describe("names", () => {
  const stream = schemaFiles.find((f) => f.stem === "stream")!.schema;
  const typeConst = (def: string): string | undefined => stream.$defs[def]?.properties?.type?.const;

  it("MESSAGE_TYPES matches the type const of every *Msg def in stream.json", () => {
    const msgDefs = Object.keys(stream.$defs).filter((d) => d.endsWith("Msg"));
    expect(Object.keys(MESSAGE_TYPES).sort()).toEqual(msgDefs.sort());
    for (const def of msgDefs) expect(MESSAGE_TYPES[def as keyof typeof MESSAGE_TYPES], def).toBe(typeConst(def));
  });

  it("every *Msg def is a top-level document of stream.json", () => {
    const roots = new Set(rootDefs(schemaFiles.find((f) => f.stem === "stream")!));
    expect(Object.keys(MESSAGE_TYPES).filter((d) => !roots.has(d))).toEqual([]);
  });

  it("TS constants list exactly the schema enums", () => {
    const common = schemaFiles.find((f) => f.stem === "common")!.schema;
    expect(Object.keys(ERROR_CODES).sort()).toEqual([...common.$defs.ErrorCode.enum].sort());
    expect([...WARNING_CODES].sort()).toEqual([...common.$defs.WarningCode.enum].sort());
    expect([...EVENT_TYPES].sort()).toEqual([...stream.$defs.EventType.enum].sort());
    expect([...TRUST_GROUPS]).toEqual([...stream.$defs.TrustGroup.enum]);
    const config = schemaFiles.find((f) => f.stem === "config")!.schema;
    expect(Object.keys(capsFor("free")).sort()).toEqual(Object.keys(config.$defs.Caps.properties).sort());
    expect(Object.keys(DEFAULTS)).toEqual(expect.arrayContaining(Object.keys(capsFor("paid")).filter((k) => k !== "plan")));
  });

  it("DEFAULTS and FREE_PLAN_DEFAULTS match the config.md §9 table", () => {
    const md = readFileSync(join(contractsDir, "config.md"), "utf8");
    const section = md.split("\n## 9.")[1]!.split("\n## ")[0]!;
    const want: Record<string, unknown> = {};
    const free: Record<string, number> = {};
    for (const line of section.split("\n")) {
      const cols = line.split("|").map((c) => c.trim());
      if (cols.length < 6 || !cols[2]!.startsWith("`")) continue;
      const name = cols[2]!.replaceAll("`", "");
      const value = cols[3]!;
      if (value === "—") want[name] = null;
      else if (value.startsWith("[")) want[name] = JSON.parse(value);
      else want[name] = /^-?\d+$/.test(value) ? Number(value) : value;
      if (cols[4] !== "") free[name] = Number(cols[4]);
    }
    expect(Object.keys(want).length).toBeGreaterThan(100);
    expect({ ...DEFAULTS, ...PROJECT_DEFAULTS }).toEqual(want);
    expect(Object.keys(PROJECT_DEFAULTS).filter((name) => name in DEFAULTS)).toEqual([]);
    expect(FREE_PLAN_DEFAULTS).toEqual(free);
  });

  it("push.json allows exactly the hosts of PUSH_HOSTS, and its lengths are the defaults", () => {
    const push = schemaFiles.find((f) => f.stem === "push")!.schema.$defs;
    const list = (hosts: readonly string[]): string => hosts.map((h) => h.replaceAll(".", "\\.")).join("|");
    expect(push.PushEndpoint.pattern).toBe(`^https://((?:[a-z0-9-]+\\.)+(?:${list(PUSH_HOSTS.under)})|${list(PUSH_HOSTS.exact)})/[^\\s#]+$`);
    expect(push.PushEndpoint.maxLength).toBe(DEFAULTS.pushEndpointMaxChars);
    expect(push.PushTitle.maxLength).toBe(2 * DEFAULTS.pushNameMaxChars + " on ".length);
  });

  it("the limits of a device's hardware in the schemas are the defaults", () => {
    const stream = schemaFiles.find((f) => f.stem === "stream")!.schema.$defs;
    const device = schemaFiles.find((f) => f.stem === "files-api")!.schema.$defs.Device;
    expect(stream.HardwareText.maxLength).toBe(DEFAULTS.hardwareTextMaxChars);
    expect(stream.HardwareBytes.maximum).toBe(DEFAULTS.hardwareBytesMax);
    expect(stream.Hardware.properties.cpus.maximum).toBe(DEFAULTS.hardwareCpusMax);
    expect(stream.Hardware.properties.gpus.maxItems).toBe(DEFAULTS.hardwareGpusMax);
    expect(device.properties.diskFreeBytes.maximum).toBe(DEFAULTS.hardwareBytesMax);
  });

  // D-342 (from design rule D-486, 5.3 point 10); app/internal/contract TestSessionModesAsk checks Go against these.
  it("the default session mode asks and is on the list; no list or default holds a mode where a model or nothing answers", () => {
    const remote: readonly string[] = DEFAULT_REMOTE_SESSION_MODES;
    const asksFirst: readonly string[] = ASK_FIRST_AGENT_MODES;
    expect(remote).toContain(DEFAULT_SESSION_MODE);
    expect(asksFirst).toContain(DEFAULT_SESSION_MODE);
    for (const m of NEVER_REMOTE_SESSION_MODES) {
      expect(m).not.toBe(DEFAULT_SESSION_MODE);
      expect(remote).not.toContain(m);
      expect(asksFirst).not.toContain(m);
    }
  });

  // D-370; app/internal/contract TestSessionModesAsk checks Go against these.
  it("the owner's yes opens modes that are refused without it, never dontAsk, and every mode of the picker has a name", () => {
    const never: readonly string[] = NEVER_REMOTE_SESSION_MODES;
    for (const m of OWNER_YES_MODES) expect(never).toContain(m);
    expect(OWNER_YES_MODES).not.toContain("dontAsk");
    expect(Object.keys(SESSION_MODE_NAMES)).toEqual([...DEFAULT_REMOTE_SESSION_MODES, ...OWNER_YES_MODES]);
  });
});

// auth.md §4.5 (D-371): app/internal/contract TestOwnerYesExample checks the same files in Go.
describe("the owner's yes", () => {
  const proof = readJson(join(examplesDir, "auth", "OwnerProof.json")) as OwnerProof;
  const parsed = readJson(join(examplesDir, "auth", "OwnerYesStatement.json")) as OwnerYesStatement;
  const text = proof.yes!.statement;
  const sha256 = (data: string | Buffer) => createHash("sha256").update(data).digest();

  it("has one written form, whatever the order of the agents", () => {
    expect(JSON.parse(text)).toEqual(parsed);
    expect(ownerYesStatement(parsed)).toBe(text);
    const two = (modes: Record<string, string[]>) => ownerYesStatement({ ...parsed, modes });
    expect(two({ gemini: ["a"], claude: ["b"] })).toBe(two({ claude: ["b"], gemini: ["a"] }));
  });

  it("is a passkey's signature over the statement's hash, for this host, with the owner verified", () => {
    const clientData = Buffer.from(proof.yes!.clientDataJSON, "base64url");
    const authData = Buffer.from(proof.yes!.authenticatorData, "base64url");
    expect(JSON.parse(clientData.toString("utf8"))).toMatchObject({ type: "webauthn.get", challenge: sha256(text).toString("base64url"), origin: "https://lunafold.example.com" });
    expect(authData.subarray(0, 32)).toEqual(sha256("lunafold.example.com"));
    expect(authData[32]! & 0x05, "user present and user verified").toBe(0x05);
    const key = proof.passkeys.find((p) => p.passkeyId === parsed.passkeyId)!;
    const publicKey = createPublicKey({ key: Buffer.from(key.publicKey, "base64url"), format: "der", type: "spki" });
    const signed = Buffer.concat([authData, sha256(clientData)]);
    expect(verify("sha256", signed, publicKey, Buffer.from(proof.yes!.signature, "base64url"))).toBe(true);
  });

  it("is what the sign-in options ask for", () => {
    const options = readJson(join(examplesDir, "files-api", "LoginOptionsResponse.owner-yes.json")) as LoginOptionsResponse;
    expect(options.statement).toBe(text);
    expect(options.optionsJSON.challenge).toBe(sha256(text).toString("base64url"));
  });
});

// auth.md §4.7 (D-722): app/internal/contract TestJoinExample checks the same files in Go.
describe("the yes for a new computer", () => {
  const example = (path: string) => readJson(join(examplesDir, path));
  const yes = example("auth/JoinYes.json") as JoinYes;
  const parsed = example("auth/JoinStatement.json") as JoinStatement;
  const wait = example("files-api/JoinWaitResponse.approved.json") as JoinWaitResponse;
  const text = yes.statement;
  const sha256 = (data: string | Buffer) => createHash("sha256").update(data).digest();

  it("has one written form, and every other form is refused", () => {
    expect(parseJoin(text)).toEqual(parsed);
    expect(joinText(parsed)).toBe(text);
    expect(wait.yes).toEqual(yes);
    for (const bad of [text.replace("join", "owner-yes"), text.replace('"v":1', '"v":2'), text.replace('"v":1', '"v":1,"x":1'), text.replace('"v":1', '"v": 1'), `${text} `, "join"]) {
      expect(parseJoin(bad), bad).toBeNull();
    }
  });

  it("names the claim of the computer that asks, and the number that opens its hash", () => {
    const { claim } = example("files-api/JoinDeviceRequest.json") as JoinDeviceRequest;
    const ask = example("files-api/CreateJoinRequest.json") as CreateJoinRequest;
    expect(sha256(claim).toString("hex")).toBe(parsed.claimSha256);
    expect(ask.claimSha256).toBe(parsed.claimSha256);
    expect(sha256(joinNumberText(claim, parsed.number)).toString("hex")).toBe(ask.numberSha256);
  });

  it("is a passkey's signature over the statement's hash, for this host, with the owner verified", () => {
    const clientData = Buffer.from(yes.clientDataJSON, "base64url");
    const authData = Buffer.from(yes.authenticatorData, "base64url");
    expect(JSON.parse(clientData.toString("utf8"))).toMatchObject({ type: "webauthn.get", challenge: sha256(text).toString("base64url"), origin: `https://${parsed.host}` });
    expect(authData.subarray(0, 32)).toEqual(sha256(parsed.host));
    expect(authData[32]! & 0x05, "user present and user verified").toBe(0x05);
    const key = wait.passkeys!.find((p) => p.passkeyId === parsed.passkeyId)!;
    const publicKey = createPublicKey({ key: Buffer.from(key.publicKey, "base64url"), format: "der", type: "spki" });
    expect(verify("sha256", Buffer.concat([authData, sha256(clientData)]), publicKey, Buffer.from(yes.signature, "base64url"))).toBe(true);
  });

  it("is what the options ask for", () => {
    const options = example("files-api/LoginOptionsResponse.join.json") as LoginOptionsResponse;
    expect(options.statement).toBe(text);
    expect(options.optionsJSON.challenge).toBe(sha256(text).toString("base64url"));
  });

  it("the number's pattern has the length of the default", () => {
    const auth = schemaFiles.find((f) => f.stem === "auth")!.schema.$defs;
    expect(auth.JoinNumber.pattern).toBe(`^[0-9]{${DEFAULTS.joinNumberDigits}}$`);
  });
});

// contentHash = SHA-256 of the UTF-8 bytes of `data` as the emitter serialized it (stream.md §8.2);
// the examples use the compact JSON.stringify form.
describe("event content hashes", () => {
  const events: { file: string; event: { contentHash: string; data: unknown } }[] = [];
  const collect = (file: string, node: Json): void => {
    if (Array.isArray(node)) node.forEach((n) => collect(file, n));
    else if (node && typeof node === "object") {
      if (typeof node.eventKey === "string" && typeof node.contentHash === "string" && "data" in node) {
        events.push({ file, event: node as { contentHash: string; data: unknown } });
      }
      Object.values(node).forEach((n) => collect(file, n));
    }
  };
  for (const ex of examples.filter((e) => e.valid)) collect(`${ex.stem}/${ex.file}`, ex.data);

  it("there are events to check", () => expect(events.length).toBeGreaterThan(10));
  it.each(events.map((e, i) => [`${e.file}#${i}`, e.event] as const))("%s", (_name, event) => {
    const digest = createHash("sha256").update(JSON.stringify(event.data), "utf8").digest("hex");
    expect(event.contentHash).toBe(digest);
  });
});

// enc (state.md §16): a reference implementation checks the normative vectors in
// examples/state/EncVectors.json, so the vectors stay self-consistent.
describe("enc vectors", () => {
  const name = (input: string): string => {
    let out = "";
    for (let i = 0; i < input.length; i++) out += /[A-Za-z0-9]/.test(input[i]!) ? input[i] : "-";
    return out;
  };
  const enc = (input: string): string => {
    const n = name(input);
    if (n.length <= 200) return n;
    let h = 0;
    for (let i = 0; i < input.length; i++) h = (Math.imul(h, 31) + input.charCodeAt(i)) | 0;
    return `${n.slice(0, 200)}-${Math.abs(h).toString(36)}`;
  };
  const fallback = (input: string): string =>
    `${name(input).slice(0, 126)}-${createHash("sha256").update(input, "utf8").digest("hex").slice(0, 16)}`;
  const vectors: { name: string; input: string; output: string; linuxFallback?: string }[] = readJson(
    join(examplesDir, "state", "EncVectors.json"),
  ).vectors;

  it("covers the required cases", () =>
    expect(vectors.map((v) => v.name).sort()).toEqual(
      ["e-acute-nfc", "e-acute-nfd", "emoji-non-bmp", "hash-min-int32", "long-ascii-250", "short"].sort(),
    ));
  it.each(vectors.map((v) => [v.name, v] as const))("%s", (_n, v) => {
    expect(enc(v.input)).toBe(v.output);
    if (v.output.length > 143) expect(fallback(v.input)).toBe(v.linuxFallback);
    else expect(v.linuxFallback).toBeUndefined();
  });
});

// state.md §10.3 and §10.4: the constants equal the normative example; the same cases run in Go.
describe("path rules", () => {
  it("PATH_RULES equals examples/state/PathRules.json", () =>
    expect(PATH_RULES).toEqual(readJson(join(examplesDir, "state", "PathRules.json"))));
  it.each([
    [".env", true, false],
    ["app/.env.local", true, false],
    [".env.example", false, false],
    ["sub/.aws/config", true, false],
    ["x/.git/hooks/pre-commit", true, true],
    ["notes/task-sk.md", false, false],
    [".git/config", false, true],
    ["lib/.git/objects/ab/cdef", false, false],
    [".git/HEAD", false, false],
    [".claude/settings.json", false, true],
    [".claude/memory/notes.md", false, true],
    ["pkg/.claude/agents/x/memory/m.md", false, true],
    [".claude/skills/memory/SKILL.md", false, true],
    [".claude/agent-memory/reviewer/MEMORY.md", false, false],
    [".mcp.json", false, true],
    ["src/.vscode/tasks.json", false, true],
    ["shop/.lunafold/setup.sh", false, true], // the router's own; Go's list, which decides what a laptop reviews, has it not
    ["shop/.lunafold/notes.md", false, false],
    ["CLAUDE.md", false, false],
    ["sam/.claude/.credentials.json", true, true],
    ["box/.credentials.json", true, false],
    // Login files of tools (D-560), and beside them the files that people do keep in a project.
    ["homes/claude-work/.credentials.json", true, false],
    ["homes/claude-work/.credentials.json.tmp.cc52acc9", true, false],
    [".claude.json", false, false],
    [".claude-work/.claude.json.tmp.2942327.410b0df6512e", true, false],
    [".claude/.claude.json", true, true],
    [".claude/backups/.claude.json.backup.1766000000000", true, true],
    [".claude/backups/notes.md", false, true],
    ["homes/claude-work/.device-keys.json", true, false],
    [".config/anthropic/credentials/default.json", true, false],
    [".config/anthropic/configs/default.json", false, false],
    ["app/.codex/auth.json", true, true],
    ["app/.codex/config.toml", false, true],
    [".codex/.auth-Xy12Zw", true, true],
    [".codex/secrets/codex_auth.age", true, true],
    ["locales/en/auth.json", false, false],
    [".gf/auth.json", false, false],
    [".gemini/oauth_creds.json", true, true],
    [".gemini/mcp-oauth-tokens.json", true, true],
    [".gemini/mcp-oauth-tokens-v2.json", true, true],
    [".gemini/antigravity-cli/antigravity-oauth-token", true, true],
    [".gemini/antigravity/mcp_oauth_tokens.json", true, true],
    [".gemini/antigravity-cli/byok-secrets.json", true, true],
    [".gemini/antigravity-cli/settings.json", false, true],
    ["src/antigravity-oauth-token.ts", false, false],
    [".gemini/settings.json", false, true],
    [".local/share/opencode/mcp-auth.json", true, false],
    [".local/share/opencode/opencode.db-wal", true, false],
    [".agents/default/opencode/auth.json", false, true],
    [".copilot/config.json", true, false],
    [".copilot/settings.json", false, false],
    [".copilot/mcp-oauth-config/x.json", true, false],
    [".copilot/mcp-secrets/index.json", true, false],
    [".copilot/mcp-config.json", false, false],
    [".grok/mcp_credentials.json", true, false],
    [".grok/auth.json.corrupt.1766000000000", true, false],
    [".grok/.4242.0.tmp", true, false],
    [".grok/config.toml", false, false],
    [".kimi-code/credentials/mcp/x.json", true, false],
    [".kimi/config.toml", true, false],
    [".kimi-code/local.toml", false, false],
    [".kimi-code/mcp.json", false, false],
    [".kimi/skills/x/SKILL.md", false, false],
    [".lunafold/secrets/device-token", true, false],
    ["home/.lunafold/state/trust/key", true, false],
    [".lunafold/state/values/key", true, false],
    [".lunafold/state/jobs.json", false, false],
    ["lunafold-recovery-code.txt", true, false],
    ["Downloads/lunafold-recovery-code (1).txt", true, false],
    ["lunafold-recovery-code copy.txt", true, false],
    ["docs/recovery-code.txt", false, false],
    [".lunafold/machine-setup.sh", false, false],
    ["dotfiles/.config/gh/hosts.yml", true, false],
    ["dotfiles/.config/gh/config.yml", false, false],
    [".config/git/credentials.lock", true, false],
    [".config/git/ignore", false, false],
    [".config/gcloud/credentials.db", true, false],
    ["infra/gcloud/deploy.sh", false, false],
    ["shop-firebase-adminsdk-a1b2c-0123456789.json", true, false],
    [".config/configstore/firebase-tools.json", true, false],
    ["firebase.json", false, false],
    [".azure/msal_token_cache.json", true, false],
    [".azure/pipelines/ci.yml", false, false],
    [".azd/auth/msal/cache.bin", true, false],
    [".wrangler/config/default.toml", true, false],
    [".wrangler/deploy/config.json", false, false],
    [".oci/sessions/DEFAULT/token", true, false],
    [".cloudflared/00000000-0000-4000-8000-000000000000.json", true, false],
    [".cloudflared/config.yml", false, false],
    [".oci/Dockerfile", false, false],
    [".terraform.d/credentials.tfrc.json", true, false],
    [".terraform.d/plugin-cache/.gitignore", false, false],
    [".local/share/com.vercel.cli/auth.json", true, false],
    [".local/share/com.vercel.cli/config.json", false, false],
    [".config/netlify/config.json", true, false],
    ["docs/netlify/config.json", false, false],
    [".config/cursor/auth.json", true, false],
    [".cursor/auth.json", true, false],
    [".cursor/mcp.json", false, false],
    [".factory/auth.v2.file", true, false],
    [".factory/mcp-oauth.v2.file", true, false],
    [".factory/droids/auth.md", false, false],
    [".local/share/kilo/mcp-auth.json", true, false],
    [".local/share/kilo/kilo.db-wal", true, false],
    [".kilo/auth.json", false, false],
    [".qwen/oauth_creds.json.tmp.4242.x", true, false],
    [".qwen/mcp-oauth-tokens.json", true, false],
    [".qwen/settings.json", false, false],
    [".config/github-copilot/apps.json", true, false],
    [".config/github-copilot/hosts.json", true, false],
    ["src/apps.json", false, false],
    [".config/glab-cli/config.yml", true, false],
    [".config/glab-cli/aliases.yml", false, false],
    [".cache/huggingface/token", true, false],
    [".cache/huggingface/stored_tokens", true, false],
    [".cache/huggingface/hub/x/tokenizer.json", false, false],
    [".modal.toml", true, false],
    ["modal.toml", false, false],
    ["backup/rclone.conf", true, false],
    ["backup/rclone.conf.example", false, false],
    [".streamlit/secrets.toml", true, false],
    [".streamlit/config.toml", false, false],
    ["client_secret_1-a.apps.googleusercontent.com.json", true, false],
    ["client_secrets.json", true, false],
    ["fixtures/client_secret_basic.json", false, false],
    ["fixtures/client_secret.example.json", false, false],
    // The name of a branch or a tag is no name of a file (D-1209); every other name in a .git is.
    [".git/refs/heads/kubeconfig-new", false, false],
    ["proj/.git/logs/refs/heads/server.key", false, false],
    ["proj/.git/refs/tags/secrets.json (1)", false, false],
    ["proj/.git/refs/heads/id_rsa/refs/x", false, false],
    [".git/modules/lib/refs/heads/.aws/x", false, true],
    ["proj/.git/id_rsa", true, true],
    ["proj/.git/hooks/refs/x", true, true],
    ["proj/.git.pem/refs/x", true, false],
    [".ssh/.git/refs/heads/main", true, false],
    ["refs/heads/id_rsa", true, false],
    // A copy counts as the name it is a copy of (D-561).
    [".env (conflict from MacBook 2026-12-21 101010)", true, false],
    ["app/.env (conflict from MacBook 2026-12-21 101010 2).local", true, false],
    [".aws (conflict from MacBook 2026-12-21 101010)/credentials", true, false],
    [".codex/auth (1).json", true, true],
    ["credentials - Copy (2).json", true, false],
    [".npmrc copy 2", true, false],
    ["credentials - old.json", true, false],
    ["credentials - guide.json", false, false],
    ["secrets 2.yml", true, false],
    ["credentials.json.bak", true, false],
    [".npmrc (1).old", true, false],
    [".npmrc~", true, false],
    ["server.key.~3~", true, false],
    ["notes.md~", false, false],
    ["~/notes.md", false, false],
    ["credentials(1).json", true, false],
    ["credentials-2.json", true, false],
    ["credentials.json.1", true, false],
    ["server.key.save.1", true, false],
    ["infra/terraform.tfstate.1700000000.backup", true, false],
    [".npmrc.2026-12-21_101010.bak", true, false],
    [".env-old", true, false],
    [".aws_backup/config", true, false],
    [".env-1.example", false, false],
    ["locales/en/auth-2.json", false, false],
    ["releases/v1.2.3-save.md", false, false],
    [".env (conflict from MacBook 2026-12-21 101010).example", false, false],
    ["report (conflict from MacBook 2026-12-21 101010).xlsx", false, false],
    ["credentials guide.json", false, false],
    ["secrets of the forest.yml", false, false],
    ["environment copy.ts", false, false],
  ] as const)("%s", (path, neverSynced, prot) => {
    expect(isNeverSynced(path)).toBe(neverSynced);
    expect(isProtected(path)).toBe(prot);
    // The same path in a case-insensitive space.
    expect(isNeverSyncedIn(path.toUpperCase(), true)).toBe(neverSynced);
  });

  it("knows the names that a file manager gives a copy in each language, and names that are no copy (examples/state/CopyNames.json)", () => {
    const { cases } = readJson(join(examplesDir, "state", "CopyNames.json")) as CopyNames;
    for (const { from, path, neverSynced } of cases) {
      expect([from, path, isNeverSynced(path), isNeverSyncedIn(path.toUpperCase(), true)]).toEqual([from, path, neverSynced, neverSynced]);
    }
    const started = performance.now();
    for (const word of [" copy 2", "副本2", " 副本 2", " - コピー (2)", "~"]) isNeverSynced(`x${word.repeat(250 / word.length)}y`);
    expect(performance.now() - started, "no name takes for ever").toBeLessThan(1000);
  });

  it("a copy of a listed name is listed, whatever made the copy (D-561)", () => {
    const endings = [
      " (conflict from MacBook 2026-12-21 101010 3)", " copy", " copy 2", " - Copy", " - Copy (2)", " (1)", " (copy)", " 2",
      "(1)", "-2", "_2", ".1", ".bak", ".BAK", ".old", ".orig", ".backup", ".save", ".save.1", "~", ".~2~", "-old", " - old",
      "_backup", ".copy", ".2026-12-21_101010.bak",
    ];
    const missed: string[] = [];
    for (const pattern of PATH_RULES.neverSynced) {
      const name = pattern.replace(/\/$|\b\*$/, "").replaceAll("*", "x"); // the star of id_rsa*, not that of .env.*
      const dot = name.lastIndexOf(".");
      const ext = dot > name.lastIndexOf("/") + 1 ? dot : name.length;
      for (const e of endings) {
        for (const p of [name.slice(0, ext) + e + name.slice(ext), name + e, name + e + e]) {
          if (!isNeverSyncedIn(p, false) || !isNeverSyncedIn(p, true) || !isNeverSyncedIn(p.toUpperCase(), true)) missed.push(p);
        }
      }
    }
    expect(missed).toEqual([]);
  });
});

// agent-profiles.md: the files follow the schema, and the schema refuses what a profile must never say. The rules between
// fields are app/internal/contract TestAgentProfiles.
describe("agent profiles", () => {
  const dir = join(contractsDir, "agent-profiles");
  const files = readdirSync(dir).sort();
  const validate = validatorFor({ stem: "agent-profile", def: "AgentProfile" });

  it.each(files)("%s follows the schema", (file) => {
    validate(readJson(join(dir, file)));
    expect(validate.errors ?? []).toEqual([]);
  });

  it("AGENT_PROFILES are those files in the order of lists, with names for texts", () => {
    expect(AGENT_PROFILES.map((p) => `${p.kind}.json`).sort()).toEqual(files);
    for (const p of AGENT_PROFILES) expect(p).toEqual(readJson(join(dir, `${p.kind}.json`)));
    expect(AGENT_PROFILES.map((p) => p.order)).toEqual(AGENT_PROFILES.map((_, i) => i + 1));
    expect([agentName(AGENT_PROFILES[0]!.kind), agentName("myacme")]).toEqual([AGENT_PROFILES[0]!.name, "myacme"]);
    expect(agentProfile("myacme")).toBeUndefined();
    for (const p of AGENT_PROFILES) for (const id of [...p.phone.laptop, ...p.phone.machine]) expect(ownerAnswers(p.modes.find((m) => m.id === id)!.asks), `${p.kind} ${id}`).toBe(true);
  });

  const example = readJson(join(examplesDir, "agent-profile", "AgentProfile.json"));
  it.each([
    ["one that is shown with something not proved", { shown: true }],
    ["a basic one that moves the agent's own files", { sessions: { ...example.sessions, portable: true } }],
    ["a basic one without its trust files", { trust: undefined }],
    ["a kind of the person's own agents", { kind: `${OWN_AGENT_PREFIX}acme` }],
    ["a mode with an unknown answerer", { modes: [{ id: "ask", name: "Ask me", asks: "sometimes" }] }],
    ["a program without a pin", { install: { ...example.install, machine: { version: "pinned" } } }],
    ["a way to sign in without the maker's page", { signIn: { ...example.signIn, ways: [{ way: "own_login", on: ["laptop"], args: ["login"] }] } }],
    ["a key without its variable", { signIn: { ...example.signIn, ways: [{ way: "api_key", on: ["laptop"], terms: "https://acme.example/terms" }] } }],
    ["a field nobody knows", { danger: true }],
  ])("refuses %s", (_name, change) => {
    expect(validate(JSON.parse(JSON.stringify({ ...example, ...change })))).toBe(false);
  });
});

// agent-profiles.md §11: the list follows the schema, and the schema refuses what a row must never say. The rules between
// rows are app/internal/contract TestAgentListRules.
describe("the list of agents", () => {
  const file = readJson(join(contractsDir, "agent-list.json"));
  const validate = validatorFor({ stem: "agent-list", def: "AgentList" });

  it("agent-list.json follows the schema, and only what passed somewhere is offered", () => {
    validate(file);
    expect(validate.errors ?? []).toEqual([]);
    expect(AGENT_LIST).toEqual(file.agents.filter((a: Json) => a.systems.length > 0));
    for (const a of file.agents) expect(listedAgent(a.kind)).toEqual(a);
    expect(listedAgent("myacme")).toBeUndefined();
  });

  const example = readJson(join(examplesDir, "agent-list", "AgentList.json"));
  const [npm, archive] = example.agents;
  it.each([
    ["a kind of the person's own agents", { ...npm, kind: `${OWN_AGENT_PREFIX}acme` }],
    ["a pin of both kinds", { ...npm, archives: archive.archives }],
    ["no pin", { ...npm, npm: undefined }],
    ["an archive without a hash", { ...archive, archives: { "linux-x64": { url: "https://birch.example/b.zip", entry: "birch" } } }],
    ["a download without TLS", { ...archive, archives: { "linux-x64": { ...archive.archives["linux-arm64"], url: "http://birch.example/b.zip" } } }],
    ["a system nobody knows", { ...archive, systems: ["plan9-x64"] }],
    ["a version that is not exact", { ...npm, version: "latest" }],
    ["a line about it that is too long", { ...npm, about: "x".repeat(81) }],
    ["arguments for a way that runs nothing", { ...npm, signIn: [{ id: "a", name: "A", type: "agent", args: ["login"] }] }],
    ["a way to sign in of another type", { ...npm, signIn: [{ id: "a", name: "A", type: "env_var" }] }],
    ["a field nobody knows", { ...npm, tested: false }],
  ])("refuses %s", (_name, agent) => {
    expect(validate(JSON.parse(JSON.stringify({ ...example, agents: [agent] })))).toBe(false);
  });
});

// power.md §2 and §3: the tables equal the normative examples; app/internal/contract TestPowerTables checks Go.
describe("power tables", () => {
  it("POWER_PROVIDERS, POWER_ERRORS and POWER_CLASSES equal the examples and the schema", () => {
    expect(POWER_PROVIDERS).toEqual(readJson(join(examplesDir, "power", "PowerProviders.json")));
    const { aws, azure } = readJson(join(examplesDir, "power", "PowerErrors.json"));
    expect(POWER_ERRORS).toEqual({ aws, azure });
    const power = schemaFiles.find((f) => f.stem === "power")!.schema;
    expect([...POWER_CLASSES]).toEqual(power.$defs.PowerClass.enum);
  });
  it.each([
    ["aws", "UnauthorizedOperation You are not authorized to perform this operation.", "not_allowed"],
    ["aws", "InsufficientInstanceCapacity", "no_capacity"],
    ["azure", "OperationNotAllowed Operation 'start' is not allowed on VM 'x' since another\n operation is in progress.", "busy"],
    ["azure", "invalid_client AADSTS7000215: Invalid client secret provided.", "not_signed_in"],
    ["azure", "SomethingNew", "failed"],
  ] as const)("%s: %s", (provider, text, cls) => expect(classifyPower(provider, text)).toBe(cls));
});
