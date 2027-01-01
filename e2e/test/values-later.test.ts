// Values that only the computer that is gone had (contracts/values.md §12.3, §12.6), with the real programs, setup's own join and a real hub.
// The later edit was on it: its owner types `lunafold yes --code` on the one that he has, and works on. That value lies beside his file
// from then on, and the recovery code brings both. And it was his only one: he takes it out as lost, and its values come.
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { Laptop } from "../src/instances.ts";
import { git } from "../src/old-laptop.ts";
import { harnessEnv } from "../src/paths.ts";
import { LAPTOP_NAME, SPACE_NAME, startStack } from "../src/stack.ts";
import { asks, joinsAsTold, joinsWithTheCode } from "../src/trust.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
if (gate.binaries === null) it.skip(`waits for: ${gate.missing.join("; ")}`, () => {});

const SYNC_MS = 120_000;
/** Longer than two edits that count as one. */
const ANOTHER_EDIT_MS = DEFAULTS.valuesLookIntervalMs + 5_000;
/** The .env files of the project and what they hold. */
const values = (root: string): Record<string, string> => {
  const shop = join(root, "shop");
  const all = existsSync(shop) ? readdirSync(shop).filter((n) => n.startsWith(".env")) : [];
  return Object.fromEntries(all.map((n) => [n, readFileSync(join(shop, n), "utf8")]));
};
const project = (c: Laptop, env: string): string => {
  const shop = join(c.spacePath, "shop");
  mkdirSync(shop, { recursive: true });
  writeFileSync(join(shop, "README.md"), "shop\n");
  writeFileSync(join(shop, ".gitignore"), ".env*\n");
  git(c.home, shop, "init", "--quiet", "--template=");
  writeFileSync(join(shop, ".env"), env, { mode: 0o600 });
  return shop;
};
const sends = async (c: Laptop): Promise<void> => {
  const sent = await c.cli("values", "send", join(c.spacePath, "shop"));
  expect(sent.code, sent.stderr).toBe(0);
};
const has = (what: string, root: string, wants: (v: Record<string, string>) => boolean) =>
  waitFor(what, (seen) => (wants((seen.value = values(root)) as Record<string, string>) ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 500 });

const plain = { env, binaries: gate.binaries, sessions: "off", list: true, laptopFolder: "dev", laptopRoom: true } as const;

describe.skipIf(gate.binaries === null)("a later value and the recovery code", () => {
  const stack = useStack(() => startStack(plain));

  it("comes beside the file that is there, and the code brings both to the next computer", async () => {
    const s = stack();
    const first = s.laptop!;
    const shop = project(first, "TOKEN=value-first\n");
    const second = s.newComputer("Desk.local");
    await joinsAsTold(second, first);
    await has("the first value on the second computer", second.spacePath, (v) => v[".env"] === "TOKEN=value-first\n");
    await sleep(ANOTHER_EDIT_MS);
    writeFileSync(join(shop, ".env"), "TOKEN=value-later\n", { mode: 0o600 });
    await sends(first);
    await first.stop();

    const said = await asks(second, ["yes", "--code"], { code: s.recoveryCode });
    expect(said.code, said.errors).toBe(0);
    await has("the later value beside the file", second.spacePath, (v) => v[".env"] === "TOKEN=value-first\n" && Object.entries(v).some(([n, text]) => n.startsWith(".env.from-") && text === "TOKEN=value-later\n"));
    writeFileSync(join(second.spacePath, "shop/.env"), "TOKEN=value-first\nPORT=1\n");
    await sends(second);
    await second.stop();

    const last = s.newComputer("New-Mac.local");
    await joinsWithTheCode(last, s.recoveryCode);
    await has("both values on the last computer", last.spacePath, (v) => v[".env"] === "TOKEN=value-first\nPORT=1\n" && Object.values(v).includes("TOKEN=value-later\n"));
  }, 900_000);
});

describe.skipIf(gate.binaries === null)("the values of the only computer, which is lost", () => {
  const stack = useStack(() => startStack(plain));

  it("come to the new one, and with the code to the next one too", async () => {
    const s = stack();
    const lost = s.laptop!;
    project(lost, "TOKEN=value-of-the-owner\n");
    await waitFor("the hub has the project", async (seen) => {
      seen.value = (await lost.control.status()).spaces[0];
      return (await s.phone.tree(s.spaceNs)).has("shop/README.md") ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    await lost.control.flush();
    await sends(lost);
    await lost.stop();

    const fresh = s.newComputer("New-Mac.local");
    fresh.person = { code: s.recoveryCode, presses: [new RegExp(`^Take out ${LAPTOP_NAME}$`), /^It is lost or broken now$/, /^All of these are mine$/] };
    await fresh.join(SPACE_NAME).ok();
    await has("its values on the new one", fresh.spacePath, (v) => v[".env"] === "TOKEN=value-of-the-owner\n");
    await fresh.stop();

    const next = s.newComputer("Next-Mac.local");
    await joinsWithTheCode(next, s.recoveryCode);
    await has("its values on the next one", next.spacePath, (v) => v[".env"] === "TOKEN=value-of-the-owner\n");
  }, 900_000);
});
