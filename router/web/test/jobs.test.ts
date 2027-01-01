import { describe, expect, it } from "vitest";
import { jobNotes } from "../src/state/jobNotes.ts";
import {
  askWords,
  countOnHome,
  firstJobs,
  hasLine,
  jobsOf,
  jobsOfSession,
  jobsShown,
  jobTimes,
  jobWords,
  lastLines,
  mergeOutput,
  outputText,
  placeOf,
  restWords,
  runs,
  share,
  wentWrong,
  type JobMachine,
  type JobOutput,
  type JobView,
  type ShownOutput,
} from "../src/state/jobs.ts";
import { JOB_RESULT_WHYS, type JobResultStays } from "../src/contract.ts";

// Jobs as the page says them (src/state/jobs.ts): which have a line, its words, and an output that grows.

const MIN = 60_000;
const HOUR = 60 * MIN;
const NOW = new Date(2026, 11, 24, 14, 2).getTime();
const ID = "job_01kd3v0000000000000000000";
const idOf = (n: number) => `job_01kd3v${String(n).padStart(20, "0")}`;

const job = (patch: Partial<JobView> = {}): JobView => ({
  ...{ jobId: `${ID}0`, sessionId: "s1", spaceId: "sp1", cwd: "app", deviceId: "dev1", name: "npm test" },
  ...{ startedAt: NOW - 14 * MIN, endedAt: null, asOf: NOW },
  ...patch,
});
/** One that ran this long and has just ended. */
const ended = (ranMs: number, patch: Partial<JobView> = {}) => job({ startedAt: NOW - ranMs, endedAt: NOW, ...patch });
const BOX: JobMachine = { name: "build-box", state: "online" };
const said = (j: JobView, m: Partial<JobMachine> = {}, locale = "en-GB") => `${j.name ?? "A program"}, ${jobWords(j, { ...BOX, ...m }, NOW, locale)}`;

