import { describe, expect, it } from "vitest";
import { POWER_CLASSES, POWER_PROVIDERS, type HostProvider, type MachinePower, type NoPlan, type PowerClass, type PowerLeft } from "../src/contract.ts";
import { startsAndSends } from "../src/state/powerState.ts";
import { powerCard, type PowerCard } from "../src/state/serverPower.ts";

// The words of a server's Stop and Start (power.md §11, §12, §14), word for word: each state, each class of a result,
// and that no text says more about the bill than POWER_PROVIDERS does.

const NOW = 1_797_431_405_000;
const AWS_BILL = "AWS bills no computing time while it is stopped, only its disks and any fixed address. What you reserved stays billed.";
const HETZNER_BILL = "Hetzner bills this server until you delete it, on or off.";
/** The space before the dot does not break. */
const OFF = "Off\u00a0· 2 h ago";
const NAME32 = "build-box-in-the-cellar-number-2";
const SESSIONS = [{ id: "s1", title: "shop" }, { id: "s2", title: "one two three four five six seven eight nine" }, { id: "s3", title: "Cart totals", asks: true }];

const power = (over: Partial<MachinePower> = {}): MachinePower => ({
  state: "on", since: NOW - 7_200_000, can: { start: false, stop: false, restart: false }, by: [], provider: "aws", key: "none", ...over,
});
const STOP = { start: false, stop: true, restart: false };
const START = { start: true, stop: false, restart: false };
const BOTH = { start: true, stop: true, restart: false };
const LEFT: PowerLeft = { files: 3, bytes: 9, names: ["demo/data/big.bin", "demo/notes.md"], digest: "d1" };
const card = (over: Partial<MachinePower>, online?: boolean): PowerCard =>
  powerCard({ name: "build-box", power: power(over), ...(online === undefined ? {} : { online }) }, SESSIONS, NOW)!;

const stop = { words: "Stop", action: "stop" };
const start = { words: "Start", action: "start" };
const keepOn = { words: "Keep it on", action: "start" };
const allow = { words: "Allow", action: "start_key" };
const drop = { words: "Don't allow", action: "drop_key" };
const MAY = "Start and stop it with your computers off, too?";
const openAws = { words: "Open AWS", href: "https://console.aws.amazon.com/ec2/home" };

