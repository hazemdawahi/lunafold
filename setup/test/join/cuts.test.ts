// A run that is killed at any of its calls, before the call or after it did its work, and the same command again: one
// computer in the hub, one folder and one background program, and nothing of the person's is touched.
import { describe, expect, it } from "vitest";
import { HOME } from "../helpers/world.ts";
import { type Cut, JoinWorld } from "./world.ts";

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
  expect(w.hub1.yeses, what).toBe(1);
  expect(w.config(), what).toMatchObject({ deviceId: live[0]?.id, deviceName: live[0]?.name, spaces: [{ path: folder }] });
  expect(w.config().spaces, what).toHaveLength(1);
  expect(w.folders(), what).toEqual(files ? [DEV, folder] : [folder]);
  expect(w.loaded.size, what).toBe(1);
  expect(w.cf.live.size, what).toBe(0);
  expect(w.prompt.asked, what).toEqual([]);
  expect(mine(w), what).toEqual(files ? [[`${DEV}/old.txt`, "old work"]] : []);
  if (w.env.LUNAFOLD_SESSIONS === undefined) expect(w.npmRuns, what).toEqual([]);
  w.noSecrets();
}

describe.each<[string, string | undefined, boolean]>([
  ["by name", "my-workspace", true],
  ["alone", undefined, true],
  ["alone, without sessions of our own", undefined, false],
])("killed at every call, %s", (_, word, sessions) => {
  const argv = word === undefined ? [] : [word];
  it.each([false, true])("then run again; ~/dev has files: %s", async (files) => {
    const straight = await world(files, sessions);
    expect(await straight.join(argv)).toBe(0);
    whole(straight, files, "straight");
    const calls = straight.outs;
    expect(calls.length).toBeGreaterThan(40);
    for (let at = 1; at <= calls.length; at++) {
      for (const after of [false, true]) {
        const w = await world(files, sessions);
        const cut: Cut = { at, after };
        const what = `${at}/${calls.length} ${after ? "after" : "before"} ${calls[at - 1]}`;
        expect(await w.join(argv, { cut }), what).toBeNull();
        expect(await w.join(argv), `${what}\n${w.text}`).toBe(0);
        // The program keeps its keys, so no moment makes a second device, and nobody says yes twice.
        whole(w, files, what);
        expect(w.hub1.computers, what).toHaveLength(2);
      }
    }
  }, 120_000);
});