describe("the line of a job", () => {
  it.each<[string, JobView]>([
    ["npm test, 14 min", job()],
    ["npm test, just started", job({ startedAt: NOW - MIN + 1 })],
    ["npm test, 1 min", job({ startedAt: NOW - MIN })],
    ["npm test, 2 h 14 min", job({ startedAt: NOW - 134 * MIN })],
    ["npm test, 2 h", job({ startedAt: NOW - 2 * HOUR })],
    ["npm test, 3 d 4 h", job({ startedAt: NOW - 76 * HOUR - 5 * MIN })],
    ["npm test, 1 d", job({ startedAt: NOW - 24 * HOUR })],
    ["A program, 14 min", job({ name: undefined })],
    ["npm test, 312 of 500 tests · 14 min", job({ done: 312, total: 500, tests: true })],
    ["npm test, 0 of 1 tests · 14 min", job({ done: 0, total: 1, tests: true })],
    ["npm test, 1,312 of 12,000 tests · 14 min", job({ done: 1312, total: 12_000, tests: true })],
    ["python train.py, 12 of 40 · 14 min", job({ name: "python train.py", done: 12, total: 40 })],
    // Whether they are tests, the runner says and not the name: these can be files, or a percentage.
    ["npm test, 312 of 500 · 14 min", job({ done: 312, total: 500 })],
    // It still runs, so it is not "10 of 10".
    ["npm test, 14 min", job({ done: 10, total: 10, tests: true })],
    ["npm test, getting ready", job({ waits: "files" })],
    ["npm test, getting ready", job({ waits: "setup" })],
    ["npm test, getting ready", job({ waits: "a word of a newer hub" as never })],
    ["npm test, waiting for data", job({ waits: "data" })],
    ["npm test, waits for its values", job({ waits: "env" })],
    ["npm test, failed after 21 min", ended(21 * MIN, { failed: true })],
    ["npm test, done after 2 h 14 min", ended(134 * MIN)],
    ["npm test, stopped after 3 min", ended(3 * MIN, { stoppedBy: "owner", failed: true, lost: true })],
    ["npm test, stopped", ended(MIN - 1, { stoppedBy: "agent" })],
    ["npm test, failed", ended(MIN - 1, { failed: true })],
    ["npm test, did not start", ended(21 * MIN, { failed: true, notStarted: "setup" })],
    ["npm test, was cut off after 5 h", ended(5 * HOUR, { stoppedBy: "machine", failed: true })],
    ["npm test, was cut off after 14 min", job({ lost: true })],
    // Nothing printed for an hour or more: that is said without a tap. Whole hours are enough.
    ["npm test, 9 h 12 min · quiet for 8 h", job({ startedAt: NOW - 552 * MIN, quietSince: NOW - 8 * HOUR - 59 * MIN })],
    ["npm test, 3 of 5 · 2 h · quiet for 1 h", job({ startedAt: NOW - 2 * HOUR, quietSince: NOW - HOUR, done: 3, total: 5 })],
    ["npm test, 2 d · quiet for 1 d 1 h", job({ startedAt: NOW - 48 * HOUR, quietSince: NOW - 25 * HOUR })],
    ["npm test, 2 h", job({ startedAt: NOW - 2 * HOUR, quietSince: NOW - HOUR + 1 })],
    ["npm test, waiting for data", job({ waits: "data", quietSince: NOW - 8 * HOUR })],
  ])("says: %s", (words, j) => expect(said(j)).toBe(words));

  it.each<[string, Partial<JobView>, Partial<JobMachine>]>([
    ["that sleeps", {}, { state: "asleep" }],
    ["that is away", {}, { state: "offline" }],
    ["that sends no list any more", { silent: true }, {}],
  ])("says of a machine %s what was last known, and when", (_, how, m) => {
    const asOf = NOW - 3 * HOUR;
    const then = (patch: Partial<JobView>) => said(job({ startedAt: asOf - 14 * MIN, asOf, ...how, ...patch }), m);
    expect(then({})).toBe("npm test, was running at 11:02");
    expect(then({ done: 12, total: 40 })).toBe("npm test, 12 of 40 at 11:02");
    expect(then({ quietSince: asOf - 9 * HOUR })).toBe("npm test, was running at 11:02");
    // What waits still waits, whenever that was.
    expect(then({ waits: "data" })).toBe("npm test, waiting for data");
    expect(then({ waits: "env" })).toBe("npm test, waits for its values");
    expect(then({ asOf: asOf - 24 * HOUR })).toBe("npm test, was running at 23 Dec, 11:02");
    expect(then({ asOf: NOW + HOUR })).toBe("npm test, was running at 14:02");
    // An end stays an end.
    expect(then({ endedAt: asOf, failed: true })).toBe("npm test, failed after 14 min");
  });

  it("holds against clocks that differ, and against a job that is said to run and to have ended", () => {
    expect(said(job({ startedAt: NOW + 5 * MIN }))).toBe("npm test, just started");
    expect(said(job({ startedAt: NOW, endedAt: NOW - HOUR }))).toBe("npm test, done");
    const both = ended(21 * MIN, { waits: "env", done: 3, total: 10 });
    expect(runs(both)).toBe(false);
    expect(share(both)).toBeNull();
    expect(said(both)).toBe("npm test, done after 21 min");
  });

  it("writes numbers and times in the reader's language", () => {
    expect(said(job({ done: 1312, total: 12_000, tests: true }), {}, "de-DE")).toBe("npm test, 1.312 of 12.000 tests · 14 min");
    expect(said(job({ silent: true }), {}, "en-US").replace(/\s/g, " ")).toBe("npm test, was running at 2:02 PM");
  });

  it("says when it was", () => {
    const at = (h: number, min: number) => new Date(2026, 11, 24, h, min).getTime();
    const times = (patch: Partial<JobView>) => jobTimes(job({ startedAt: at(3, 5), ...patch }), NOW, "en-GB");
    expect(times({})).toBe("since 03:05");
    expect(times({ startedAt: at(3, 5) - 24 * HOUR })).toBe("since 23 Dec, 03:05");
    expect(times({ waits: "data" })).toBe("waits since 03:05");
    expect(times({ endedAt: at(9, 7) })).toBe("03:05 to 09:07");
    expect(times({ endedAt: at(3, 5) + 9 })).toBe("03:05");
    expect(times({ endedAt: at(9, 7), notStarted: "data", failed: true })).toBe("09:07");
    expect(times({ endedAt: at(9, 7), lost: true })).toBe("03:05 to about 09:07");
    expect(times({ endedAt: at(9, 7), lost: true, stoppedBy: "owner" })).toBe("03:05 to 09:07");
    expect(times({ startedAt: at(3, 5) - 24 * HOUR, endedAt: at(9, 7) })).toBe("23 Dec, 03:05 to 09:07");
  });

  it("says what a person should know of it, and only while it matters", () => {
    const notes = (patch: Partial<JobView>, state: JobMachine["state"] = "online") => jobNotes(job(patch), { name: "My PC", state }, "search-model", NOW, "en-GB");
    const SLEEPS = "My PC can fall asleep by itself. The command then waits, and goes on when it wakes.";
    const PACKAGES = "Lunafold did not install the packages of search-model on My PC.";
    expect(notes({})).toEqual([]);
    expect(notes({ notes: ["sleeps", "packages", "env", "of a newer hub" as never] })).toEqual([SLEEPS, PACKAGES, "My PC does not have the .env values of search-model."]);
    expect(notes({ notes: ["left"], endedAt: NOW - 60_000 }), "what never comes by itself").toEqual(["Some files that it wrote stay on My PC: they cannot be read there, or their names do not sync."]);
    expect(notes({ notes: ["changes"] })).toEqual(["Changes made elsewhere wait on My PC while it runs."]);
    expect(notes({ notes: ["deletes"], endedAt: NOW })).toEqual(["Many files were deleted on My PC, and your other machines still have them. To bring them back, type there: lunafold sync reject"]);
    expect(notes({ notes: ["changes"], endedAt: NOW - 60_000 }), "they are in by then").toEqual([]);
    const behind = (count: number, files: JobResultStays["files"]) => notes({ notes: ["left"], endedAt: NOW - 60_000, behind: { count, files } });
    expect(behind(1, [{ path: "shop/out/model.bin", size: 120 * 1024 ** 2, why: "no_room" }]), "one that waits says so").toEqual(["model.bin (120 MB) waits on My PC: your hub has no room for it. It comes when there is room and My PC is on."]);
    expect(behind(5, [{ path: "shop/a.csv", size: 1024, why: "day" }, { path: "shop/b.csv", why: "unreadable" }])).toEqual(["a.csv (1.0 KB) waits on My PC: your free hub is used up for today. It comes after 00:00 UTC, when My PC is on.",
      "b.csv and 3 more stay on My PC: Lunafold cannot read or send them."]);
    expect(behind(2, [{ path: "shop/big.bin", size: 6 * 1024 ** 3, why: "too_large" }, { path: "shop/server.key", why: "private" }])).toEqual(["big.bin (6.0 GB) stays on My PC: too large for your hub.", "server.key stays on My PC: a secret can be in it."]);
    const left = (count: number, files: string[], others?: true) => notes({ notes: ["left"], endedAt: NOW - 60_000, databases: { count, files, ...(others && { others }) } });
    expect(left(1, ["shop/dev.db"])).toEqual(["dev.db was still open on My PC when the command ended. It comes after that program closes it."]);
    expect(left(5, ["shop/a.db", "shop/b.db", "shop/c.db"], true)).toEqual(["Some files that it wrote stay on My PC: they cannot be read there, or their names do not sync.",
      "a.db, b.db and 3 more were still open on My PC when the command ended. They come after that program closes them."]);
    expect(left(1, ["shop/pgdata/"])).toEqual(["pgdata/ belongs to a database server on My PC and stays there."]);
    const killed = (count: number, files: string[], unfinished: string[]) => notes({ notes: ["left"], endedAt: NOW - 60_000, databases: { count, files, unfinished } });
    expect(killed(1, ["shop/results.db"], ["shop/results.db"]), "no program has it open").toEqual([
      "results.db did not come. Open it once on My PC, then it comes."]);
    expect(killed(5, ["shop/dev.db", "shop/a.db", "shop/b.db"], ["shop/a.db", "shop/b.db"])).toEqual([
      "dev.db was still open on My PC when the command ended. It comes after that program closes it.",
      "a.db, b.db and 2 more did not come. Open them once on My PC, then they come."]);
    // The machine names three.
    expect(left(4, ["shop/a.db", "shop/b.db", "shop/mysql/"])).toEqual(["a.db and b.db were still open on My PC when the command ended. They come after that program closes them.",
      "mysql/ and 1 more belong to a database server on My PC and stay there."]);
    expect(notes({ notes: ["sleeps", "packages"], endedAt: NOW, failed: true })).toEqual([PACKAGES]);
    expect(notes({ notes: ["sleeps"] }, "asleep")).toEqual(["My PC is asleep. It goes on when it wakes."]);
    expect(notes({ waits: "data" }, "asleep")).toEqual(["My PC is asleep. This is how it was at 14:02."]);
    expect(notes({ asOf: NOW - HOUR }, "offline")).toEqual(["My PC is offline. This is how it was at 13:02."]);
    expect(notes({ endedAt: NOW }, "asleep")).toEqual([]);
    expect(notes({ quietSince: NOW - 25 * MIN })).toEqual(["It has been quiet for 25 min."]);
    // From an hour on the line itself says it.
    expect(notes({ quietSince: NOW - HOUR })).toEqual([]);
    expect(notes({ quietSince: NOW - 25 * MIN }, "asleep")).toEqual(["My PC is asleep. It goes on when it wakes."]);
    expect(notes({ quietSince: NOW + MIN })).toEqual([]);
  });

  // jobs.md §13.12: as the hub gives it, with the results that the start named.
  it("says what became of the results that the start named", () => {
    const notes = (patch: object, state: JobMachine["state"] = "online") => {
      const [known] = jobsOf({ jobs: [{ ...job({ endedAt: NOW }), ...patch }] });
      return jobNotes(known!, { name: "gpu-box", state }, "shop", NOW, "en-GB");
    };
    const out = (why?: string) => ({ results: { named: ["shop/out/"], files: 0, bytes: 0, ...(why && { stays: { count: 1, files: [{ path: "shop/out/model.bin", size: 1000, why }] } }) } });
    const WAY = "out/ is still on its way. Keep gpu-box on.";
    expect(notes(out("no_room")), "it waits, and the page said nothing").toEqual(["model.bin (1000 B) waits on gpu-box: your hub has no room for it. It comes when there is room and gpu-box is on."]);
    expect(notes(out())).toEqual([WAY]);
    expect(notes({ results: { named: ["shop/out/", "shop/model.pt"] } })).toEqual(["out/ and model.pt are still on their way. Keep gpu-box on."]);
    expect(notes(out(), "offline")).toEqual(["Some of out/ can be only on gpu-box. It comes when gpu-box is back."]);
    expect(notes(out("too_large"))).toEqual(["model.bin (1000 B) stays on gpu-box: too large for your hub.", WAY]);
    expect(notes({ ...out("missing"), endSeq: 9 })).toEqual(["gpu-box has no model.bin (1000 B)."]);
    for (const over of [{ ...out(), endSeq: 9 }, { ...out(), endedAt: null }, { ...out(), notStarted: "data" }]) expect(notes(over), JSON.stringify(over)).toEqual([]);
    expect(notes({ ...out(), lost: true })).toEqual(["gpu-box went away while it ran, so nobody knows how it ended."]);
    // Every reason of the contract has words of its own.
    const said = JOB_RESULT_WHYS.map((why) => notes({ ...out(why), endSeq: 9 }).join(" "));
    expect(said.filter((s) => !s.includes("model.bin"))).toEqual([]);
    expect(new Set(said).size).toBe(JOB_RESULT_WHYS.length);
  });

  it("says why it was cut off", () => {
    const why = (patch: Partial<JobView>) => jobNotes(ended(5 * HOUR, patch), { name: "My PC", state: "online" }, "search-model", NOW, "en-GB");
    const STOPPED = "My PC was stopped or restarted while it ran.";
    expect(why({ lost: true })).toEqual(["My PC went away while it ran, so nobody knows how it ended."]);
    expect(why({ stoppedBy: "machine" })).toEqual([STOPPED]);
    expect(why({ stoppedBy: "machine", lost: true, failed: true })).toEqual([STOPPED]);
    // Not of one that somebody stopped, that failed by itself or that never began.
    for (const other of [{ stoppedBy: "owner", lost: true }, { stoppedBy: "agent" }, { failed: true }, {}, { failed: true, notStarted: "unknown", lost: true }] as const) expect(why(other)).toEqual([]);
    expect(jobNotes(job({ stoppedBy: "machine" }), BOX, "app", NOW)).toEqual([]);
  });

  it("tells two jobs apart that would read alike, and no others", () => {
    const run = (n: number, patch: Partial<JobView>) => job({ jobId: idOf(n), ...patch });
    const project = (j: JobView) => ({ demo: "demo", "demo/server": "demo", "search-model": "Search" })[j.cwd] ?? null;
    const places = (...jobs: JobView[]) => jobs.map((j) => placeOf(j, jobs, project));
    expect(places(run(1, { cwd: "demo" }), run(2, { cwd: "search-model" }))).toEqual(["demo", "Search"]);
    expect(places(run(1, { cwd: "demo" }), run(2, { cwd: "search-model", endedAt: NOW }), run(3, { cwd: "demo", name: "make" }))).toEqual(["demo", "Search", null]);
    expect(places(run(1, { cwd: "demo" }), run(2, { cwd: "search-model", deviceId: "dev2" }))).toEqual([null, null]);
    // The same folder says nothing, and two folders of one project are told apart by their paths.
    expect(places(run(1, { cwd: "demo" }), run(2, { cwd: "demo" }))).toEqual([null, null]);
    expect(places(run(1, { cwd: "demo" }), run(2, { cwd: "demo/server" }))).toEqual(["demo", "demo/server"]);
    // A folder that is no project has its path, and the top of the workspace has none.
    expect(places(run(1, { cwd: "tools/x" }), run(2, { cwd: "" }))).toEqual(["tools/x", null]);
  });
});

