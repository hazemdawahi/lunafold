// Environment values (values.md): the context of a sealed value, the owner's statement and the names, against the same
// examples and cases as app/internal/contract/values_test.go. The browser's sealing is tested in router/web.
import { createHash, createPublicKey, verify } from "node:crypto";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { DEFAULTS, isNeverSynced } from "../src/index.ts";
import {
  isValueName,
  isValuesFile,
  parseValuesYes,
  SEAL_KEY,
  sealInfo,
  valuesYesCovers,
  valuesYesText,
  type SealContext,
  type ValuesYes,
  type ValuesYesStatement,
} from "../src/values.ts";

const contractsDir = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const readJson = (...path: string[]): any => JSON.parse(readFileSync(join(contractsDir, ...path), "utf8"));
const defs = readJson("schema", "values.json").$defs;
const example = (name: string): any => readJson("examples", "values", `${name}.json`);
const unb64 = (s: string) => Buffer.from(s, "base64url");
const sha256 = (b: Buffer | string) => createHash("sha256").update(b).digest();

describe("the context of a sealed value", () => {
  const vectors: { name: string; context: SealContext; info: string; publicKey: string }[] = example("SealVectors").vectors;

  it.each(vectors.map((v) => [v.name, v] as const))("%s", (_name, v) => {
    expect(Buffer.from(sealInfo(v.context)).toString("base64url")).toBe(v.info);
    expect(v.publicKey).toMatch(SEAL_KEY);
  });
  it("refuses a NUL, so that no two contexts give the same bytes", () =>
    expect(() => sealInfo({ ...vectors[0]!.context, root: "a\0b" })).toThrow());
  it("SEAL_KEY is the schema's pattern", () => expect(SEAL_KEY.source).toBe(defs.SealKey.pattern));
});

describe("the owner's yes", () => {
  const yes: ValuesYes = example("ValuesYes");
  const statement: ValuesYesStatement = example("ValuesYesStatement");
  // The passkey that signed the example (SPKI, base64url).
  const publicKey = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEw73ApFMdMCfcxELivpKzzJ-ot6-ThAh0TvckIQ7OwAVLMt2Fq4sVt7vmEQwmUS8bh3lEO8fdSBVZOXYVRR-nBg";

  it("is a signature over the SHA-256 of the statement's bytes", () => {
    const clientData = unb64(yes.clientDataJSON);
    const challenge = sha256(yes.statement).toString("base64url");
    expect(JSON.parse(clientData.toString("utf8"))).toMatchObject({ type: "webauthn.get", challenge });
    expect(example("ValuesYesOptionsResponse")).toMatchObject({ statement: yes.statement, optionsJSON: { challenge } });
    const key = createPublicKey({ key: unb64(publicKey), format: "der", type: "spki" });
    expect(verify("sha256", Buffer.concat([unb64(yes.authenticatorData), sha256(clientData)]), key, unb64(yes.signature))).toBe(true);
  });

  const odd: ValuesYesStatement = {
    lunafold: "values-yes",
    v: 1,
    deploymentId: "d",
    passkeyId: "p",
    project: { spaceId: "s", root: 'a\u2028<&>"é' },
    deviceId: null,
    keys: [
      { deviceId: "dev_2", sealKey: "k2" },
      { deviceId: "dev_1", sealKey: "k1" },
    ],
    at: 5,
    nonce: "n",
  };
  const oddKeys = '[{"deviceId":"dev_1","sealKey":"k1"},{"deviceId":"dev_2","sealKey":"k2"}]';
  const oddText = `{"lunafold":"values-yes","v":1,"deploymentId":"d","passkeyId":"p","project":{"spaceId":"s","root":"a\\u2028<&>\\"é"},"deviceId":null,"keys":${oddKeys},"at":5,"nonce":"n"}`;

  it("has one written form, the same as Go's", () => {
    expect(valuesYesText(statement)).toBe(yes.statement);
    expect(parseValuesYes(yes.statement)).toEqual(statement);
    expect(valuesYesText(odd)).toBe(oddText);
    expect(parseValuesYes(oddText)?.keys.map((k) => k.deviceId)).toEqual(["dev_1", "dev_2"]);
  });
  it.each([
    ["another kind", yes.statement.replace("values-yes", "owner-yes")],
    ["another version", yes.statement.replace('"v":1', '"v":2')],
    ["a space", yes.statement.replace('"v":1', '"v": 1')],
    ["another case", yes.statement.replace('sh8d","keys"', 'sh8d","Keys"')],
    ["a key twice", yes.statement.replace('"at":', '"deviceId":null,"at":')],
    ["an unknown key", yes.statement.replace('"at":', '"until":1,"at":')],
    ["text after", `${yes.statement} `],
    ["a number for a text", oddText.replace('"nonce":"n"', '"nonce":7')],
    ["a list for a machine", oddText.replace('"deviceId":null', '"deviceId":["dev_1"]')],
    ["a text for a number", oddText.replace('"at":5', '"at":"5"')],
    ["a fraction", oddText.replace('"at":5', '"at":5.5')],
    ["a null in a project", oddText.replace('"spaceId":"s"', '"spaceId":null')],
    ["no list of keys", oddText.replace(oddKeys, "null")],
    ["keys not in order", oddText.replace(oddKeys, '[{"deviceId":"dev_2","sealKey":"k2"},{"deviceId":"dev_1","sealKey":"k1"}]')],
    ["nothing", ""],
    ["null", "null"],
  ])("refuses %s", (_name, text) => {
    expect([yes.statement, oddText]).not.toContain(text);
    expect(parseValuesYes(text)).toBeNull();
  });

  const shop = { spaceId: "spc_1", root: "shop" };
  const blog = { spaceId: "spc_1", root: "blog" };
  it.each([
    ["this project on this machine", shop, "dev_1", shop, "dev_1", "k1", true],
    ["another project", shop, "dev_1", blog, "dev_1", "k1", false],
    ["the same folder in another space", shop, "dev_1", { spaceId: "spc_2", root: "shop" }, "dev_1", "k1", false],
    ["a folder below", shop, "dev_1", { spaceId: "spc_1", root: "shop/api" }, "dev_1", "k1", false],
    ["another machine", shop, "dev_1", shop, "dev_2", "k2", false],
    ["the machine with a new key", shop, "dev_1", shop, "dev_1", "k2", false],
    ["every project on this machine", null, "dev_1", blog, "dev_1", "k1", true],
    ["every project, the machine with a new key", null, "dev_1", blog, "dev_1", "k2", false],
    ["this project on every machine", shop, null, shop, "dev_9", "k9", true],
    ["another project on every machine", shop, null, blog, "dev_1", "k1", false],
    ["every project on every machine", null, null, blog, "dev_9", "k9", true],
  ] as const)("covers %s", (_name, project, deviceId, ask, to, key, want) =>
    expect(valuesYesCovers({ ...statement, project, deviceId, keys: [{ deviceId: "dev_1", sealKey: "k1" }, { deviceId: "dev_2", sealKey: "k2" }] }, ask, to, key)).toBe(want),
  );
});

