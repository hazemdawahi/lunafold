// A run that is killed at any of its calls, before the call or after it did its work, and the same command again: one
// computer in the hub, one folder and one background program, and nothing of the person's is touched.
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { HOME } from "../helpers/world.ts";
import { type Cut, JoinWorld, LINE } from "./world.ts";

const DEV = `${HOME}/dev`;
const mine = (w: JoinWorld) => [...w.fs.files.keys()].filter((f) => f.startsWith(`${DEV}/`)).map((f) => [f, w.fs.text(f)]);

async function world(files: boolean, sessions: boolean): Promise<JoinWorld> {
  const w = new JoinWorld();
  w.sessions = sessions;
  if (files) w.fs.writeSync(`${DEV}/old.txt`, "old work");
  return w;
}

/** The end that every way has to reach. */
function whole(w: JoinWorld, files: boolean, what: string): void {
  const live = w.hub1.joined();
  const folder = files ? `${DEV}-2` : DEV;
  expect(live.map((c) => c.hello), what).toEqual([true]);
  expect(w.keychain.get("device-token"), what).toBe(live[0]?.token);
  expect(w.trusted(), what).toBe(true);
  expect(w.config(), what).toMatchObject({ deviceId: live[0]?.id, deviceName: live[0]?.name, spaces: [{ path: folder }] });
  expect(w.config().spaces, what).toHaveLength(1);
  expect(w.folders(), what).toEqual(files ? [DEV, folder] : [folder]);
  expect(w.loaded.size, what).toBe(1);
  expect(w.hub1.waiting(), what).toEqual([]);
  expect(w.cf.live.size, what).toBe(0);
  expect(w.prompt.asked, what).toEqual([]);
  expect(mine(w), what).toEqual(files ? [[`${DEV}/old.txt`, "old work"]] : []);
  if (w.env.LUNAFOLD_SESSIONS === undefined) expect(w.npmRuns, what).toEqual([]);
  w.noSecrets();
}

describe.each([
  ["by name", "my-workspace", true],
  ["by the line", LINE, true],
  ["by the line, without sessions of our own", LINE, false],
])("killed at every call, %s", (_, word, sessions) => {
  it.each([false, true])("then run again; ~/dev has files: %s", async (files) => {
    const straight = await world(files, sessions);
    expect(await straight.join([word])).toBe(0);
    whole(straight, files, "straight");
    const calls = straight.outs;
    expect(calls.length).toBeGreaterThan(40);
    const twice: string[] = [];
    for (let at = 1; at <= calls.length; at++) {
      for (const after of [false, true]) {
        const w = await world(files, sessions);
        const cut: Cut = { at, after };
        const what = `${at}/${calls.length} ${after ? "after" : "before"} ${calls[at - 1]}`;
        expect(await w.join([word], { cut }), what).toBeNull();
        const yes = w.hub1.computers.length > 1;
        const key = w.record().done?.keychain !== undefined;
        // The person makes a new line where the first one is used up. A run that was killed after the hub gave the key and
        // before the record had it asks for a new one: ten minutes later the hub drops the computer that never said hello.
        if (!key) w.hub1.doors.set("K7QM-4XWP", 0);
        w.t += DEFAULTS.joinRequestTtlMs + 60_000;
        const before = w.hub1.computers.length;
        expect(await w.join([word]), `${what}\n${w.text}`).toBe(0);
        whole(w, files, what);
        if (w.hub1.computers.length > 2) twice.push(what);
        // With its key kept, a computer needs no second yes.
        if (yes && key && w.hub1.computers.length > before) expect.fail(`a second yes: ${what}`);
      }
    }
    // No other moment makes a second device, and the first is gone by then.
    expect(new Set(twice.map((what) => what.replace(/^\d+\/\d+ /, "")))).toMatchInlineSnapshot(`
      Set {
        "after hub.call POST",
        "before lunafold.keychainSetDeviceToken /Users/owner/.lunafold/bin/lunafold",
        "after lunafold.keychainSetDeviceToken /Users/owner/.lunafold/bin/lunafold",
        "before lunafold.joinCheck /Users/owner/.lunafold/bin/lunafold",
        "after lunafold.joinCheck /Users/owner/.lunafold/bin/lunafold",
        "before fs.writeFileAtomic /Users/owner/.lunafold/setup-state.json",
      }
    `);
  }, 120_000);
});