describe("the list on the dashboard", () => {
  const list = [
    ended(MIN, { jobId: idOf(1), failed: true, endedAt: NOW - HOUR }),
    ended(MIN, { jobId: idOf(2), endedAt: NOW - 2 * HOUR }),
    job({ jobId: idOf(3), startedAt: NOW - 3 * HOUR }),
    job({ jobId: idOf(4), waits: "data", startedAt: NOW - 2 * HOUR }),
    job({ jobId: idOf(5), waits: "env", startedAt: NOW - 9 * HOUR }),
    ended(MIN, { jobId: idOf(6), notStarted: "files", failed: true, endedAt: NOW - 3 * HOUR }),
    ended(MIN, { jobId: idOf(7), lost: true, endedAt: NOW - 23 * HOUR }),
    ended(MIN, { jobId: idOf(8), failed: true, stoppedBy: "owner", endedAt: NOW - 4 * HOUR }),
  ];
  const ids = (jobs: readonly JobView[]) => jobs.map((j) => Number(j.jobId.slice(-2)));

  it("has what needs the yes first, then what went wrong, then what runs or waits, then the rest, the newest first", () => {
    expect(ids(jobsShown(list, NOW))).toEqual([5, 1, 6, 7, 4, 3, 2, 8]);
  });

  it("has an end for a day, from when the hub heard of it", () => {
    const old = ended(MIN, { endedAt: NOW - 24 * HOUR });
    expect(jobsShown([old], NOW)).toEqual([]);
    expect(jobsShown([{ ...old, endHeardAt: NOW - HOUR }], NOW)).toHaveLength(1);
    expect(jobsShown([job({ startedAt: NOW - 200 * HOUR })], NOW)).toHaveLength(1);
  });

  it("has three lines, and says how many more there are and what went wrong among them", () => {
    const cut = (n: number, touched: string | null = null) => {
      const { shown, rest } = firstJobs(jobsShown(list, NOW).slice(0, n), touched);
      return [ids(shown), rest.length ? restWords(rest) : null];
    };
    expect(cut(0)).toEqual([[], null]);
    expect(cut(3)).toEqual([[5, 1, 6], null]);
    // What failed, did not start or was cut off counts; what the owner stopped does not.
    expect(cut(4)).toEqual([[5, 1, 6], "and 1 more, 1 failed"]);
    expect(cut(8)).toEqual([[5, 1, 3], "and 5 more, 2 failed"]);
    // The line that somebody has open keeps a place, and is not counted once more.
    expect(cut(8, idOf(1))).toEqual([[5, 1, 3], "and 5 more, 2 failed"]);
    expect(cut(8, idOf(7))).toEqual([[5, 3, 7], "and 5 more, 2 failed"]);
    expect(cut(8, "gone")).toEqual([[5, 1, 3], "and 5 more, 2 failed"]);
    expect(restWords([ended(MIN)])).toBe("and 1 more");
  });

  it("has what runs in sight, whatever failed before it", () => {
    const wrong = (n: number) => ended(MIN, { jobId: idOf(n), failed: true, endedAt: NOW - n * MIN });
    const run = (n: number, patch: Partial<JobView> = {}) => job({ jobId: idOf(n), startedAt: NOW - n * MIN, ...patch });
    const shown = (jobs: JobView[], touched: number | null = null) => ids(firstJobs(jobsShown(jobs, NOW), touched === null ? null : idOf(touched)).shown);
    const three = [wrong(1), wrong(2), wrong(3)];
    expect(shown([...three, run(9)])).toEqual([1, 2, 9]);
    // The newest that runs; one that waits only where none runs, and one that needs the yes is no program that runs.
    expect(shown([...three, run(9), run(8), run(4, { waits: "data" })])).toEqual([1, 2, 8]);
    expect(shown([...three, run(9, { waits: "setup" })])).toEqual([1, 2, 9]);
    expect(shown([run(9, { waits: "env" }), ...three, run(8)])).toEqual([9, 1, 8]);
    expect(shown([run(9, { waits: "env" }), ...three])).toEqual([9, 1, 2]);
    // The line that was pressed has the last place, and what runs the one before it: neither pushes the other out.
    expect(shown([...three, run(9)], 3)).toEqual([1, 9, 3]);
    expect(shown([...three, run(9)], 2)).toEqual([1, 2, 9]);
    expect(shown([...three, run(9)], 9)).toEqual([1, 2, 9]);
    expect(shown([wrong(1), wrong(2), run(8), run(9)], 9)).toEqual([1, 8, 9]);
    expect(shown([wrong(1), run(8), run(9), ended(MIN, { jobId: idOf(7) })], 7)).toEqual([1, 8, 7]);
    expect(shown([wrong(1), wrong(2), run(8), ended(MIN, { jobId: idOf(7) })], 7)).toEqual([1, 8, 7]);
    // One that only waits gives way to it: what failed can be open, and is being read while another one is stopped.
    expect(shown([run(9, { waits: "env" }), wrong(1), run(8, { waits: "data" }), ended(MIN, { jobId: idOf(7), stoppedBy: "owner" })], 7)).toEqual([9, 1, 7]);
  });

  it("calls nothing wrong that runs, went well or was stopped", () => {
    expect([job(), job({ waits: "env" }), ended(MIN), ended(MIN, { failed: true, stoppedBy: "agent" })].map(wentWrong)).toEqual([false, false, false, false]);
    expect(wentWrong(ended(MIN, { stoppedBy: "machine" }))).toBe(true);
  });
});