const STATES: [name: string, over: Partial<MachinePower>, want: PowerCard][] = [
  ["on", { can: STOP }, { line: "On", button: stop } as PowerCard],
  ["on, a start key on offer", { can: STOP, keyOffer: true }, { line: "On", button: stop, second: allow, note: MAY } as PowerCard],
  ["on, with its start key", { can: STOP, key: "ready" }, { line: "On", button: stop, second: drop, note: "It starts and stops with your computers off, too." } as PowerCard],
  ["on, a start key that is new", { can: STOP, key: "checking" }, { line: "On", button: stop, second: drop, note: "Soon it starts and stops with your computers off, too." } as PowerCard],
  ["on, a dead start key", { can: STOP, key: "failed" }, { line: "On", button: stop, note: "Its start key stopped working. Wake a computer for a new one." } as PowerCard],
  ["on, a dead start key and a computer that can make one", { can: STOP, key: "failed", keyOffer: true }, { line: "On", button: stop, second: allow, note: "Its start key stopped working. Allow a new one?" } as PowerCard],
  ["on, its computer asleep", { asleep: true }, { line: "On", note: "Wake one of your computers to stop it." }],
  ["on, no computer knows it", {}, { line: "On", note: "Run lunafold stop on a computer. It asks you once." }],
  ["on, no connection", { can: START }, { line: "Not connected", button: start } as PowerCard],
  ["stopping, one reply", { state: "stopping", step: "reply", can: STOP, waitsFor: ["s1"] },
    { line: "Waits for the reply in shop", session: "s1", button: { words: "Stop now", action: "stop", body: { now: true } }, second: keepOn } as PowerCard],
  ["stopping, a long title", { state: "stopping", step: "reply", can: STOP, waitsFor: ["s2"] },
    { line: "Waits for the reply in one two three four five six seven...", session: "s2", button: { words: "Stop now", action: "stop", body: { now: true } }, second: keepOn } as PowerCard],
  ["stopping, a session this page does not know", { state: "stopping", step: "reply", can: STOP, waitsFor: ["s9"] },
    { line: "Waits for 1 reply", button: { words: "Stop now", action: "stop", body: { now: true } }, second: keepOn } as PowerCard],
  ["stopping, two replies", { state: "stopping", step: "reply", can: STOP, waitsFor: ["s1", "s2"] },
    { line: "Waits for 2 replies", button: { words: "Stop now", action: "stop", body: { now: true } }, second: keepOn } as PowerCard],
  ["stopping, no reply runs", { state: "stopping", step: "reply", can: STOP }, { line: "Stopping", button: keepOn } as PowerCard],
  ["stopping, a reply that asks him", { state: "stopping", step: "reply", can: STOP, waitsFor: ["s3"] },
    { line: "Cart totals needs you first", session: "s3", button: { words: "Stop now", action: "stop", body: { now: true } }, second: keepOn } as PowerCard],
  ["stopping, two replies, and one asks him", { state: "stopping", step: "reply", can: STOP, waitsFor: ["s1", "s3"] },
    { line: "Cart totals needs you first", session: "s3", button: { words: "Stop now", action: "stop", body: { now: true } }, second: keepOn } as PowerCard],
  ["restarting, one reply", { state: "stopping", step: "reply", restarting: true, waitsFor: ["s1"] },
    { line: "Waits for the reply in shop", session: "s1", button: keepOn } as PowerCard],
  ["restarting, no reply runs", { state: "stopping", step: "reply", restarting: true }, { line: "Restarting", button: keepOn } as PowerCard],
  ["saving", { state: "stopping", step: "saving", left: { files: 214, bytes: 1 } }, { line: "Saving, 214 files left", button: keepOn } as PowerCard],
  ["saving the last one", { state: "stopping", step: "saving", left: { files: 1, bytes: 1 } }, { line: "Saving, 1 file left", button: keepOn } as PowerCard],
  ["saving, nothing counted", { state: "stopping", step: "saving" }, { line: "Saving everything", button: keepOn } as PowerCard],
  ["going off", { state: "stopping", step: "going_off", can: { start: true, stop: true, restart: false } }, { line: "Going off" }],
  ["going off, and who could do it sleeps", { state: "stopping", step: "going_off", asleep: true }, { line: "Going off", note: "Wake one of your computers to stop it." }],
  ["going off by a computer that sleeps since", { state: "stopping", step: "going_off", asleep: true, by: ["computer"] }, { line: "Going off" }],
  ["going off, a start waits", { state: "stopping", step: "going_off", next: "start" }, { line: "Going off, then it starts again", button: { words: "Leave it off", action: "stop" } }],
  ["going off for a restart", { state: "stopping", step: "going_off", restarting: true }, { line: "Restarting" }],
  ["going off for a restart, a stop waits", { state: "stopping", step: "going_off", restarting: true, next: "stop" }, { line: "Going off" }],
  ["off", { state: "off", can: START }, { line: OFF, button: start, note: AWS_BILL } as PowerCard],
  ["off at Hetzner", { state: "off", can: START, provider: "hetzner" }, { line: OFF, button: start, note: HETZNER_BILL } as PowerCard],
  ["off at home", { state: "off", can: START, provider: "home" }, { line: OFF, button: start } as PowerCard],
  ["off, files wait on it", { state: "off", can: START, provider: "home", left: { files: 3, bytes: 9 } },
    { line: OFF, button: start, note: "3 files wait on it for its next start." } as PowerCard],
  ["off, one file with a name waits on it", { state: "off", can: START, provider: "home", left: { files: 1, bytes: 9, names: ["demo/checkpoints/final.pt"] } },
    { line: OFF, button: start, note: "demo/checkpoints/final.pt waits on it for its next start." } as PowerCard],
  ["off, one file waits on it", { state: "off", can: START, provider: "home", left: { files: 1, bytes: 9 } },
    { line: OFF, button: start, note: "1 file waits on it for its next start." } as PowerCard],
  ["off, a whole folder waits on it", { state: "off", can: START, provider: "home", left: { files: 2, bytes: 9, names: ["demo/", "shop/a.md"], digest: "d1" } },
    { line: OFF, button: start, note: "Some files wait on it for its next start." } as PowerCard],
  ["off, a start key on offer", { state: "off", can: START, keyOffer: true },
    { line: OFF, button: start, second: allow, note: `${AWS_BILL}\n${MAY}` } as PowerCard],
  ["off, its computer asleep", { state: "off", asleep: true }, { line: OFF, note: `${AWS_BILL}\nWake one of your computers to start it.`, page: openAws }],
  ["off, no computer knows it", { state: "off" }, { line: OFF, note: `${AWS_BILL}\nRun lunafold start on a computer. It asks you once.`, page: openAws }],
  ["off, nothing can start it", { state: "off", noPlan: "ids" }, { line: OFF, note: `${AWS_BILL}\nStart it at AWS.`, page: openAws }],
  ["off, a provider without a page", { state: "off", provider: "other", noPlan: "provider" }, { line: OFF, note: "Start it by hand." }],
  ["starting", { state: "starting" }, { line: "Starting" }],
  ["starting, a stop works", { state: "starting", can: STOP }, { line: "Starting", button: stop } as PowerCard],
  ["starting, a stop waits", { state: "starting", can: STOP, next: "stop" }, { line: "Starting, then it goes off", button: keepOn } as PowerCard],
  ["starting for a restart", { state: "starting", restarting: true }, { line: "Restarting" }],
  ["not started", { state: "not_started", can: START, result: { class: "no_capacity", message: "Insufficient" } },
    { line: "Did not start", button: start, note: "AWS has no room for it now. Try again later.", page: openAws } as PowerCard],
  ["not started, no way left", { state: "not_started", asleep: true, mayRun: true, result: { class: "timeout", message: "" } },
    { line: "Did not start", note: "It did not come online. It may be running.\nWake one of your computers to start it.", page: openAws }],
  ["not started, and it may run", { state: "not_started", can: BOTH, mayRun: true, keyOffer: true, result: { class: "timeout", message: "" } },
    { line: "Did not start", button: start, second: stop, note: "It did not come online. It may be running.", page: openAws } as PowerCard],
  ["not started, it may run, and a stop erases", { state: "not_started", can: { ...BOTH, start: false }, mayRun: true, erases: "yes", result: { class: "unreachable", message: "" } },
    { line: "Did not start", button: stop, note: "No answer. It may be running.", page: openAws, sheet: { title: "Stop build-box?",
      lines: ["Stopping it erases its local disks.", "Synced files are saved first. What does not sync is lost."], yes: { words: "Stop", action: "stop", body: { eraseOK: true } } } } as PowerCard],
  ["not stopped", { state: "not_stopped", can: STOP, result: { class: "timeout", message: "" } },
    { line: "Not stopped, still on", button: stop, note: "It did not go off in time. Try again." } as PowerCard],
  ["not stopped, no connection", { state: "not_stopped", can: START, result: { class: "unreachable", message: "" } },
    { line: "Not stopped, and not connected", button: start, note: "No answer. Check that it has a connection, then try again." } as PowerCard],
  ["not stopped, no connection, and it may run", { state: "not_stopped", can: BOTH, result: { class: "timeout", message: "" } },
    { line: "Not stopped, and not connected", button: stop, second: start, note: "It did not go off in time. Try again." } as PowerCard],
  ["not stopped, its computers sleep", { state: "not_stopped", asleep: true, result: { class: "no_way", message: "" } },
    { line: "Not stopped, still on", note: "Wake one of your computers to stop it.", page: openAws } as PowerCard],
  ["not stopped, a program runs", { state: "not_stopped", can: STOP, programs: [{ name: "train.py", since: 1 }], result: { class: "busy", message: "" } },
    { line: "Not stopped, still on", button: stop, note: "Programs still run on it.",
      sheet: { title: "Stop build-box?", lines: ["This program ends:", "train.py"], yes: { words: "Stop", action: "stop", body: { endPrograms: true } } } } as PowerCard],
  ["not stopped, protected", { state: "not_stopped", can: STOP, result: { class: "protected", message: "" } },
    { line: "Not stopped, still on", button: stop, note: "It is protected at AWS. Take that off there first.", page: openAws } as PowerCard],
];

