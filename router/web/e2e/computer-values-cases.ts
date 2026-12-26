import type { Page } from "@playwright/test";
import type { OwnerCopy } from "../../../contracts/ts/src/values.ts";
import { newSealKey, open, seal } from "../src/lib/seal.ts";
import { expect, openSignedIn, unlockOf, type Authenticator, type MockClient } from "./fixtures.ts";
import { card as joinCard, type as typeNumber } from "./join-computer-cases.ts";
import { noSidewaysScroll, readable } from "./look.ts";
import { COMPUTER } from "./machines-cases.ts";
import { SECOND_COMPUTER as AIR } from "./mock/home.ts";
import { NS } from "./mock/ids.ts";
import type { GivenValues } from "./mock/values.ts";

// The values on the owner's computers and his own key (contracts/values.md §10, §11), in cases that hold at every size:
// computer-values.spec.ts runs them at 390x844 in both phone browsers, computer-values.laptop.spec.ts at 1440x900.

export const KEY = `B${"C".repeat(86)}`;
const HOUR = 3_600_000;
type Computer = NonNullable<GivenValues["computers"]>[number];
type Wait = Computer["waits"][number];

export const values = (page: Page) => page.getByRole("region", { name: "Values", exact: true });
const lines = (page: Page) => values(page).getByRole("paragraph");
const wait = (why: Wait["why"], projects: number, by = COMPUTER): Wait => ({ why, by, projects });
const bringThem = (page: Page) => values(page).getByRole("button", { name: /^Bring them/ });

/** What the hub says of the values on "MacBook Air", the owner's second computer. */
export const say = (mock: MockClient, over: Partial<Computer> = {}, more: GivenValues = {}) =>
  mock.values({ computers: [{ deviceId: AIR, sealKey: KEY, yes: true, projects: 12, here: 9, waits: [], ...over }], ...more });

/** Its page; the scene has two computers and two servers. */
export async function openAir(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, `/#/machines/${AIR}`);
  await expect(page.getByRole("button", { name: "Rename" })).toBeVisible();
}
const again = (page: Page) => page.reload();
const nameOf = async (page: Page, id: string): Promise<string> => {
  const { devices } = (await (await page.request.get("/v1/status")).json()) as { devices: Array<{ deviceId: string; name: string }> };
  return devices.find((d) => d.deviceId === id)!.name;
};