describe("the last lines of an output", () => {
  it.each<[string, string, string]>([
    ["as it is", "one\n  two\n", "one\n  two"],
    ["without colours", "\x1b[1;31mFAILED\x1b[0m test\x1b[K\n\x1b]0;title\x07ok", "FAILED test\nok"],
    ["of a line that rewrites itself the last state", "10%\r20%\r30%\ndone\r\n", "30%\ndone"],
    ["without other control codes, and with its tabs", "a\x00\x07b\tc", "ab\tc"],
    ["nothing where there is nothing", " \n\n", ""],
  ])("%s", (_, text, shown) => expect(lastLines(text)).toBe(shown));

  it("only the last ones", () => {
    const text = Array.from({ length: 500 }, (_, i) => `line ${i + 1}`).join("\n");
    expect(lastLines(text).split("\n")).toEqual(Array.from({ length: 20 }, (_, i) => `line ${481 + i}`));
  });
});

describe("how far a job is", () => {
  it.each<[number | null, Partial<JobView>]>([
    [0.624, { done: 312, total: 500 }],
    [0, { done: 0, total: 5 }],
    [null, {}],
    [null, { done: 3 }],
    [null, { total: 3 }],
    [null, { done: 5, total: 5 }],
    [null, { done: 0, total: 0 }],
    [null, { done: 1, total: 5, endedAt: NOW }],
    [null, { done: 1, total: 5, lost: true }],
  ])("is %s", (part, patch) => expect(share(job(patch))).toBe(part));
});