const CLASS_WORDS: Record<PowerClass, [stop: string, start: string]> = {
  ok: ["It did not go off in time. Try again.", "It did not come online. Try again."],
  already: ["It did not go off in time. Try again.", "It did not come online. Try again."],
  busy: ["Something was still busy with it. Try again.", "Something is still busy with it. Try again in a minute."],
  not_signed_in: ["Sign in to Google Cloud on your computer, then try again.", "Sign in to Google Cloud on your computer, then try again."],
  not_allowed: ["Your sign-in at Google Cloud may not do this. Use another.", "Your sign-in at Google Cloud may not do this. Use another."],
  not_found: ["Google Cloud has no such server any more. Remove it here.", "Google Cloud has no such server any more. Remove it here."],
  not_tagged: ["Its tag is gone. Remove this server, then add it again.", "Its tag is gone. Remove this server, then add it again."],
  no_capacity: ["Google Cloud has no room for it now. Try again later.", "Google Cloud has no room for it now. Try again later."],
  protected: ["It is protected at Google Cloud. Take that off there first.", "It is protected at Google Cloud. Take that off there first."],
  would_erase: ["Stopping it erases its local disks. It needs your yes.", "Stopping it erases its local disks. It needs your yes."],
  too_many_rights: ["The start key could do too much. Allow a new one.", "The start key could do too much. Allow a new one."],
  not_adopted: ["Run lunafold stop on a computer. It asks you once.", "Run lunafold start on a computer. It asks you once."],
  no_tool: ["Your computer needs the gcloud tool. Install it, then try again.", "Your computer needs the gcloud tool. Install it, then try again."],
  no_way: ["No computer was awake. Try again.", "No computer was awake. Try again."],
  unreachable: ["No answer. Check that it has a connection, then try again.", "No answer. Try again."],
  timeout: ["It did not go off in time. Try again.", "It did not come online. Try again."],
  failed: ["Something went wrong. Try again.", "Something went wrong. Try again."],
};

