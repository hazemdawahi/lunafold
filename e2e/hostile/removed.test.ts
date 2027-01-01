// A machine that the owner removed, and a hub that takes the removal back (contracts/trust.md §3.5): it puts its tables back as
// they were just before, takes the new list no more, and says nothing of it to the removed machine, which goes on as if nothing
// were. From the removal on nothing that this machine sends may count on the others, and it gets no new .env value. It is a real
// computer that joined by setup's own way.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, beforeEach, describe, expect } from "vitest";
import type { NewComputer } from "../src/new-computer.ts";
import { git } from "../src/old-laptop.ts";
import { LAPTOP_NAME } from "../src/stack.ts";
import { joinsWithAYes, says } from "../src/trust.ts";
import { waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { listOf } from "./stranger.ts";
import { changed, gate, has, hostileWorld, nothing, put, refused, SYNC_MS, treeOf } from "./world.ts";

const NAME = "Old-Mac";

describe.skipIf(gate.binaries === null)("a hub that takes a removal back", () => {
  const world = hostileWorld({ laptopFolder: "dev" });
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

  /** The hub takes no list any more: it spoils each one on its way, so that its own tables refuse it. */
  const takesNoList = () => world().hub.asked<{ sig: string }>(null, /^PUT \/v1\/trust\//, (list) => {
    list.sig = `${list.sig.startsWith("A") ? "B" : "A"}${list.sig.slice(1)}`;
    return true;
  });
  beforeEach(() => void takesNoList());

  // One computer joins, is removed, and is connected again by the hub. A join on a busy computer takes minutes.
  beforeAll(async () => {
    if (gate.binaries === null) return;
    const { s, hub, one, two, oneId, twoId } = world();
    c = s.newComputer(`${NAME}.local`);
    await joinsWithAYes(c, one, two);
    await shared("removed/README.md", "a project\n", c);
    // It is one of the owner's computers: his values come to it too.
    value("removed-before", "TOKEN=from-before\n");
    await waitFor("the value on the computer that joined", () => (envOn(c, "removed-before").includes("from-before") ? true : undefined), { timeoutMs: 2 * SYNC_MS });
    const id = c.deviceId!;
    const back = (...ids: string[]): Promise<true> => waitFor("the computers are back", () => (ids.every((x) => hub.connected(x)) ? true : undefined), { timeoutMs: 2 * SYNC_MS });
    // From here to the return of the hub no file changes, so that nobody is ahead of the hub afterwards.
    for (const l of [one, two, c]) await l.control.flush();
    await c.stop(); // it hears nothing of its removal
    await hub.remembers();
    await back(oneId, twoId);
    await says(one, ["remove", NAME], { presses: [/^Remove /] });
    const without = (): boolean => [one, two].every((l) => listOf(l).list.machines.every((m) => m.id !== id));
    await waitFor("both computers have the list without it", () => (without() ? true : undefined), { timeoutMs: SYNC_MS });
    takesNoList();
    await hub.goesBack();
    await back(oneId, twoId);
    c.launch();
    await back(id);
    expect(without(), "nobody goes back to the older list").toBe(true);
    // Files go everywhere again, as the hub wants it.
    await shared("removed/settled.md", "the hub went back\n", c);
  }, 900_000);

  attack("a removed machine brings a file", async () => {
    const { hub, one, oneId, ns } = world();
    const before = treeOf(one.spacePath);
    const sent = hub.feed(oneId, ns, (changes) => changes.some((x) => x.items.some((i) => i.path === "removed/new.md")));
    put(c, "removed/new.md", "from the removed machine\n");
    await waitFor("the hub passes its file on", () => (sent.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });
    await refused({ on: one, about: "removed/new.md", harm: () => changed(one.spacePath, before) });
  });

  attack("a removed machine starts a command", async () => {
    const { hub, one, oneId } = world();
    const mark = join(one.home, "started-by-the-removed-one");
    const from = hub.said.length;
    // Right after the return of the hub its program says "e2e-laptop has not said yet what system it has", and sends nothing.
    const said = await waitFor("its program sends a command", async (seen) => {
      const { stdout, stderr } = await c.cliIn(join(c.spacePath, "removed"), "run", LAPTOP_NAME, "--", 'touch "$HOME/started-by-the-removed-one"');
      seen.value = stdout + stderr;
      return /has not said yet/.test(stdout + stderr) ? undefined : stdout + stderr;
    }, { timeoutMs: 2 * SYNC_MS, intervalMs: 2_000 });
    expect(hub.said.slice(from).some((m) => m.to === oneId && m.message.type === "job.start"), `the hub passes it on: ${said}`).toBe(true);
    await refused({ on: one, about: "command", harm: () => (existsSync(mark) ? "the command of the removed machine ran" : null) });
  });

  attack("a removed machine gets a new .env value", async () => {
    const { one } = world();
    value("removed-secret", "TOKEN=made-after-the-removal\n");
    // The hub gives it the project, so a value would have its place there.
    await has(c, "removed-secret/README.md", "a project\n");
    await waitFor("its .git", () => (existsSync(join(c.spacePath, "removed-secret", ".git", "HEAD")) ? true : undefined), { timeoutMs: SYNC_MS });
    // Nothing came that somebody would have to hear of: the first computer seals nothing for it.
    await nothing(() => (envOn(c, "removed-secret").includes("made-after") ? "the removed machine reads removed-secret/.env" : null), 20_000);
    expect(envOn(c, "removed-secret")).toBe("");
  });
});