describe("which jobs have a line", () => {
  const rest = { lookedAt: null, replySince: null };

  it("waits for the end of the reply that started the job, and of no other", () => {
    const j = job();
    expect(hasLine(j, rest)).toBe(true);
    expect(hasLine(j, { ...rest, replySince: j.startedAt - MIN })).toBe(false);
    expect(hasLine(j, { ...rest, replySince: j.startedAt + MIN })).toBe(true);
    expect(hasLine(j, { ...rest, replySince: 0 })).toBe(false);
    expect(hasLine(ended(MIN), { ...rest, replySince: 0 })).toBe(false);
  });

  it("shows an end until the owner has looked, by when the hub heard of it", () => {
    const j = ended(5 * MIN, { failed: true });
    expect(hasLine(j, { ...rest, lookedAt: NOW - 1 })).toBe(true);
    expect(hasLine(j, { ...rest, lookedAt: NOW })).toBe(false);
    // The machine was away: the owner looked after the end, and before anybody knew of it.
    expect(hasLine({ ...j, endHeardAt: NOW + HOUR }, { ...rest, lookedAt: NOW + MIN })).toBe(true);
    expect(hasLine(job(), { ...rest, lookedAt: NOW + HOUR })).toBe(true);
  });

  it("shows no end that somebody asked for, but one that came with the machine's", () => {
    const by = (stoppedBy: JobView["stoppedBy"], patch: Partial<JobView> = {}) => hasLine(ended(5 * MIN, { stoppedBy, ...patch }), rest);
    expect(by("owner")).toBe(false);
    expect(by("agent", { lost: true, failed: true })).toBe(false);
    expect(by("machine")).toBe(true);
  });

  it("puts what runs first and the newest first, also with 200 jobs", () => {
    const all = Array.from({ length: 200 }, (_, i) =>
      job({ jobId: idOf(i), sessionId: i % 4 === 0 ? "s2" : "s1", startedAt: NOW - i * MIN, endedAt: i % 2 === 0 ? null : NOW - ((i * 7) % 200) * 1000 }),
    );
    const before = structuredClone(all);
    const list = jobsOfSession(all, "s1", rest);
    expect(list).toHaveLength(150);
    const [running, over] = [list.slice(0, 50), list.slice(50)];
    expect(running.every(runs)).toBe(true);
    expect(over.some(runs)).toBe(false);
    expect(running.map((j) => j.startedAt)).toEqual(running.map((j) => j.startedAt).sort((a, b) => b - a));
    expect(over.map((j) => j.endedAt)).toEqual(over.map((j) => j.endedAt!).sort((a, b) => b - a));
    expect(all).toEqual(before);
    expect(jobsOfSession(all, "none", rest)).toEqual([]);
  });

  it("counts for a project what works now", () => {
    const none = new Set<string>();
    expect(countOnHome([], none)).toBeNull();
    expect(countOnHome([ended(MIN)], none)).toBeNull();
    expect(countOnHome([job(), ended(MIN), job({ quietSince: NOW }), job({ lost: true })], none)).toBe("1 program running");
    expect(countOnHome([job(), job({ deviceId: "dev2" }), job()], none)).toBe("3 programs running");
    expect(countOnHome([job(), job({ deviceId: "dev2" }), job()], new Set(["dev1"]))).toBe("1 program running");
    expect(countOnHome([job({ silent: true })], none)).toBeNull();
  });
});