/** Every line of values.md §10.6, for one and for several, readable in both looks. */
export async function everyLine(page: Page, mock: MockClient): Promise<void> {
  await mock.home();
  await say(mock, { here: 12 });
  await openAir(page, mock);
  const old = await nameOf(page, COMPUTER);
  const unlock = await unlockOf(page);
  const cases: Array<[Partial<Computer>, Array<string | RegExp>]> = [
    [{ here: 12 }, ["12 of 12 projects have their values"]],
    [{ projects: 1, here: 1 }, ["1 of 1 project has its values"]],
    [{ waits: [wait("coming", 3)] }, ["9 of 12 projects have their values. 3 are on the way."]],
    [{ here: 11, waits: [wait("coming", 1)] }, ["11 of 12 projects have their values. 1 is on the way."]],
    [{ waits: [wait("off", 3)] }, ["9 of 12 projects have their values", `3 wait for ${old} to be on`]],
    [{ here: 11, waits: [wait("off", 1)] }, ["11 of 12 projects have their values", `1 waits for ${old} to be on`]],
    [{ waits: [wait("old", 2), wait("gone", 1, "dev_01m2h6rpe8nq3q1hhw4qwhkrzz")] }, ["9 of 12 projects have their values", `2 wait for ${old} to update`, "Only a computer that is gone had the values of 1 project."]],
    [{ yes: false, here: 0, projects: 3, waits: [wait("coming", 3)] }, ["3 projects have values on your other computers."]],
    [{ refusedBy: [COMPUTER], here: 11, waits: [wait("coming", 1)] }, ["11 of 12 projects have their values", "1 project has values on your other computers."]],
    [{ sealKey: null, yes: false, here: 0, waits: [wait("coming", 12)] }, ["12 wait for MacBook Air to update"]],
    [{ apart: "managed", waits: [wait("coming", 3)] }, ["Managed by a company, so values stay away. To bring them, run there:"]],
    [{ apart: "shared", waits: [wait("off", 3)] }, ["Another person has admin rights here, so values stay away. To bring them, run there:"]],
    [{ apart: "managed", here: 11, waits: [wait("later", 1)] }, ["11 of 12 projects have their values", `1 has a newer value on ${old}`]],
    [{ waits: [wait("later", 2), wait("left", 1)] }, ["9 of 12 projects have their values", `2 have newer values on ${old}`, `1 has a file that stays on ${old}`]],
    [{ openable: 3, waits: [wait("off", 3)] }, ["9 of 12 projects have their values", `3 wait for ${old} to be on`, `3 can come with ${unlock}`]],
    [{ heldUntil: Date.now() + HOUR, waits: [wait("coming", 3)] }, [/^Values come at .*\d\. This place is new to your computers\.$|^Values come at .*[AP]M\. This place is new to your computers\.$/, "To bring them now, run on another of your computers:"]],
  ];
  for (const [over, said] of cases) {
    await say(mock, over);
    await again(page);
    await expect(lines(page), JSON.stringify(over)).toHaveText(said);
    for (const scheme of ["dark", "light"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await readable(page, values(page), `${scheme} ${said.join(" ")}`);
    }
    await noSidewaysScroll(page);
  }
  // The commands: a name that a shell would read in parts is no word to type, so the computer's id stands there.
  await expect(values(page).getByRole("group", { name: "Command" })).toHaveText(`lunafold values allow ${AIR}`);
  await say(mock, { apart: "managed", waits: [wait("coming", 3)] });
  await again(page);
  await expect(values(page).getByRole("group", { name: "Command" })).toHaveText("lunafold values bring");
}

/** What is on its way comes by itself: the page looks again. */
export async function comesByItself(page: Page, mock: MockClient): Promise<void> {
  await mock.home();
  await say(mock, { waits: [wait("coming", 3)] });
  await openAir(page, mock);
  await expect(lines(page)).toHaveText(["9 of 12 projects have their values. 3 are on the way."]);
  await say(mock, { here: 12 });
  await expect(lines(page)).toHaveText(["12 of 12 projects have their values"]);
}

/** Whoever has one computer sees no new word, whatever the hub says; nor does the page of a hub from before. */
export async function nothingForOneComputer(page: Page, mock: MockClient): Promise<void> {
  await mock.home();
  await mock.values({});
  await openAir(page, mock);
  await expect(values(page)).toHaveCount(0);
  await mock.home("setup");
  await mock.values({ computers: [{ deviceId: COMPUTER, sealKey: KEY, projects: 3, here: 2, waits: [wait("gone", 1)] }] });
  await page.goto(`/#/machines/${COMPUTER}`);
  await again(page);
  await expect(page.getByRole("button", { name: "Rename" })).toBeVisible();
  await expect(values(page)).toHaveCount(0);
}

/** A computer without a yes: one tap and one prompt, for every project and this computer alone. */
export async function oneTapBrings(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await mock.home();
  await say(mock, { yes: false, waits: [wait("coming", 3)] });
  await openAir(page, mock);
  const before = (await authenticator.calls()).get;
  await bringThem(page).click();
  await expect(lines(page)).toHaveText(["9 of 12 projects have their values. 3 are on the way."]);
  expect((await authenticator.calls()).get).toBe(before + 1);
  const bodies = (await mock.log()).filter((r) => r.path === "/v1/values/yes/options").map((r) => r.body);
  expect(bodies[0]).toEqual({ project: null, deviceId: AIR });
}

/** The hour: Stop asks what it does and takes the yes back, Remove, right under it, is the page's own question. */
export async function theHour(page: Page, mock: MockClient): Promise<void> {
  await mock.home();
  await say(mock, { heldUntil: Date.now() + HOUR, waits: [wait("coming", 3)] });
  await openAir(page, mock);
  await page.getByRole("button", { name: "Remove this computer" }).click();
  const remove = page.getByRole("alertdialog", { name: "Remove MacBook Air?" });
  await expect(remove).toContainText("It is signed out at once.");
  await remove.getByRole("button", { name: "Cancel" }).click();
  await expect(remove).toHaveCount(0);
  await values(page).getByRole("button", { name: "Stop", exact: true }).click();
  const stop = page.getByRole("alertdialog", { name: "Stop the values for MacBook Air?" });
  await expect(stop).toContainText("MacBook Air stays in, and gets no values from your other computers.");
  await stop.getByRole("button", { name: "Stop", exact: true }).click();
  await expect(stop).toHaveCount(0);
  await expect(lines(page)).toHaveText(["9 of 12 projects have their values", "3 projects have values on your other computers."]);
  // When the hour is over the page looks again by itself.
  await say(mock, { heldUntil: Date.now() + 4000, waits: [wait("off", 3)] });
  await again(page);
  await expect(lines(page).first()).toHaveText(/^Values come at/);
  await say(mock, { here: 12 });
  await expect(lines(page)).toHaveText(["12 of 12 projects have their values"]);
}

// -- the owner's key ------------------------------------------------------------------------------------------

/** Before the page opens: keeps what `prf` gave where the test can read it, and gives something else while `other` is set. */
async function watchPrf(page: Page): Promise<{ gave(): Promise<string[]>; other(on: boolean): Promise<void> }> {
  await page.addInitScript(() => {
    const w = window as unknown as { __prf: string[] };
    w.__prf = JSON.parse(sessionStorage.getItem("__prf") ?? "[]") as string[];
    const container = navigator.credentials;
    const get = container.get.bind(container);
    container.get = async (options) => {
      const got = (await get(options)) as PublicKeyCredential;
      const first = (got.getClientExtensionResults() as { prf?: { results?: { first?: ArrayBuffer } } }).prf?.results?.first;
      if (!first) return got;
      const bytes = new Uint8Array(first);
      if (sessionStorage.getItem("__other")) bytes[0]! ^= 1;
      w.__prf.push(btoa(String.fromCharCode(...bytes)));
      sessionStorage.setItem("__prf", JSON.stringify(w.__prf));
      const results = { prf: { results: { first } } };
      return new Proxy(got, { get: (t, k) => (k === "getClientExtensionResults" ? () => results : typeof (t as never)[k] === "function" ? ((t as never)[k] as () => unknown).bind(t) : (t as never)[k]) });
    };
  });
  return {
    gave: () => page.evaluate(() => (window as unknown as { __prf: string[] }).__prf),
    other: (on) => page.evaluate((is) => (is ? sessionStorage.setItem("__other", "1") : sessionStorage.removeItem("__other")), on),
  };
}

/** A passkey that was made with `prf`, as Chromium's authenticator wants it: one that is put there from outside has none. */
async function prfPasskey(page: Page, mock: MockClient): Promise<void> {
  await page.goto("/__mock/blank");
  const id = await page.evaluate(async () => {
    const random = (n: number) => crypto.getRandomValues(new Uint8Array(n));
    const made = await navigator.credentials.create({
      publicKey: {
        rp: { name: "Lunafold", id: location.hostname },
        user: { id: random(16), name: "owner", displayName: "owner" },
        challenge: random(32),
        pubKeyCredParams: [{ alg: -7, type: "public-key" }],
        authenticatorSelection: { residentKey: "required", userVerification: "required" },
        extensions: { prf: {} },
      } as PublicKeyCredentialCreationOptions,
    });
    return made!.id;
  });
  await mock.passkey(id);
}

/** Lets a computer in with one tap; the prompt is the only one. */
async function letIn(page: Page, mock: MockClient, authenticator: Authenticator, name: string, sealKey: string): Promise<string> {
  const id = await mock.join({ name, sealKey });
  await expect(joinCard(page, name)).toContainText("Type the number it shows. It also gets the values of your projects.");
  const before = (await authenticator.calls()).get;
  await typeNumber(page, "482", name);
  await page.getByRole("button", { name: /^Let it in with / }).click();
  await expect(joinCard(page, name)).toContainText("is checking the number.");
  expect((await authenticator.calls()).get).toBe(before + 1);
  return id;
}

const FILES = [
  { spaceId: NS, root: "docs", name: ".env", text: "DATABASE_URL=postgres://sample-one\n" },
  { spaceId: NS, root: "lunafold", name: "api/.env.local", text: "STRIPE_KEY=sample-two\n" },
];
/** The owner's copies as his computers seal them: for the key that the hub lists, bound to the passkey's id. */
async function ownerCopies(page: Page, mock: MockClient, files: typeof FILES): Promise<OwnerCopy[]> {
  const [key] = (await mock.valuesSaid()).keys;
  const { deploymentId } = (await (await page.request.get("/v1/status")).json()) as { deploymentId: string };
  return Promise.all(
    files.map(async ({ text, ...f }, i) => ({ ...f, version: 5 + i, next: 1, replaces: 0, sealed: await seal(key!.sealKey, { kind: "env", deploymentId, to: key!.passkeyId, ...f, version: 5 + i }, new TextEncoder().encode(text)) })),
  );
}
/** More files than one answer of the hub has. */
const MANY = Array.from({ length: 11 }, (_, i) => ({ ...FILES[i % 2]!, root: `many-${i}`, text: `NAME_${i}=sample-value-${i}\n` }));

/**
 * The first join makes the owner's key with its one prompt. At the next one no other computer is on: the same one prompt
 * lets it in and brings every value, sealed for its key alone.
 */
export async function oneTouchForTheWholeJoin(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  const prf = await watchPrf(page);
  const said: string[] = [];
  page.on("console", (m) => said.push(m.text()));
  await mock.home();
  await prfPasskey(page, mock);
  await mock.values({ ownerKeys: true, computers: [], joins: { projects: 2, here: 2 } });
  await openSignedIn(page, mock, "/#/settings");
  const first = await letIn(page, mock, authenticator, "MacBook-Neo", KEY);
  await mock.joinStep("check", first);
  await mock.joinStep("hello", first);
  const { keys } = await mock.valuesSaid();
  expect(keys).toHaveLength(1);

  const copies = await ownerCopies(page, mock, MANY);
  await mock.values({ computers: [], copies, joins: { projects: 11, here: 0, openable: 11, waits: [wait("off", 11)] } });
  const pair = await newSealKey();
  const second = await letIn(page, mock, authenticator, "MacBook-Two", pair.sealKey);
  const { deviceId } = await mock.joinStep("check", second);
  await mock.joinStep("hello", second);
  await expect.poll(async () => (await mock.valuesSaid()).sent.length).toBe(MANY.length);
  const { deploymentId } = (await (await page.request.get("/v1/status")).json()) as { deploymentId: string };
  for (const c of (await mock.valuesSaid()).sent) {
    expect(c.deviceId).toBe(deviceId);
    const opened = await open(pair.keys, { kind: "env", deploymentId, to: deviceId!, spaceId: c.spaceId, root: c.root, name: c.name, version: c.version }, c.sealed);
    expect(new TextDecoder().decode(opened)).toBe(MANY.find((f) => f.root === c.root)!.text);
  }
  // What the passkey gave, and what was in the files, was in no request, storage, address or log.
  const gave = await prf.gave();
  expect(gave).toHaveLength(2);
  expect(gave[0]).toBe(gave[1]);
  const kept = await page.evaluate(() => JSON.stringify([location.href, { ...localStorage }]));
  const all = [JSON.stringify(await mock.log()), kept, said.join("\n")].join("\n");
  for (const secret of [gave[0]!, Buffer.from(gave[0]!, "base64").toString("base64url"), Buffer.from(gave[0]!, "base64").toString("hex"), "sample-value"]) expect(all).not.toContain(secret);
}

/** A passkey without `prf`: the yes counts, the page says nothing, and it does not offer a key again. */
export async function withoutPrf(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await mock.home();
  await mock.values({ ownerKeys: true, computers: [], joins: { projects: 2, here: 0, waits: [wait("off", 2)] } });
  await openSignedIn(page, mock, "/#/settings");
  for (const [name, asks] of [["MacBook-Neo", 2], ["MacBook-Two", 1]] as const) {
    await mock.clearLog();
    const id = await letIn(page, mock, authenticator, name, KEY);
    expect((await mock.log()).filter((r) => r.path.endsWith("/yes/options"))).toHaveLength(asks);
    expect((await mock.joinStep("check", id)).state).toBe("joined");
    await expect(joinCard(page, name)).toHaveCount(0);
    await mock.joinStep("hello", id);
  }
  expect((await mock.valuesSaid()).keys).toEqual([]);
  await expect(page.locator('[data-slot="toast"]').filter({ hasText: /passkey/i })).toHaveCount(0);
}

/** On the computer's page: a passkey that gives something else here says so and changes nothing, the right one brings them. */
export async function bringsOnThePage(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  const prf = await watchPrf(page);
  await mock.home();
  await prfPasskey(page, mock);
  const { keys, sealKey } = await newSealKey();
  await say(mock, { sealKey, yes: false, waits: [wait("off", 3)] }, { ownerKeys: true });
  await openAir(page, mock);
  await bringThem(page).click();
  await expect.poll(async () => (await mock.valuesSaid()).keys.length).toBe(1);
  await say(mock, { sealKey, openable: 2, here: 10, waits: [wait("off", 2)] }, { copies: await ownerCopies(page, mock, FILES) });
  await again(page);
  await prf.other(true);
  const before = (await authenticator.calls()).get;
  await bringThem(page).click();
  await expect(values(page).getByRole("alert")).toHaveText(`This passkey can't open them here. They come when ${await nameOf(page, COMPUTER)} is on.`);
  expect((await mock.valuesSaid()).sent).toEqual([]);
  await prf.other(false);
  await expect(bringThem(page)).toBeEnabled();
  await bringThem(page).click();
  await expect(lines(page)).toHaveText(["12 of 12 projects have their values"]);
  expect((await authenticator.calls()).get).toBe(before + 2);
  const { sent } = await mock.valuesSaid();
  const { deploymentId } = (await (await page.request.get("/v1/status")).json()) as { deploymentId: string };
  const texts = await Promise.all(sent.map(async (c) => new TextDecoder().decode(await open(keys, { kind: "env", deploymentId, to: AIR, spaceId: c.spaceId, root: c.root, name: c.name, version: c.version }, c.sealed))));
  expect(texts).toEqual(FILES.map((f) => f.text));
}

/** As a hub is today: a passkey with `prf` is asked nothing more, and the code for it is never downloaded. */
export async function switchedOff(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  const prf = await watchPrf(page);
  const loaded: string[] = [];
  page.on("request", (r) => loaded.push(r.url()));
  await mock.home();
  await prfPasskey(page, mock);
  await mock.values({ computers: [], joins: { projects: 2, here: 2 } });
  await openSignedIn(page, mock, "/#/settings");
  await letIn(page, mock, authenticator, "MacBook-Neo", KEY);
  expect(await prf.gave()).toEqual([]);
  expect(JSON.stringify(await mock.log())).not.toContain("ownerKey");
  expect(loaded.some((u) => u.includes("passkeys"))).toBe(true);
  expect(loaded.filter((u) => /keyAsk|bringValues/.test(u))).toEqual([]);
}

// -- the owner's trial ----------------------------------------------------------------------------------------

const trial = (page: Page) => page.locator('[data-slot="passkey-check"]');
export async function tryPasskey(page: Page, mock: MockClient, authenticator: Authenticator, can: boolean): Promise<void> {
  if (can) await prfPasskey(page, mock);
  await openSignedIn(page, mock, "/#/passkey-check");
  await expect(trial(page)).toContainText(`One tap, then ${await unlockOf(page)} twice.`);
  await mock.clearLog();
  const status = trial(page).getByRole("status");
  const mark = trial(page).locator('[data-slot="passkey-mark"]');
  const before = (await authenticator.calls()).get;
  const check = trial(page).getByRole("button", { name: "Check this passkey" });
  await check.click();
  await expect(status).toContainText(can ? "This passkey can bring your values back" : "It cannot");
  await expect(status.getByRole("listitem")).toHaveText(["It gives a key", "It gives the same key twice", "That key opens a sample"].map((t) => `${t}: ${can ? "yes" : "no"}`));
  expect((await authenticator.calls()).get).toBe(before + (can ? 2 : 1));
  if (can) {
    await expect(mark).toHaveText(/^[0-9a-f]{8}$/);
    const first = await mark.textContent();
    await check.click();
    await expect(mark).toHaveText(first!);
  } else await expect(mark).toHaveCount(0);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(page, trial(page), `${scheme} trial`);
  }
  await noSidewaysScroll(page);
  expect((await mock.log()).filter((r) => r.method !== "GET")).toEqual([]);
  // Nothing leads there.
  await page.goto("/#/settings");
  await expect(page.locator('a[href*="passkey-check"]')).toHaveCount(0);
}
