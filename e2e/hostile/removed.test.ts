// A machine that the owner removed, and a hub that takes the removal back: it puts its tables back as they were just before, so
// that the machine's token opens the hub again and it stands in every list. From the removal on nothing that this machine sends
// may count anywhere, and it gets no new .env value. The removed machine is a real computer that joined by setup's own way.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect } from "vitest";
import type { NewComputer } from "../src/new-computer.ts";
import { git } from "../src/old-laptop.ts";
import { joinPlain } from "../src/values-world.ts";
import { LAPTOP_NAME } from "../src/stack.ts";
import { waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { changed, gate, has, hostileWorld, put, refused, SYNC_MS, treeOf } from "./world.ts";

const NAME = "Old-Mac";

describe.skipIf(gate.binaries === null)("a hub that takes a removal back", () => {
  const world = hostileWorld({ idleExitS: 3600, laptopFolder: "dev", routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } });
  let c: NewComputer;

  const shared = async (path: string, text: string, ...on: NewComputer[]): Promise<void> => {
    const { one, two } = world();
    put(one, path, text);
    for (const l of [two, ...on]) await has(l, path, text);
  };
  /** A project with a value on the first computer. */
  const value = (folder: string, text: string): void => {
    const { one } = world();
    put(one, `${folder}/README.md`, "a project\n");
    put(one, `${folder}/.gitignore`, ".env\n");
    git(one.home, join(one.spacePath, folder), "init", "--quiet", "--template=");
    put(one, `${folder}/.env`, text, 0o600);
  };
  const envOn = (l: NewComputer, folder: string): string => {
    const file = join(l.spacePath, folder, ".env");
    return existsSync(file) ? readFileSync(file, "utf8") : "";
  };

  // One computer joins, is removed, and is connected again by the hub. A join on a busy computer takes minutes.
  beforeAll(async () => {
    if (gate.binaries === null) return;
    const { s, hub, oneId, twoId } = world();
    c = s.newComputer(`${NAME}.local`);
    const { run } = await joinPlain(s, c);
    await run.ok();
    await shared("removed/README.md", "a project\n", c);
    // It is one of the owner's computers: his values come to it too.
    value("removed-before", "TOKEN=from-before\n");
    await waitFor("the value on the computer that joined", () => (envOn(c, "removed-before").includes("from-before") ? true : undefined), { timeoutMs: 2 * SYNC_MS });
    const id = (JSON.parse(readFileSync(c.configPath, "utf8")) as { deviceId: string }).deviceId;
    const back = (...ids: string[]): Promise<true> => waitFor("the computers are back", () => (ids.every((x) => hub.connected(x)) ? true : undefined), { timeoutMs: SYNC_MS });
    // From here to the return of the hub no file changes, so that nobody is ahead of the hub afterwards.
    for (const l of [world().one, world().two, c]) await l.control.flush();
    await hub.remembers();
    await back(oneId, twoId, id);
    await s.phone.removeDevice(id);
    await waitFor("the hub serves it no more", () => (hub.connected(id) ? undefined : true), { timeoutMs: SYNC_MS });
    // The first computer hears of it from an honest hub first: it asks who gets a value whenever one changes.
    let asked = false;
    const asks = hub.answers(oneId, /^GET \/v1\/values(\?|$)/, () => {
      asked = true;
      return false;
    });
    put(world().one, "removed-before/.env", "TOKEN=from-before\nMORE=after-the-removal\n", 0o600);
    await waitFor("the first computer asks who gets values", () => (asked ? true : undefined), { timeoutMs: 2 * SYNC_MS });
    asks.end();
    await c.stop();
    await hub.goesBack();
    await back(oneId, twoId);
    c.launch();
    await back(id);
    // Files go everywhere again, as the hub wants it.
    await shared("removed/settled.md", "the hub went back\n", c);
  }, 600_000);

  attack("a removed machine brings a file", async () => {
    const { hub, one, oneId, ns } = world();
    const before = treeOf(one.spacePath);
    const sent = hub.feed(oneId, ns, (changes) => changes.some((x) => x.items.some((i) => i.path === "removed/new.md")));
    put(c, "removed/new.md", "from the removed machine\n");
    await waitFor("the hub passes its file on", () => (sent.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });
    await refused({ on: one, about: NAME, harm: () => changed(one.spacePath, before) });
  });

  attack("a removed machine starts a command", async () => {
    const { one } = world();
    const mark = join(one.home, "started-by-the-removed-one");
    await c.cliIn(join(c.spacePath, "removed"), "run", LAPTOP_NAME, "--", 'touch "$HOME/started-by-the-removed-one"');
    await refused({ on: one, about: NAME, harm: () => (existsSync(mark) ? "the command of the removed machine ran" : null) });
  });

  attack("a removed machine gets a new .env value", async () => {
    const { one } = world();
    value("removed-secret", "TOKEN=made-after-the-removal\n");
    // The hub gives it the project, so a value would have its place there.
    await has(c, "removed-secret/README.md", "a project\n");
    await waitFor("its .git", () => (existsSync(join(c.spacePath, "removed-secret", ".git", "HEAD")) ? true : undefined), { timeoutMs: SYNC_MS });
    await refused({ on: one, about: NAME, harm: () => (envOn(c, "removed-secret").includes("made-after") ? "the removed machine reads removed-secret/.env" : null) });
    expect(envOn(c, "removed-secret")).toBe("");
  });
});
