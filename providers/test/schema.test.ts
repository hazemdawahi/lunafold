// Provider outputs validate against contracts/schema/machine.json (ProviderStatus, SizeOption).
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import common from "../../contracts/schema/common.json";
import machine from "../../contracts/schema/machine.json";
import { FlyProvider } from "../src/fly/provider.ts";
import { OwnProvider } from "../src/own.ts";
import { drive, useFakeTime } from "./helpers/drive.ts";
import { FakeFly, SMALL_GUEST } from "./helpers/fake-fly.ts";

const ajv = new Ajv2020({ strict: true, strictTypes: false, strictRequired: false, allowUnionTypes: true, allErrors: true });
addFormats(ajv);
ajv.addSchema(common);
// Without what a server says of itself: that refers to files of the contracts that no provider has to do with.
const { RunnerHealth: _health, RunnerSync: _sync, ...$defs } = machine.$defs;
ajv.addSchema({ $schema: machine.$schema, $id: machine.$id, $defs });

function check(def: string, value: unknown): void {
  const validate = ajv.getSchema(`${machine.$id}#/$defs/${def}`);
  if (!validate) throw new Error(`no schema for ${def}`);
  const ok = validate(value);
  expect(validate.errors ?? [], `${def}: ${JSON.stringify(value)}`).toEqual([]);
  expect(ok).toBe(true);
}

beforeEach(useFakeTime);
afterEach(() => {
  vi.useRealTimers();
});

describe("machine.json conformance", () => {
  it("Fly status in every state, with and without exits, and sizes for both plans", async () => {
    for (const state of ["stopped", "started", "launch_failed", "destroyed", "brand_new", "replacing"]) {
      for (const plan of ["free", "paid"] as const) {
        const fake = new FakeFly();
        fake.addToken({ value: "FlyV1 fm2_fake", orgSlug: "personal", orgName: "Personal" });
        const app = fake.addApp("lunafold-abc123");
        const m = fake.addMachine(app, { state, region: "nrt", config: { image: "img", guest: { ...SMALL_GUEST, cpu_kind: "performance" } } });
        fake.exit(m, 137, true);
        const p = new FlyProvider({ token: "FlyV1 fm2_fake", app: app.name, machineId: m.id, plan, fetch: fake.fetch });
        check("ProviderStatus", await drive(p.status()));
        for (const size of await drive(p.sizes())) check("SizeOption", size);
      }
    }
  });

  it("own status", async () => {
    check("ProviderStatus", await new OwnProvider().status());
  });
});