const PROVIDERS: HostProvider[] = ["aws", "gcp", "azure", "hetzner", "digitalocean", "home", "other"];
const NO_PLANS: NoPlan[] = ["provider", "grouped", "system_disk", "no_return", "ids", "wifi", "wake", "not_seen"];
const NAMED = new Set(["demo/data/big.bin", "demo/notes.md", "train.py", "tensorboard"]);

/** Every line of a card that a person reads. */
function linesOf(c: PowerCard): string[] {
  const all = [c.line, ...(c.note?.split("\n") ?? []), c.button?.words, c.second?.words, c.page?.words, c.sheet?.title, ...(c.sheet?.lines ?? []), c.sheet?.yes.words];
  return all.filter((t): t is string => t !== undefined);
}

/** Every card that states, results, providers, ways and names make together. */
function everyCard(name: string): [p: MachinePower, c: PowerCard][] {
  const out: [MachinePower, PowerCard][] = [];
  const add = (over: Partial<MachinePower>, online?: boolean) => {
    const p = power(over);
    out.push([p, powerCard({ name, power: p, ...(online === undefined ? {} : { online }) }, SESSIONS, NOW)!]);
  };
  for (const provider of PROVIDERS) {
    for (const [, over] of STATES) add({ ...over, provider });
    for (const state of ["on", "off", "not_started", "not_stopped"] as const) {
      for (const noPlan of NO_PLANS) for (const online of [true, false]) add({ state, provider, noPlan }, online);
      for (const cls of POWER_CLASSES) {
        for (const can of [STOP, START, BOTH, power().can]) {
          add({ state, provider, can, result: { class: cls, message: "" }, left: LEFT, erases: "yes", programs: [{ name: "train.py", since: 1 }, { name: "tensorboard", since: 2 }] });
          add({ state, provider, can, result: { class: cls, message: "" }, erases: "unknown", keyOffer: true, keyError: { class: cls, message: "" } });
        }
      }
    }
  }
  return out;
}