describe("names", () => {
  it.each([
    [".env", true],
    ["apps/web/.env", true],
    [".env.local", true],
    [".env.production.local", true],
    ["apps/api/.dev.vars", true],
    [".env.example.local", true],
    [".env.example", false],
    ["a/.env.sample", false],
    [".env.template", false],
    [".env.", false],
    [".envrc", false],
    ["env", false],
    ["a.env", false],
    [".ENV", false],
    [".env/config", false],
    [".dev.vars.example", false],
    ["", false],
    [".env.Example", false],
    ["a/.env.SAMPLE", false],
    [".env.Template", false],
    [".env.Local", true],
    [".env.EXAMPLES", true],
  ])("the file %j", (path, want) => {
    expect(isValuesFile(path)).toBe(want);
    expect(new RegExp(defs.ValuesFileName.allOf[1].pattern, "u").test(path)).toBe(want);
    if (want) expect(isNeverSynced(path)).toBe(true);
  });
  it.each([
    ["DATABASE_URL", true],
    ["_", true],
    ["a1", true],
    ["A".repeat(DEFAULTS.valueNameMaxChars), true],
    ["", false],
    ["1A", false],
    ["A-B", false],
    ["A.B", false],
    ["A B", false],
    ["A=1", false],
    ["É", false],
    ["A\n", false],
    ["A".repeat(DEFAULTS.valueNameMaxChars + 1), false],
  ])("the value %j", (name, want) => {
    expect(isValueName(name)).toBe(want);
    expect(new RegExp(defs.ValueName.pattern, "u").test(name)).toBe(want);
  });
  it("the schema's limits are the defaults", () => {
    expect(defs.ValueNames.maxItems).toBe(DEFAULTS.valueNamesMax);
    expect(defs.PutValuesFileRequest.properties.copies.maxItems).toBe(DEFAULTS.valueCopiesPerRequestMax);
    expect(defs.ValueName.pattern).toContain(`{0,${DEFAULTS.valueNameMaxChars - 1}}`);
  });
});