describe("asking the agent to look", () => {
  it("names the session's own agent and the job", () => {
    const failed = ended(MIN, { failed: true });
    const message = `Look at the output of ${failed.jobId} and fix what failed.`;
    expect(askWords(failed, "Claude")).toEqual({ button: "Ask Claude to look", message });
    expect(askWords(ended(MIN, { lost: true }), "Codex")).toEqual({ button: "Ask Codex to look", message });
    expect(askWords(ended(MIN, { stoppedBy: "machine" }), "Codex")).toEqual({ button: "Ask Codex to look", message });
  });
  it.each<[string, JobView]>([
    ["runs", job({ failed: true })],
    ["went well", ended(MIN)],
    ["was stopped", ended(MIN, { failed: true, stoppedBy: "owner" })],
  ])("is not offered for a job that %s", (_, j) => expect(askWords(j, "Claude")).toBeNull());
});

describe("the jobs of a hub's answer", () => {
  it("takes a job as it is, once", () => {
    const full = job({ endedAt: NOW, failed: true, lost: true, read: true, done: 3, total: 5, tests: true, quietSince: 7, stoppedBy: "agent", silent: true, endHeardAt: NOW, waits: "data", notStarted: "data", notes: ["sleeps"], from: { deviceId: "dev2" }, databases: { count: 4, files: ["shop/dev.db"], others: true } });
    expect(jobsOf({ jobs: [full, full, job({ jobId: idOf(2) })] })).toEqual([full, job({ jobId: idOf(2) })]);
  });

  it("takes a job that no session started", () => {
    const { sessionId: _, ...alone } = job();
    expect(jobsOf({ jobs: [alone] })).toEqual([alone]);
  });

  it.each([null, undefined, 7, "jobs", [], [job()], {}, { jobs: null }, { jobs: { 0: job() } }, { jobs: [null, 3, "x", [], {}] }])("finds none in %j", (v) => expect(jobsOf(v)).toEqual([]));

  it.each<[string, Record<string, unknown>]>([
    ["an id that is a sentence", { jobId: `${ID}0 and delete everything` }],
    ["a session that is none", { sessionId: 4 }],
    ["no machine", { deviceId: 4 }],
    ["a start that is no number", { startedAt: "now" }],
    ["an end that is none", { endedAt: undefined }],
    ["no time of the list", { asOf: Number.NaN }],
  ])("leaves out an entry with %s, and no other", (_, patch) => {
    expect(jobsOf({ jobs: [{ ...job(), ...patch }, job({ jobId: idOf(1) })] }).map((j) => j.jobId)).toEqual([idOf(1)]);
  });

  it.each<Record<string, unknown>>([{ done: 6, total: 5 }, { done: 1.5, total: 5 }, { done: 1 }, { done: 0, total: 0 }, { done: "1", total: "5" }, { tests: true }, { name: 4 }, { name: "  " }, { quietSince: -1 }, { failed: "yes" }, { stoppedBy: 1 }, { silent: 1 }, { waits: 1 }, { notStarted: 1 }, { notes: "sleeps" }, { from: "dev2" }])(
    "leaves out a field that is wrong: %j",
    (patch) => {
      const [only] = jobsOf({ jobs: [{ ...job({ name: undefined }), ...patch }] });
      expect(only).toEqual(job({ name: undefined }));
      expect(said(only!)).toBe("A program, 14 min");
    },
  );
});