describe("a server's card", () => {
  it.each(STATES)("%s", (_, over, want) => {
    expect(card(over)).toEqual(want);
  });

  it.each(POWER_CLASSES.map((c) => [c]))("says why, for %s", (cls) => {
    const result = { class: cls, message: "" };
    expect(card({ state: "not_stopped", can: STOP, provider: "gcp", result }).note).toBe(CLASS_WORDS[cls][0]);
    expect(card({ state: "not_started", can: START, provider: "gcp", result }).note).toBe(CLASS_WORDS[cls][1]);
  });

  it("takes a class it does not know as failed, and shows the provider's own words", () => {
    const result = { class: "from_later" as PowerClass, message: "Quota X is used up." };
    expect(card({ state: "not_started", can: START, result }).note).toBe("AWS says: Quota X is used up.");
    expect(card({ state: "not_started", can: START, provider: "home", result }).note).toBe("The answer was: Quota X is used up.");
  });

  it("says that it may run and cost money only when the router says so", () => {
    for (const cls of ["timeout", "unreachable"] as const) {
      expect(card({ state: "not_started", can: BOTH, mayRun: true, result: { class: cls, message: "" } }).note).toMatch(/ It may be running\.$/);
    }
    // The start failed on something else, and it costs money all the same.
    for (const cls of ["not_signed_in", "not_allowed", "no_tool", "no_way"] as const) {
      const result = { class: cls, message: "" };
      const [plain, may] = [{}, { mayRun: true } as const].map((more) => card({ state: "not_started", can: BOTH, result, ...more }).note);
      expect(may).toBe(`${plain}\nIt may be running.`);
    }
    for (const cls of ["no_capacity", "not_found"] as const) {
      expect(card({ state: "not_started", can: START, mayRun: true, result: { class: cls, message: "" } }).note).not.toContain("running");
    }
  });

  it("says what to do now, not what was wrong before a computer woke", () => {
    const result = { class: "no_way" as const, message: "" };
    expect(card({ state: "not_stopped", asleep: true, result })).toEqual({ line: "Not stopped, still on", note: "Wake one of your computers to stop it.", page: openAws });
    expect(card({ state: "not_stopped", can: STOP, result })).toEqual({ line: "Not stopped, still on", button: stop, note: "No computer was awake. Try again." });
    // The provider's own no stays one.
    const c = card({ state: "not_stopped", can: STOP, result: { class: "no_way", message: "The instance is in a group." } });
    expect(c).toMatchObject({ note: "Lunafold cannot do this with this server. Do it at AWS.", page: openAws });
    expect(card({ state: "not_stopped", provider: "home", can: STOP, result: { class: "no_way", message: "x" } }).note).toBe("Lunafold cannot do this with this server. Do it by hand.");
  });

  it("names the start key when the provider refused it, and not a sign-in that he cannot reach", () => {
    for (const key of ["ready", "failed"] as const) {
      expect(card({ state: "not_started", asleep: true, can: START, key, result: { class: "not_signed_in", message: "" } }).note).toMatch(/^Its start key stopped working\. Wake a computer for a new one\.(\n|$)/);
    }
    expect(card({ state: "not_started", asleep: true, can: START, key: "failed", result: { class: "not_allowed", message: "" } }).note).toBe("Its start key stopped working. Wake a computer for a new one.");
  });

  it("went off just now, not in a moment, when the page's clock is behind", () => {
    expect(card({ state: "off", can: START, provider: "home", since: NOW + 20_000 }).line).toBe("Off\u00a0· just now");
  });

  it("says at home which computer can wake it", () => {
    const result = { class: "unreachable" as const, message: "" };
    expect(card({ state: "not_started", can: START, provider: "home", result }).note).toBe("Wake a computer in its own network, then try again.");
  });

  it("says why a start key was not made, and offers it again", () => {
    const c = card({ can: STOP, keyOffer: true, keyError: { class: "not_allowed", message: "" } });
    expect(c.note).toBe(`Your sign-in at AWS may not do this. Use another.\n${MAY}`);
    expect(c.second).toEqual(allow);
    expect(card({ can: STOP, keyOffer: true, keyError: { class: "timeout", message: "" } }).note).toBe(`That took too long. Try again.\n${MAY}`);
  });

  it.each<[NoPlan, string]>([
    ["provider", "Lunafold cannot start this server again, so it stays on."],
    ["grouped", "Its group at AWS would replace it, so it stays on."],
    ["system_disk", "Stopping it would erase its whole system, so it stays on."],
    ["no_return", "Lunafold would not come back after a stop, so it stays on."],
    ["ids", "Lunafold could not read which server it is at AWS."],
    ["wifi", "Connect it with a cable. Nothing wakes it over Wi-Fi."],
    ["wake", "Its network card cannot wake it, so it stays on."],
    ["not_seen", "Add it again from a computer in its own network."],
  ])("says why there is no Stop: %s", (noPlan, note) => {
    expect(card({ noPlan })).toEqual({ line: "On", note });
    // A start key of before does nothing for it now.
    for (const key of ["ready", "failed"] as const) expect(card({ noPlan, key })).toEqual({ line: "On", note });
  });

  it("offers a restart nowhere by itself", () => {
    expect(card({ noPlan: "provider", can: { start: false, stop: false, restart: true } }).button).toBeUndefined();
  });

  it("leads to the provider's page when the server is away and no way is left", () => {
    expect(card({ asleep: true }, false)).toEqual({ line: "Not connected", note: "Wake one of your computers to start it.", page: openAws });
    expect(card({ asleep: true }, true).page).toBeUndefined();
  });

  it("asks once for everything that a stop ends", () => {
    const c = card({
      state: "not_stopped", can: STOP, erases: "yes", left: LEFT, result: { class: "would_erase", message: "" },
      programs: [{ name: "train.py", since: 1 }, { name: "tensorboard", since: 2 }, { name: "train.py", since: 3 }],
    });
    expect(c.note).toBe("A stop erases its disks, and some files are not saved.");
    expect(c.button).toEqual(stop);
    expect(c.sheet).toEqual({
      title: "Stop build-box?",
      lines: [
        "These programs end:", "train.py", "tensorboard",
        "Stopping it erases its local disks.", "Synced files are saved first. What does not sync is lost.",
        "3 files could not be saved and would be lost:", "demo/data/big.bin", "demo/notes.md", "and 1 more",
      ],
      yes: { words: "Stop without them", action: "stop", body: { endPrograms: true, eraseOK: true, loseLeft: "d1" } },
    });
  });

  it("says that the hub has no room for the files that a stop would erase", () => {
    const at = (cls: PowerClass, noRoom: boolean) => powerCard({ name: "build-box", noRoom, power: power({ state: "not_stopped", can: STOP, left: LEFT, result: { class: cls, message: "" } }) }, SESSIONS, NOW)!.note;
    expect(at("would_erase", true)).toBe("A stop erases its disks, and some files are not saved.\nYour hub has no room for them.");
    expect([at("would_erase", false), at("timeout", true)]).toEqual(["A stop erases its disks, and some files are not saved.", "It did not go off in time. Try again."]);
  });

  it("asks for a whole folder where nobody knows its files", () => {
    const left: PowerLeft = { files: 2, bytes: 9, names: ["demo/", "shop/a.md"], digest: "d1" };
    expect(card({ state: "not_stopped", can: STOP, left, result: { class: "would_erase", message: "" } }).sheet).toEqual({
      title: "Stop build-box?", lines: ["Some files could not be saved and would be lost:", "what is new in demo/", "shop/a.md"],
      yes: { words: "Stop without them", action: "stop", body: { loseLeft: "d1" } },
    });
  });

  it("asks to lose files only when the stop ended because of them", () => {
    expect(card({ can: STOP, left: LEFT }).sheet).toBeUndefined();
    expect(card({ state: "not_stopped", can: STOP, erases: "unknown", left: LEFT, result: { class: "timeout", message: "" } }).sheet?.yes.body).toEqual({ eraseOK: true });
  });

  it("says what the files on a server that is off wait for: its next start, or room in the hub", () => {
    const note = (left: PowerLeft, noRoom?: boolean) => powerCard({ name: "build-box", power: power({ state: "off", can: START, provider: "home", left }), ...(noRoom === undefined ? {} : { noRoom }) }, SESSIONS, NOW)!.note;
    expect([note(LEFT), note(LEFT, false)]).toEqual(["3 files wait on it for its next start.", "3 files wait on it for its next start."]);
    expect([note(LEFT, true), note({ files: 1, bytes: 9 }, true), note({ files: 2, bytes: 9, names: ["demo/"] }, true)]).toEqual([
      "3 files stay on it until your hub has room.",
      "1 file stays on it until your hub has room.",
      "Some files stay on it until your hub has room.",
    ]);
  });

  it("stays as it is with an older router", () => {
    expect(powerCard({ name: "build-box" }, SESSIONS, NOW)).toBeNull();
    expect(startsAndSends({ runnerDeviceId: null, state: "idle" }, null)).toBe(false);
  });
});

