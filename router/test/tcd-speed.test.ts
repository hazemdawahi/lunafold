import { env } from "cloudflare:workers";
import { runInDurableObject } from "cloudflare:test";
import { expect, it } from "vitest";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { contentIdOf } from "../../contracts/ts/src/files-service.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { bootstrap, call, key, ok, type Json } from "./helpers/client.ts";
import { folderOf, listOf, machine, Signer } from "./helpers/signed-changes.ts";

it("speed", async () => {
  setProviderFactory(() => new FakeMachineProvider("fly", "paid"));
  const dep = await bootstrap("fly");
  const space = dep.space.spaceId;
  const who = { token: dep.laptop.token };
  const me = await Signer.make(dep.laptop.device.deviceId, dep.deploymentId);
  const list = listOf(1, space, [machine(me, "computer")]);
  const use = (l: Json) => runInDurableObject(env.CONTROL.getByName("control"), (c: Json) => void (c.app.trustList = () => l));
  let n = 0;
  const said: string[] = [];
  const run = async (signed: boolean, dir: string, folders: number) => {
    await use(signed ? list : null);
    const at = (i: number) => (folders === 1 ? dir : `${dir}/${i % folders}`);
    const mk = [folderOf(dir), ...(folders === 1 ? [] : Array.from({ length: folders }, (_, i) => folderOf(`${dir}/${i}`)))];
    const all: Json[] = [];
    for (let i = 0; i < 5000; i++) {
      const chunks = [{ sha256: await sha256Hex(`${dir}${i}`), size: 1200 }];
      all.push({ op: "put", path: `${at(i)}/component-${i}.tsx`, base: { absent: true }, kind: "file", mtimeMs: 1_765_000_000_000, size: 1200, chunks, crc32: "00000000", exec: false, contentId: await contentIdOf(chunks) });
    }
    const out: Json[] = [];
    for (const c of [...mk, ...all]) out.push(signed ? await me.change(space, c) : c);
    const bodies = [out.slice(0, mk.length), ...Array.from({ length: 5 }, (_, i) => out.slice(mk.length + i * 1000, mk.length + (i + 1) * 1000))];
    const t = performance.now();
    for (const changes of bodies) await ok(call("POST", `/v1/ns/${space}/commit`, who, { idempotencyKey: key(++n), changes }));
    return performance.now() - t;
  };
  await run(false, "warm", 50);
  for (const folders of [50, 1]) {
    const times: Record<string, number[]> = { plain: [], signed: [] };
    for (let r = 0; r < 9; r++) for (const s of r % 2 ? [true, false] : [false, true]) times[s ? "signed" : "plain"]!.push(await run(s, `${s ? "s" : "p"}${folders}x${r}`, folders));
    const med = (a: number[]) => Math.round(a.toSorted((x, y) => x - y)[4]!);
    said.push(`SPEED folders=${folders} plain=${med(times.plain!)} signed=${med(times.signed!)} min plain=${Math.round(Math.min(...times.plain!))} signed=${Math.round(Math.min(...times.signed!))}`);
  }
  expect(said).toEqual([]);
}, 600_000);
