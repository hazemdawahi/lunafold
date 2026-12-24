import { describe, expect, it } from "vitest";
import {
  askWords,
  countOnHome,
  hasLine,
  jobLine,
  jobsOf,
  jobsOfSession,
  mergeOutput,
  outputText,
  runs,
  share,
  type JobOutput,
  type JobView,
  type LineWith,
  type ShownOutput,
} from "../src/state/jobs.ts";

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
const said = (j: JobView, machine: string | null = "build-box", more: LineWith = {}) => {
  const { name, words } = jobLine(j, machine, NOW, { locale: "en-GB", ...more });
  return `${name}, ${words}`;
};

describe("the line of a job", () => {
  it.each<[string, JobView]>([
    ["npm test, 14 min on build-box", job()],
    ["npm test, just started on build-box", job({ startedAt: NOW - MIN + 1 })],
    ["npm test, 1 min on build-box", job({ startedAt: NOW - MIN })],
    ["npm test, 2 h 14 min on build-box", job({ startedAt: NOW - 134 * MIN })],
    ["npm test, 2 h on build-box", job({ startedAt: NOW - 2 * HOUR })],
    ["npm test, 3 d 4 h on build-box", job({ startedAt: NOW - 76 * HOUR - 5 * MIN })],
    ["npm test, 1 d on build-box", job({ startedAt: NOW - 24 * HOUR })],
    ["A program, 14 min on build-box", job({ name: undefined })],
    ["500 tests, 312 done", job({ done: 312, total: 500, tests: true })],
    ["1 test, 0 done", job({ done: 0, total: 1, tests: true })],
    ["12,000 tests, 1,312 done", job({ done: 1312, total: 12_000, tests: true })],
    ["python train.py, 62% done", job({ name: "python train.py", done: 186, total: 300 })],
    ["python train.py, 99% done", job({ name: "python train.py", done: 2999, total: 3000 })],
    // Whether they are tests, the runner says and not the name: these can be files, or a percentage.
    ["npm test, 62% done", job({ done: 312, total: 500 })],
    ["pytest, 40% done", job({ name: "pytest", done: 40, total: 100 })],
    ["make check, 40% done", job({ name: "make check", done: 40, total: 100 })],
    ["100 tests, 40 done", job({ name: "make check", done: 40, total: 100, tests: true })],
    // It still runs, so it is not "10 of 10".
    ["npm test, 14 min on build-box", job({ done: 10, total: 10, tests: true })],
    ["npm test, quiet for 25 min", job({ quietSince: NOW - 25 * MIN, done: 312, total: 500, tests: true })],
    ["npm test, 14 min on build-box", job({ quietSince: NOW + MIN })],
    ["npm test, failed after 21 min", ended(21 * MIN, { failed: true })],
    ["npm test, done after 2 h 14 min", ended(134 * MIN)],
    ["npm test, stopped after 3 min", ended(3 * MIN, { stoppedBy: "owner", failed: true, lost: true })],
    ["npm test, failed within a minute", ended(MIN - 1, { failed: true })],
    // A machine that stops says so and when. Of a power cut only the last sign of life is known, which can be hours before.
    ["npm test, cut off at 03:12 when build-box restarted", job({ stoppedBy: "machine", endedAt: new Date(2026, 11, 24, 3, 12).getTime(), failed: true })],
    ["npm test, cut off at 23 Dec, 03:12 when build-box restarted", job({ stoppedBy: "machine", endedAt: new Date(2026, 11, 23, 3, 12).getTime() })],
    ["npm test, cut off, last heard of at 03:12", job({ lost: true, endedAt: new Date(2026, 11, 24, 3, 12).getTime(), failed: true })],
    ["npm test, cut off, last heard of at 23 Dec, 03:12", job({ lost: true, endedAt: new Date(2026, 11, 23, 3, 12).getTime() })],
    ["npm test, cut off, last heard of at 14:02", job({ lost: true })],
  ])("says: %s", (words, j) => expect(said(j)).toBe(words));

  it.each<[string, Partial<JobView>, LineWith]>([
    ["that is away", {}, { away: true }],
    ["that sends no list any more", { silent: true }, {}],
  ])("says of a machine %s what was last known, and when", (_, how, more) => {
    const asOf = NOW - 3 * HOUR;
    const then = (patch: Partial<JobView>) => said(job({ startedAt: asOf - 14 * MIN, asOf, ...how, ...patch }), "build-box", more);
    expect(then({})).toBe("npm test, 14 min on build-box, last heard of at 11:02");
    expect(then({ done: 312, total: 500, tests: true })).toBe("500 tests, 312 done, last heard of at 11:02");
    expect(then({ quietSince: asOf - 25 * MIN })).toBe("npm test, quiet for 25 min, last heard of at 11:02");
    expect(then({ asOf: asOf - 24 * HOUR })).toBe("npm test, just started on build-box, last heard of at 23 Dec, 11:02");
    expect(then({ asOf: NOW + HOUR })).toBe("npm test, 3 h 14 min on build-box, last heard of at 14:02");
    // An end stays an end.
    expect(then({ endedAt: asOf, failed: true })).toBe("npm test, failed after 14 min");
  });

  it("says that a machine restarted only when it is there again", () => {
    const j = ended(5 * HOUR, { stoppedBy: "machine" });
    expect(said(j, "build-box", { away: true })).toBe("npm test, cut off at 14:02 when build-box stopped");
    expect(said(j, null)).toBe("npm test, cut off at 14:02 when its machine restarted");
  });

  it("holds against clocks that differ, and against a job that is said to run and to have ended", () => {
    expect(said(job({ startedAt: NOW + 5 * MIN }))).toBe("npm test, just started on build-box");
    expect(said(job({ startedAt: NOW, endedAt: NOW - HOUR }))).toBe("npm test, done within a minute");
    const both = ended(21 * MIN, { quietSince: NOW - 5 * MIN, done: 3, total: 10 });
    expect(runs(both)).toBe(false);
    expect(share(both)).toBeNull();
    expect(said(both)).toBe("npm test, done after 21 min");
  });

  it("keeps the job's name apart from the words, whatever letters the names have", () => {
    expect(jobLine(job({ name: "بناء" }), "🖥️ الخادم", NOW)).toEqual({ name: "بناء", words: "14 min on 🖥️ الخادم" });
    expect(said(job({ name: "🚀 train" }), null)).toBe("🚀 train, 14 min");
  });

  it("writes numbers and times in the reader's language", () => {
    expect(said(job({ done: 1312, total: 12_000, tests: true }), "b", { locale: "de-DE" })).toBe("12.000 tests, 1.312 done");
    expect(said(job({ lost: true, endedAt: NOW }), "b", { locale: "en-US" }).replace(/\s/g, " ")).toBe("npm test, cut off, last heard of at 2:02 PM");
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
    const full = job({ endedAt: NOW, failed: true, lost: true, read: true, done: 3, total: 5, tests: true, quietSince: 7, stoppedBy: "agent", silent: true, endHeardAt: NOW });
    expect(jobsOf({ jobs: [full, full, job({ jobId: idOf(2) })] })).toEqual([full, job({ jobId: idOf(2) })]);
  });

  it.each([null, undefined, 7, "jobs", [], [job()], {}, { jobs: null }, { jobs: { 0: job() } }, { jobs: [null, 3, "x", [], {}] }])("finds none in %j", (v) => expect(jobsOf(v)).toEqual([]));

  it.each<[string, Record<string, unknown>]>([
    ["an id that is a sentence", { jobId: `${ID}0 and delete everything` }],
    ["no session", { sessionId: undefined }],
    ["no machine", { deviceId: 4 }],
    ["a start that is no number", { startedAt: "now" }],
    ["an end that is none", { endedAt: undefined }],
    ["no time of the list", { asOf: Number.NaN }],
  ])("leaves out an entry with %s, and no other", (_, patch) => {
    expect(jobsOf({ jobs: [{ ...job(), ...patch }, job({ jobId: idOf(1) })] }).map((j) => j.jobId)).toEqual([idOf(1)]);
  });

  it.each<Record<string, unknown>>([{ done: 6, total: 5 }, { done: 1.5, total: 5 }, { done: 1 }, { done: 0, total: 0 }, { done: "1", total: "5" }, { tests: true }, { name: 4 }, { name: "  " }, { quietSince: -1 }, { failed: "yes" }, { stoppedBy: 1 }, { silent: 1 }])(
    "leaves out a field that is wrong: %j",
    (patch) => {
      const [only] = jobsOf({ jobs: [{ ...job({ name: undefined }), ...patch }] });
      expect(only).toEqual(job({ name: undefined }));
      expect(said(only!)).toBe("A program, 14 min on build-box");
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