describe("an output that grows", () => {
  const MAX = 256 * 1024;
  const part = (from: number, text: string, patch: Partial<JobOutput> = {}): JobOutput => ({ job: job(), from, to: from + text.length, size: from + text.length, text, ...patch });
  const merged = (list: Array<[JobOutput, number | null]>, max = MAX) => list.reduce<ShownOutput | null>((s, [a, asked]) => mergeOutput(s, a, asked, max), null)!;

  it("is joined where the last answer ended", () => {
    const s = merged([[part(0, "one\n"), null], [part(4, "two\n"), 4], [part(8, "three\n"), 8]]);
    expect(outputText(s)).toBe("one\ntwo\nthree\n");
    expect(s).toMatchObject({ to: 14, size: 14, kept: false });
  });

  it("has a line that was not whole once, longer or rewritten", () => {
    expect(outputText(merged([[part(0, "one\ntw"), null], [part(4, "two\nthr"), 6], [part(8, "three\n"), 11]]))).toBe("one\ntwo\nthree\n");
    // "\r10%" and "\r20%": the machine gives a line as it is now, from where its last state began.
    const s = merged([[part(0, "epoch\n10%", { to: 10 }), null], [part(7, "20%", { to: 14 }), 10], [part(11, "30%\nend\n", { to: 19 }), 14]]);
    expect(outputText(s)).toBe("epoch\n30%\nend\n");
  });

  it("has no byte twice when answers come doubled, late or out of order", () => {
    const [a, b, c] = [part(0, "one\n"), part(4, "two\n"), part(8, "three\n")];
    const whole = "one\ntwo\nthree\n";
    expect(outputText(merged([[a, null], [a, null], [b, 4], [b, 4], [a, null], [c, 8], [b, 4]]))).toBe(whole);
    expect(outputText(merged([[c, 8], [a, null], [b, 4]]))).toBe(whole);
    expect(outputText(merged([[c, 8], [b, 4], [a, null]]))).toBe(whole);
    // The same question twice, and the output grew in between.
    const more = part(4, "two\nthree\n");
    expect(outputText(merged([[a, null], [b, 4], [more, 4]]))).toBe(whole);
    expect(outputText(merged([[a, null], [more, 4], [b, 4]]))).toBe(whole);
  });

  it("leaves out what covers a part by half, and the next question brings it", () => {
    const first = merged([[part(0, "one\ntwo\n"), null]]);
    const half = mergeOutput(first, part(4, "two\nthree\n"), null, MAX);
    expect(outputText(half)).toBe("one\ntwo\n");
    expect(half).toMatchObject({ to: 8, size: 14 });
    expect(outputText(mergeOutput(half, part(8, "three\n"), half.to, MAX))).toBe("one\ntwo\nthree\n");
    // The other side: what is shown is newer.
    expect(outputText(merged([[part(8, "three\n"), null], [part(4, "two\nth"), 4]]))).toBe("[Lunafold: bytes 0 to 8 are left out here.]\nthree\n");
  });

  it("names a gap in one line, until it is filled", () => {
    const gap = merged([[part(0, "one"), null], [part(8, "three\n"), 8]]);
    expect(outputText(gap)).toBe("one\n[Lunafold: bytes 3 to 8 are left out here.]\nthree\n");
    expect(outputText(mergeOutput(gap, part(3, "\ntwo\n"), 3, MAX))).toBe("one\ntwo\nthree\n");
  });

  it("takes the end that the hub kept, and names what went with the part under it", () => {
    const s = merged([[part(0, "one\n"), null], [part(4, "two\nthr"), 4], [part(8, "three\nfour\n", { kept: true }), 11]]);
    expect(outputText(s)).toBe("one\n[Lunafold: bytes 4 to 8 are left out here.]\nthree\nfour\n");
    expect(s.kept).toBe(true);
  });

  it("joins every way to cut an output into answers, in every order of two", () => {
    const all = "epoch 1\nloss 0.5\nepoch 2\nloss 0.25\ndone\n";
    const start = (at: number) => all.lastIndexOf("\n", at - 1) + 1;
    for (let i = 1; i < all.length; i++) {
      for (let j = i; j <= all.length; j++) {
        const answers: Array<[JobOutput, number | null]> = [[part(0, all.slice(0, i)), null], [part(start(i), all.slice(start(i), j)), i], [part(start(j), all.slice(start(j))), j]];
        expect(outputText(merged(answers))).toBe(all);
        // The second comes last: what it says is there already.
        const late = merged([answers[0]!, [part(start(i), all.slice(start(i))), i], answers[1]!]);
        expect(outputText(late)).toBe(all);
      }
    }
  });

  it("keeps the newest part of a long output", () => {
    const line = `${"x".repeat(1023)}\n`;
    let s: ShownOutput | null = null;
    for (let i = 0; i < 40; i++) s = mergeOutput(s, part(i * 16_384, line.repeat(16)), s?.to ?? null, MAX);
    expect(s!.parts).toHaveLength(16);
    expect(s!.parts.reduce((n, p) => n + p.text.length, 0)).toBe(MAX);
    expect(outputText(s!).startsWith(`[Lunafold: bytes 0 to ${24 * 16_384} are left out here.]\nx`)).toBe(true);
    // An old answer that comes again takes no room from the new ones.
    expect(outputText(mergeOutput(s, part(0, line.repeat(16)), 0, MAX))).toBe(outputText(s!));
    expect(outputText(merged([[part(0, "too long\n"), null]], 3))).toBe("too long\n");
  });

  it("starts anew for another job, and takes nothing from an answer that is none", () => {
    const s = merged([[part(0, "one\n"), null]]);
    expect(outputText(mergeOutput(s, part(0, "other\n", { job: job({ jobId: idOf(9) }) }), null, MAX))).toBe("other\n");
    for (const bad of [{ from: Number.NaN }, { from: -1 }, { to: 2, from: 3 }, { to: "9" }, { text: null }, { size: Number.NaN, text: 4 }]) {
      expect(mergeOutput(s, { ...part(4, "two\n"), size: 4, ...bad } as JobOutput, 4, MAX)).toEqual(s);
    }
    expect(outputText(mergeOutput(null, part(0, ""), null, MAX))).toBe("");
  });

  it("does not let a job run again because an answer came late", () => {
    const over = part(4, "two\n", { job: ended(MIN, { asOf: NOW }) });
    expect(runs(merged([[part(0, "one\n"), null], [over, 4], [part(0, "one\n", { job: job({ asOf: NOW + 5 }) }), null]]).job)).toBe(false);
    expect(merged([[part(0, "one\n", { job: job({ asOf: NOW, done: 2, total: 5 }) }), null], [part(0, "one\n", { job: job({ asOf: NOW - 5, done: 1, total: 5 }) }), null]]).job.done).toBe(2);
  });
});
