// The router's tests run against the contract's FakeMachineProvider; the same scenario on the Fly provider (over the
// fake Fly API) must give the same results wherever the fake defines behavior.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { FakeMachineProvider, flySizeOptions, ProviderError, type MachineProvider } from "../src/contracts.ts";
import { FlyProvider } from "../src/fly/provider.ts";
import { OwnProvider } from "../src/own.ts";
import { drive, useFakeTime } from "./helpers/drive.ts";
import { FakeFly, SMALL_GUEST } from "./helpers/fake-fly.ts";

const TOKEN = "FlyV1 fm2_fake-parity-token";

function flyProvider(): MachineProvider {
  const fake = new FakeFly();
  fake.addToken({ value: TOKEN, orgSlug: "personal", orgName: "Personal" });
  const app = fake.addApp("lunafold-parity");
  const image = "ghcr.io/hazemdawahi/lunafold-machine:0.1.0@sha256:" + "a".repeat(64);
  const m = fake.addMachine(app, { state: "stopped", region: "iad", config: { image, guest: { ...SMALL_GUEST }, env: { LUNAFOLD_PROVIDER: "fly" } } });
  return new FlyProvider({ token: TOKEN, app: app.name, machineId: m.id, plan: "paid", fetch: fake.fetch });
}

async function code(p: Promise<unknown>): Promise<unknown> {
  return drive(p).then(
    () => "ok",
    (e: unknown) => (e instanceof ProviderError ? e.code : e),
  );
}

async function scenario(p: MachineProvider): Promise<unknown[]> {
  const state = async () => (await drive(p.status())).state;
  const seen: unknown[] = [await state()];
  await drive(p.start());
  seen.push(await state());
  await drive(p.start());
  seen.push(await state());
  seen.push(await code(p.resize("medium")));
  await drive(p.stop());
  seen.push(await state());
  await drive(p.stop());
  await drive(p.resize("medium"));
  const status = await drive(p.status());
  // lastExit is not compared: the fake always reports null, Fly reports the clean stop (exit code 0).
  seen.push(status.state, status.size?.id);
  seen.push(await drive(p.sizes()));
  return seen;
}

beforeEach(useFakeTime);
afterEach(() => {
  vi.useRealTimers();
});

describe("parity with FakeMachineProvider", () => {
  it("start, stop, resize, status and sizes give the fake's results on Fly", async () => {
    const expected = await scenario(new FakeMachineProvider("fly", "paid"));
    expect(expected).toEqual(["stopped", "started", "started", "invalid_state", "stopped", "stopped", "medium", flySizeOptions(1, "paid")]);
    expect(await scenario(flyProvider())).toEqual(expected);
  });

  it("an own machine lists no sizes, like the fake of kind own", async () => {
    expect(await drive(new OwnProvider().sizes())).toEqual(await drive(new FakeMachineProvider("own").sizes()));
  });
});