describe("Start and send", () => {
  const free = { runnerDeviceId: null, state: "idle" } as const;
  const at = (over: Partial<MachinePower>) => power(over);

  it("is there for a session whose server can be started now", () => {
    expect(startsAndSends(free, at({ state: "off", can: START }))).toBe(true);
    expect(startsAndSends(free, at({ state: "not_started", can: START }))).toBe(true);
    expect(startsAndSends(free, at({ state: "on", can: START }))).toBe(true);
  });

  it("is not there while the server is on, starts or stops, without a way, or when the session runs elsewhere", () => {
    expect(startsAndSends(free, at({ can: STOP }))).toBe(false);
    expect(startsAndSends(free, at({ state: "starting", can: START }))).toBe(false);
    expect(startsAndSends(free, at({ state: "stopping", step: "saving", can: START }))).toBe(false);
    expect(startsAndSends(free, at({ state: "off", asleep: true }))).toBe(false);
    expect(startsAndSends({ ...free, runnerDeviceId: "dev_mac" }, at({ state: "off", can: START }))).toBe(false);
    // It moves there, and his pick starts the server once the hub has all of it.
    expect(startsAndSends({ ...free, state: "handoff" }, at({ state: "off", can: START }))).toBe(false);
  });
});

describe("every line of every card", () => {
  const bills = new Set(POWER_PROVIDERS.providers.map((r) => r.stopped));

  it.each([["build-box"], [NAME32], ["my big server in the cellar room"]])("is short and plain for %s", (name) => {
    expect(name.length).toBeLessThanOrEqual(32);
    for (const [, c] of everyCard(name)) {
      expect(c.line).not.toBe("");
      for (const line of linesOf(c)) {
        if (bills.has(line) || NAMED.has(line)) continue;
        expect(line.split(/\s+/).length, line).toBeLessThanOrEqual(12);
        expect(line).not.toMatch(/\b(plan|helper|order|router|lease|undefined)\b|\u2014/i);
      }
    }
  });

  it("speaks of the bill only with the provider's own sentence", () => {
    for (const [p, c] of everyCard("build-box")) {
      const row = POWER_PROVIDERS.providers.find((r) => r.provider === p.provider);
      for (const line of linesOf(c)) {
        if (/\b(bill|billed|bills|cost|costs|free|pay|money|charge)/i.test(line)) expect(line).toBe(row?.stopped);
      }
    }
    for (const provider of ["hetzner", "digitalocean"] as const) {
      const { note } = card({ state: "off", can: START, provider });
      expect(note).toMatch(/ bills this server until you delete it, on or off\.$/);
    }
  });
});
