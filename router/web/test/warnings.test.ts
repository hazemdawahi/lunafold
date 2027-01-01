import { describe, expect, it } from "vitest";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import { warningSamples } from "../e2e/mock/warnings.ts";
import { UNSAFE_PATH_RULES, WARNING_CODES, type DeploymentStatus, type JsonObject, type Warning, type WarningCode } from "../src/contract.ts";
import { freeDayWords } from "../src/lib/format.ts";
import { app } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { placeWarnings, WARNING_PLACES } from "../src/state/warnings.ts";
import { WARNING_WORDS, warningLine, warningWords } from "../src/state/warningWords.ts";
import { awake, byId, device, LAPTOP, NS, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";

// Every warning of the hub has one place and words of its own (contracts/DECISIONS.md D-414, files-api.md §3.2).

const NOW = 1_797_431_405_000;
const sessions = byId(session({ sessionId: "s1" }));

/** One of each code, as the mock hub sends them to the browser tests (e2e/mock/warnings.ts). */
const SAMPLES = warningSamples({ spaceId: NS, sessionId: "s1", computerId: LAPTOP, serverId: SERVER, now: NOW });
/** A code of a newer hub has no sample: it comes without details, from the server. */
const warning = (code: WarningCode, patch: Partial<Warning> = {}): Warning => ({ code, message: `The hub's words for it (${code}).`, details: null, deviceId: SERVER, ...(SAMPLES[code] as Warning | undefined), ...patch });

function place(list: Warning[], patch: Partial<DeploymentStatus> = {}, known = sessions) {
  const s = status({ warnings: list, spaces: [{ ...status().spaces[0]!, spaceId: NS }], ...patch });
  return placeWarnings(s, { machines: machinesOf(s, known), sessions: known, now: NOW });
}

describe("the place of a warning", () => {
  it("is one for each code: Home, a machine, the hub, a folder, a project, a session or Settings", () => {
    expect(Object.keys(WARNING_PLACES).sort()).toEqual([...WARNING_CODES].sort());
    expect(Object.keys(WARNING_WORDS).sort()).toEqual([...WARNING_CODES].sort());
    const placed = place(WARNING_CODES.map((c) => warning(c)));
    expect(placed).toHaveLength(WARNING_CODES.length);
    const at = (kind: string, group?: string) => placed.filter((p) => p.place.at === kind && (!group || (p.place as { group?: string }).group === group)).map((p) => p.warning.code).sort();
    expect(at("needs")).toEqual(["agent_auth_failed", "app_password_exposed", "auth_failures_high", "change_not_used", "lease_lost_edits", "multiple_credentials", "project_file_contains_secret", "protected_change_pending", "settings_contains_secret"]);
    expect(at("machine", "line")).toEqual(["duplicate_instance", "git_locked", "hooks_disabled", "invalid_name", "machine_setup_failed", "machine_setup_slow", "start_key_failed", "stays_on_server", "trees_not_persistent", "unsafe_path", "values_not_written"]);
    expect(at("machine", "tools")).toEqual(["agent_login_expiring", "agent_token_expiring", "api_key_billing", "claude_version_skew", "config_files_skipped", "mirror_unavailable", "setup_conflict", "setup_held", "tool_install_failed"]);
    expect([at("hub"), at("folder"), at("project"), at("session"), at("settings")]).toEqual([["cleanup_failing", "free_plan_quota", "storage_over_budget"], ["delete_kept"], ["conflict_branch", "gitdir_outside_space", "projects_too_many"], ["session_large"], ["bic_blocked", "security_event"]]);
    expect(new Set(placed.map((p) => p.key)).size).toBe(placed.length);
  });

  it("moves with what the details say: a full disk and another image need the owner, and a session's own branch is the session's", () => {
    const of = (w: Warning) => place([w])[0]!.place;
    expect(of(warning("unsafe_path", { details: { path: "a", rule: "disk_full", count: 3 } }))).toEqual({ at: "needs" });
    expect(of(warning("security_event", { details: { event: "machine_image_mismatch" } }))).toEqual({ at: "needs" });
    for (const reason of ["replaced", "not_compared"]) expect(of(warning("change_not_used", { details: { reason } }))).toEqual({ at: "machine", id: SERVER, group: "line" });
    expect(of(warning("conflict_branch", { details: { sessionId: "s1", path: "x" } }))).toEqual({ at: "session", id: "s1", part: "screen" });
    // The hub names the device in the details: it is that machine's line.
    expect(of(warning("duplicate_instance"))).toEqual({ at: "machine", id: LAPTOP, group: "line" });
  });

  it("falls back to the machine, then to the hub, when its own place is gone: none is lost", () => {
    const gone = [warning("session_large", { details: { sessionId: "old" } }), warning("delete_kept", { details: { spaceId: "spc_gone", path: "x" } }), warning("gitdir_outside_space", { details: { spaceId: "spc_gone", path: "x/.git" } })];
    expect(place(gone).map((p) => p.place)).toEqual(gone.map(() => ({ at: "machine", id: SERVER, group: "line" })));
    expect(place(gone, { devices: [device()] }).map((p) => p.place.at)).toEqual(["hub", "hub", "hub"]);
    // A code of a newer hub, too.
    expect(place([warning("brand_new" as never, { details: null })])[0]!.place).toEqual({ at: "machine", id: SERVER, group: "line" });
  });

  it("is never the first of several servers for a warning that names none, and its own for one that does", () => {
    const [a, b] = [power({ provider: "own", deviceId: SERVER }), power({ provider: "own", deviceId: "dev_b" })];
    const two = { devices: [device(), serverDevice(), serverDevice({ deviceId: "dev_b", name: "gpu-box" })], machine: a, machines: [a, b] };
    const slow = (details: Warning["details"]) => ({ ...warning("machine_setup_slow"), deviceId: null, details });
    expect(place([slow(null)], { machine: a, machines: [a] })[0]!.place).toEqual({ at: "machine", id: SERVER, group: "line" });
    expect(place([slow(null)], two)[0]!.place).toEqual({ at: "hub" });
    const placed = place([slow({ deviceId: "dev_b", name: "gpu-box" }), slow({ deviceId: SERVER, name: "build-box" })], two);
    expect(placed.map((p) => p.place)).toEqual(["dev_b", SERVER].map((id) => ({ at: "machine", id, group: "line" })));
    expect(new Set(placed.map((p) => p.key)).size).toBe(2);
  });

  it("covers what an agent on a machine reports about itself, once", () => {
    const own = serverDevice({ agents: [{ agent: "claude", warnings: ["agent_auth_failed", "api_key_billing"] }] as never });
    const placed = place([warning("agent_auth_failed")], { devices: [device(), own] });
    expect(placed.map((p) => [p.warning.code, p.place.at])).toEqual([
      ["agent_auth_failed", "needs"],
      ["api_key_billing", "machine"],
    ]);
  });
});

describe("the words of a warning", () => {
  it("name no code and no machine by its kind, and say something for every code", () => {
    for (const p of place(WARNING_CODES.map((c) => warning(c)))) {
      const words = warningWords(p);
      const text = `${warningLine(words)} ${(words.links ?? []).map((l) => l.label).join(" ")}`;
      expect([p.warning.code, text]).not.toEqual([p.warning.code, expect.stringMatching(/[a-z]_[a-z]|laptop|cloud machine|router|bucket|durable object|quota|\bspace\b|undefined|null|NaN/i)]);
      expect(words.title.length, p.warning.code).toBeGreaterThan(10);
      expect(words.title, p.warning.code).not.toMatch(/\.$/);
    }
  });

  // files-api.md §3.2: a rule without a sentence would say that the name is wrong, which is true of none of them.
  it("say why a file is not on a machine, for every reason of the contract", () => {
    const say = (details: JsonObject) => warningLine(warningWords(place([warning("unsafe_path", { details })])[0]!));
    const OTHER = "a/b.txt is not on build-box: its name or a link above it cannot be used there.";
    expect(say({ path: "a/b.txt" })).toBe(OTHER);
    expect(UNSAFE_PATH_RULES.filter((rule) => say({ path: "a/b.txt", rule }) === OTHER), "it has no path").toEqual(["refused_folder"]);
    expect(say({ rule: "refused_folder" })).toBe("A linked folder does not sync on build-box. Run `lunafold doctor` there: it says why.");
    expect(say({ path: "a/b.txt", rule: "not_syncable" }), "it is there").toBe("a/b.txt on build-box does not sync. It is no ordinary file there, or a cloud such as OneDrive keeps it.");
    expect(say({ path: "a/b.txt", rule: "git_locked" })).toBe("a/b.txt is not on build-box: Git is busy there.");
  });

  it("a computer whose key was copied has the two ways out of lunafold status", () => {
    const say = (name: string) => warningWords(place([warning("duplicate_instance")], { devices: [device({ name }), serverDevice()] })[0]!);
    const ways = (name: string, typed: string) => ({ title: `Another computer had the same key as ${name}`, text: `It was stopped. Is it yours? Type there: \`npx lunafold\`. Not yours? Type on another computer: \`lunafold remove ${typed}\`, then on ${name}: \`npx lunafold\`.` });
    expect(say("My Mac")).toEqual(ways("My Mac", '"My Mac"'));
    expect(say("$(id)"), "no shell runs a name").toEqual(ways("$(id)", LAPTOP));
  });

  it("say which machine, which file and how much", () => {
    const say = (w: Warning) => warningLine(warningWords(place([w])[0]!));
    expect(say(warning("agent_auth_failed"))).toBe("Claude's sign-in on build-box was refused. On your computer, run `lunafold agent login claude --on user@server`.");
    // A computer asks for it itself.
    expect(say(warning("agent_auth_failed", { deviceId: LAPTOP }))).toBe("Claude's sign-in on Studio MacBook was refused. Run `claude` there and sign in.");
    expect(say(warning("free_plan_quota"))).toBe(`80% of Cloudflare's free day is used. The next one starts ${freeDayWords(null, NOW)}. If this one is used up before that, your hub rests until then, and new work waits on your machines.`);
    // The hub's own day is over: no "if", and nothing for the owner to do.
    for (const percent of [100, 104]) {
      expect(say(warning("free_plan_quota", { details: { percent, quota: "doRequestsPerDay" } }))).toBe(
        `Cloudflare's free day is used up. The next one starts ${freeDayWords(null, NOW)}. Until then your hub takes nothing new. Changes wait on your machines and go up by themselves.`,
      );
    }
    expect(say(warning("free_plan_quota", { details: { percent: 99 } }))).toContain("99% of Cloudflare's free day is used. ");
    // Every reason of state.md §18.13 has words, and the machine's own line stands below.
    const unused = (reason: string) => warningWords(place([warning("change_not_used", { message: "The line.", details: { reason, deviceName: "gpu-box" } })])[0]!);
    const reasons = ["format", "unsigned", "content", "signature", "unknown_writer", "not_allowed", "list", "older", "replaced", "behind", "not_compared", "deletes", "opened"];
    expect(new Set(reasons.map((r) => unused(r).title)).size).toBe(reasons.length - 2);
    for (const r of reasons) expect([r, unused(r).detail]).toEqual([r, "The line."]);
    expect(unused("not_allowed").title).toBe("gpu-box changed files that it may not change");
    // Each alarm says what comes next, or that nothing has to. A held delete says it in the machine's own line: a server has no yes.
    expect(reasons.filter((r) => unused(r).text === undefined)).toEqual(["replaced", "deletes"]);
    expect(unused("deletes").title).toBe("A big delete waits on build-box");
    expect(unused("format").text).toBe("Type `npx lunafold` there, or for a server `npx lunafold add user@server` on a computer.");
    expect(unused("unsigned").text).toBe("They were not used. If this comes again, change the password of your Cloudflare account.");
    expect(say(warning("git_locked"))).toBe("Git is busy in shop, so its changes wait.");
    expect(say(warning("unsafe_path", { details: { path: "a", rule: "disk_full", count: 1 } }))).toBe("The disk of build-box is full. 1 file waits for room there.");
    // A database that a program has open waits as a whole; any other file has the words it had.
    const inUse = (more: object) => say(warning("unsafe_path", { details: { path: "shop/app.db", rule: "in_use", ...more } }));
    expect(inUse({ database: true })).toBe("shop/app.db is in use on build-box. It syncs when the program closes it.");
    // One whose other file is missing at the hub, or is of another version.
    expect(inUse({ database: true, rule: "half" })).toBe("shop/app.db waits on build-box. Your hub does not have both files of this database in one version. It goes on by itself when it has. If it does not, change something in the database on the computer that used it last.");
    expect(inUse({})).toBe("shop/app.db is not on build-box: another program has it open there. Close it, and it comes.");
    // A worktree whose branch another machine took, and two that moved one branch.
    const branch = (more: object) => say(warning("conflict_branch", { details: { spaceId: NS, path: "shop/.git/refs/heads/fix/login", conflictRef: "refs/heads/fix/login-from-build-box-ab12cd34", ...more } }));
    expect(branch({ worktree: "login" })).toBe("Another machine took over the branch fix/login. The worktree login on build-box goes on as fix/login-from-build-box-ab12cd34.");
    expect(branch({})).toBe("Two machines moved a git branch at once. Both are kept.");
    // One code, three reasons: only for a name does another name help.
    const unsent = (path: string, rule: string) => say(warning("invalid_name", { details: { path, rule } }));
    expect(unsent("shop/a:b.txt", "segment")).toBe("The name shop/a:b.txt cannot sync. Give it another name, and it syncs.");
    expect(unsent("data/all.tar", "maxFileBytes")).toBe("data/all.tar is too big to sync. A file can have up to 5 GB.");
    const noRoom = (more: object) => say(warning("invalid_name", { details: { path: "p1/film.mp4", rule: "no_room", bytes: 5e9, limit: 4e9, ...more } }));
    expect(noRoom({ limit: 9e9 })).toBe("Your hub has no room for p1/film.mp4 from build-box. It has 5 GB. The hub holds up to 9 GB. Make room, or add a card at Cloudflare for more. To leave it out, add a line to .lunafoldignore.");
    expect(noRoom({})).toBe("Your hub has no room for p1/film.mp4 from build-box. It has 5 GB. The hub holds up to 4 GB. Add a card at Cloudflare for more. To leave it out, add a line to .lunafoldignore.");
    expect(noRoom({ path: "p1/.git", project: "p1" })).toContain("Your hub has no room for the newest commits of p1 from build-box. ");
    const pack = { path: "p1/.git/objects/pack/pack-1.pack", rule: "maxFileBytes", project: "p1" };
    expect(say(warning("invalid_name", { details: pack }))).toBe("p1/.git/objects/pack/pack-1.pack is too big to sync. A file can have up to 5 GB. Run `git repack -adk --max-pack-size=4g` in p1, then its commits go. To leave them out, add its .git folder to .lunafoldignore.");
    expect(unsent("p1/.git/lfs/objects/ab/cd/abcd", "maxFileBytes")).toBe("p1/.git/lfs/objects/ab/cd/abcd is too big to sync. A file can have up to 5 GB. The commits go on without it.");
    expect(unsent("p1/run.log", "not_whole")).toBe("p1/run.log is only on build-box. It changes each time that it is about to go up. Close the program that writes it, then it goes.");
    expect(unsent("p1/.git/refs/heads/main", "commits_left_out")).toBe("The branch main of p1 is only on build-box. A line in .lunafoldignore leaves its commits out. Take that line away, or leave out the whole .git folder.");
    expect(say(warning("unsafe_path", { details: { path: "p1/a.bin", rule: "newer_elsewhere" } }))).toBe("p1/a.bin is not on build-box: the newest one is only on another machine, where Lunafold needs an update. If that machine is gone, save the file again on build-box.");
    const twin = { path: "shop/.git/refs/heads/fix", rule: "case_conflict", existing: "shop/.git/refs/heads/Fix" };
    expect(say(warning("invalid_name", { details: twin }))).toBe("The branch fix of shop is only on build-box. Your hub has the branch Fix of shop, and only capital letters tell the two apart. Rename one of them.");
    expect(unsent("shop/.git/refs/tags/v1", "commit_missing")).toBe("The tag v1 of shop is only on build-box. The commit that it names is gone. Delete it, or bring the commit back.");
    expect(unsent(".claude/settings.json", "invalid_json")).toBe(".claude/settings.json is not valid JSON. The file does not sync until you repair it on build-box.");
    expect(unsent("train/data/pg", "database")).toBe("The database in train/data/pg stays on build-box. Copy a dump of it to have it on your other machines.");
    expect(unsent("train/data/runs.db", "database_open")).toBe("train/data/runs.db waits on build-box. It syncs once the program that wrote it has closed it.");
    expect(unsent("train/data/a.bin", "unreadable")).toBe("Lunafold may not read train/data/a.bin on build-box, so it does not sync.");
    const stays = (reason: string) => say(warning("values_not_written", { details: { path: "shop/.env", reason } }));
    expect(stays("tracked")).toBe("The values of shop/.env are not on build-box. Git tracks this file there. Take it out of git, and its values come.");
    expect(stays("link")).toContain("This file is a link there, or has a second name. Delete it there, and its values come.");
    expect(stays("too_large")).toContain("This file is too large there. Delete it there, and its values come.");
    expect(stays("failed")).toContain("The disk there may be full. It tries again by itself.");
    // What a job wrote beside its project and stays on the server.
    const beside = (details: Warning["details"]) => say(warning("stays_on_server", { details }));
    const taken = "build-box has its own runs/lib. That name is taken in your folder, so this one stays on build-box. Give it another name there.";
    expect(beside({ path: "runs/lib", reason: "taken" })).toBe(taken);
    expect(beside({ path: "runs/lib", reason: "taken", from: "old/lib" }), "a job moved it there").toBe(`${taken} Until then, old/lib stays as it is in your folder.`);
    expect(beside({ path: "runs/lib", reason: "no_room" })).toBe("build-box has no room for more files beside its projects, so new ones stay there. Put them into one folder, or into a project.");
    expect(say(warning("security_event"))).toBe("A passkey was added: iPhone.");
    const answered = (yes: boolean) => say(warning("security_event", { deviceId: null, details: { event: "add_answered", yes, name: "fsn1" } }));
    expect([answered(true), answered(false)]).toEqual(["A new server was let in: fsn1.", "A new server was not let in: fsn1."]);
    // Who let a new server in: a computer, or the owner himself with a line.
    const added = (by?: string) => say(warning("security_event", { deviceId: null, details: { event: "machine_enrolled", deviceId: SERVER, ...(by && { by }) } }));
    expect([added(LAPTOP), added(), added("dev_gone")]).toEqual(["A server was added by Studio MacBook: build-box.", "A server was added: build-box.", "A server was added: build-box."]);
    // One about a machine has only its id: the machine's name stands there.
    expect(say(warning("security_event", { deviceId: null, details: { event: "seal_key_changed", deviceId: SERVER } }))).toBe("A server has a new key for your .env files: build-box.");
    // The page erases versions only where it changes files (contracts/launch.md §1).
    const open = { label: "Open the file", href: `#/file/${NS}?path=shop%2F.mcp.json` };
    for (const [list, links] of [[awake, [open, { label: "Erase old versions", href: `#/deleted/${NS}` }]], [undefined, [open]]] as const) {
      app.set({ status: { ...status(), awake: list } as DeploymentStatus });
      expect(warningWords(place([warning("project_file_contains_secret")])[0]!)).toMatchObject({ title: "A password is in shop/.mcp.json", links });
    }
    app.set({ status: null });
  });

  it("show a code of a newer hub by the hub's own message", () => {
    const [p] = place([warning("brand_new" as never, { message: "Something new happened." })]);
    expect(warningLine(warningWords(p!))).toBe("Something new happened.");
    expect(warningWords(place([warning("brand_new" as never, { message: "" })])[0]!).title).not.toContain("brand_new");
  });

  const nbsp = String.fromCharCode(160);
  it("show a failing cleanup with its reason, its count, its first failure and the next try", () => {
    const words = warningWords(place([warning("cleanup_failing")])[0]!);
    // A number and its unit are joined by a no-break space.
    expect(words).toEqual({ title: "Your hub's cleanup keeps failing", text: `4${nbsp}failures in a row, the first 2${nbsp}h ago · next try in 8${nbsp}min`, detail: "R2 list: 500" });
  });

  it("give the reason of a failing cleanup from the message where the details have none", () => {
    const [p] = place([warning("cleanup_failing", { message: "The cleanup keeps failing while removing unused data: R2 list: 500", details: { part: "gc", failures: 3 } })]);
    expect(warningWords(p!).detail).toBe("The cleanup keeps failing while removing unused data: R2 list: 500");
  });

  it("say that Cloudflare's storage does not answer only where the hub goes on without it, and need the owner there", () => {
    const failing = (part: string, storage?: DeploymentStatus["storage"]) => place([warning("cleanup_failing", { details: { part, failures: 3 } })], { storage })[0]!;
    const both = { kind: "r2", usedBytes: 1, own: true } as const;
    for (const part of ["gc", "move"]) {
      const p = failing(part, both);
      expect([part, p.place, warningWords(p)]).toEqual([
        part,
        { at: "needs" },
        {
          title: "Cloudflare's storage does not answer",
          text: "Your newest work goes on. If this stays, look at your payment method at Cloudflare.",
          links: [{ label: "Open Cloudflare's billing page", href: "https://dash.cloudflare.com/?to=/:account/billing" }],
        },
      ]);
    }
    // Another part, a hub with a bucket alone, one without a bucket, one that says nothing of it.
    for (const p of [failing("prune", both), failing("gc", { kind: "r2", usedBytes: 1 }), failing("gc", { kind: "do", usedBytes: 1 }), failing("gc")]) {
      expect([p.place, warningWords(p).title]).toEqual([{ at: "hub" }, "Your hub's cleanup keeps failing"]);
    }
  });

  it("need the owner when the hub's own database fills up, and not for a share of his storage limit", () => {
    const over = (limitName: string) => place([warning("storage_over_budget", { details: { limitName, percent: 85 } })])[0]!;
    expect([over("doStorage").place, over("storageBudgetBytes").place]).toEqual([{ at: "needs" }, { at: "hub" }]);
    expect(warningLine(warningWords(over("storageBudgetBytes")))).toBe("85% of your storage limit is used. Earlier versions of files make room first.");
  });

  it("tell of a password to change it too, as an erased version can stay at Cloudflare", () => {
    for (const code of ["settings_contains_secret", "project_file_contains_secret"] as const) expect(warningLine(warningWords(place([warning(code)])[0]!)), code).toMatch(/change the password/i);
  });

  it("show the example of the contract in the app's words", () => {
    const [p] = place((statusExample as unknown as DeploymentStatus).warnings);
    expect(p!.place).toEqual({ at: "hub" });
    expect(warningWords(p!).title).toBe("Cloudflare's free day is almost used up");
  });
});
