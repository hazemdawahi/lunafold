// Every way that an add can go, as the owner sees it at 80 and at 50 columns. The files in transcripts/ are the saved
// screens: read them when words change. Waits are shown as lines here; on a terminal they go again.
import { afterAll, describe, expect, it } from "vitest";
import { type AddOptions, parseAdd } from "../../src/add/args.ts";
import { ENDS, OUTCOMES, STOPS } from "../../src/add/words.ts";
import { CODE, HUB, KEY, World } from "./world.ts";

interface Case {
  /** What is so, in a few words. */
  is: string;
  set?: (w: World) => void;
  options?: Partial<AddOptions>;
  /** Runs before, on the same server. */
  first?: { set?: (w: World) => void; options?: Partial<AddOptions> }[];
  status?: number;
}

/** Ctrl-C at the first thing of this kind that a run asks of the outside, or at the `n`th one. */
const stopAt = (w: World, what: string, n = 1): void => {
  let seen = 0;
  w.before = (now) => {
    if (now === what && ++seen === n) w.stop.abort();
  };
};
const facts = (more: Record<string, string>) => (w: World) => void Object.assign(w.server.facts, more);
/** A server where Lunafold runs already, as this hub knows it. */
const there = (w: World): void => {
  facts({ docker: "sudo", image: "yes", container: "running", files: "yes", volumes: "yes", version: "0.2.0", who: "connected", device: "dev_1" })(w);
  w.hub.server = { deviceId: "dev_1", name: "build-box", state: "ready" };
};
const recorded = (w: World): void => {
  w.record = { own: { mode: "ssh", host: "sam@build-box", deviceId: "dev_1", signIn: "confirmed" }, done: { machineSecrets: 1 } };
  w.server.signedIn = [{ agent: "claude", at: 0 }];
};
const yes = (w: World): void => void (w.answers = [""]);

const runs: Case[] = [
  { is: "a new server without Docker", set: yes },
  { is: "the same, and the owner wants to see every change first", set: (w) => void (w.answers = ["what?", "?", "ok"]) },
  { is: "a server where Docker runs: nobody is asked", set: facts({ docker: "ok", image: "no", container: "none", volumes: "no" }) },
  { is: "a server where Docker stands still", set: (w) => (facts({ docker: "stopped" })(w), yes(w)) },
  { is: "root at an IP address, and --yes", options: { address: "root@203.0.113.7", yes: true }, set: facts({ root: "yes" }) },
  { is: "a name of its own", options: { address: "root@203.0.113.7", name: "Build box 2" }, set: yes },
  {
    is: "ssh asks for a password",
    set: (w) => {
      w.server.door = "password";
      yes(w);
    },
  },
  { is: "sudo asks for a password", set: (w) => (facts({ root: "password", notes: "sudo_password" })(w), yes(w)) },
  { is: "sudo asks for a password, and Docker is there", set: facts({ root: "password", docker: "refused" }) },
  { is: "an API key from the environment", options: { key: true }, set: (w) => (yes(w), void (w.env.ANTHROPIC_API_KEY = KEY)) },
  {
    is: "an API key that is pasted, after a token of a sign-in",
    options: { key: true },
    set: (w) => void (w.answers = ["", "sk-ant-oat01-EXAMPLEtokenEXAMPLEtoken", KEY]),
  },
  { is: "nobody at the terminal, and --yes", options: { yes: true }, set: (w) => void (w.terminal = false) },
  { is: "the sign-in did not happen", set: (w) => (yes(w), void (w.signIns = [false])) },
  { is: "the same command again: the sign-in is left", first: [{ set: (w) => (yes(w), void (w.signIns = [false])) }] },
  { is: "the same command again: nothing is missing", first: [{ set: yes }] },
  { is: "a server that another computer added", set: there },
  { is: "an older Lunafold on the server", set: (w) => (there(w), recorded(w), facts({ container: "older", who: "", device: "" })(w)) },
  { is: "Lunafold there does not run", set: (w) => (there(w), recorded(w), facts({ container: "stopped", who: "", device: "" })(w), void (w.hub.server!.state = "offline")) },
  {
    is: "a server that another computer added, and sudo asks for a password there",
    set: (w) => {
      there(w);
      facts({ root: "password", docker: "refused", hub_there: HUB.slice(8) })(w);
      w.server.settings = { LUNAFOLD_ROUTER_URL: HUB };
    },
  },
  { is: "Lunafold runs there, and the hub does not have it any more", set: (w) => (there(w), void (w.hub.server = undefined)) },
  {
    is: "Lunafold runs there, and is on its way to the hub",
    set: (w) => {
      there(w);
      recorded(w);
      w.hub.server!.state = "starting";
      w.hub.takes = 20_000;
      w.hub.started(w.server);
    },
  },
  {
    is: "the owner installs Docker himself",
    set: (w) => {
      facts({ system: "Fedora 45", family: "fedora" })(w);
      let sleeps = 0;
      w.before = (what) => {
        if (what === "sleep" && ++sleeps === 5) facts({ docker: "sudo", image: "no", container: "none", volumes: "no" })(w);
      };
    },
  },
  {
    is: "the same, and that Docker needs a moment to start",
    set: (w) => {
      facts({ system: "Alpine Linux 3.25", family: "alpine" })(w);
      let sleeps = 0;
      w.before = (what) => {
        if (what !== "sleep") return;
        if (++sleeps === 3) w.server.facts.docker = "stopped";
        if (sleeps === 6) facts({ docker: "sudo", image: "no", container: "none", volumes: "no" })(w);
      };
    },
  },
  { is: "the owner says no when he is asked whether it gets his folder", status: 1, set: (w) => (yes(w), void (w.yes = false)) },
  { is: "the yes is there, and the server never heard of it", first: [{ set: (w) => (yes(w), stopAt(w, "trust")) }] },
  { is: "it speaks a newer form", status: 1, set: (w) => (yes(w), void (w.server.keys = '{"v":2}\n')) },
  { is: "it says no keys", status: 1, set: (w) => (yes(w), void (w.server.slow = 99)) },
  { is: "it does not take the yes", status: 1, set: (w) => (yes(w), void (w.server.noList = '{"ok":false,"reason":"form"}\n')) },
  { is: "it is added without files", set: (w) => (yes(w), void (w.files = false)) },
  { is: "another add is at work there: this one follows it", first: [{ set: (w) => (yes(w), stopAt(w, "line", 3)) }] },
  { is: "the connection breaks three times", set: (w) => (yes(w), void (w.server.cuts = [2, 4, 6]), void (w.server.away = 0)) },
  { is: "the computer slept in between", set: (w) => (yes(w), void (w.before = (what, n) => void (what === "line" && n > 12 && n < 14 && w.sleep()))) },
  { is: "a second server", set: (w) => (yes(w), void (w.hub.server = { deviceId: "dev_9", name: "attic", state: "ready" })) },
  { is: "a second server of the same name, while the first one is offline", set: (w) => (yes(w), void (w.hub.server = { deviceId: "dev_9", name: "build-box", state: "offline" })) },
  {
    is: "a hub that has no room for one more server",
    status: 1,
    set: (w) => (yes(w), void (w.hub.servers = Array.from({ length: 16 }, (_, n) => ({ deviceId: `dev_9${n}`, name: `attic ${n}`, state: "ready" as const })))),
  },
  { is: "the hub gives it another name", set: (w) => (yes(w), void (w.hub.names = "build-box-2")) },
  { is: "--verbose", options: { verbose: true }, set: yes },
];

const looks: Case[] = Object.entries(OUTCOMES)
  .filter(([outcome]) => outcome !== "busy" && outcome !== "connected")
  .map(([outcome, { next }]) => ({
    is: outcome,
    status: next === "stop" ? 1 : 0,
    set: (w: World) => {
      const more: Record<string, Record<string, string>> = {
        not_linux: { os: "darwin", system: "", docker: "" },
        wrong_cpu: { arch: "other" },
        other_hub: { hub_there: "lunafold.example.com", files: "yes", container: "running", docker: "sudo" },
        clock_wrong: { hub: "no", clock_off_s: "86400" },
        no_hub: { hub: "no" },
        no_registry: { registry: "no" },
        disk_full: { disk_free_mb: "3100", notes: "low_disk" },
        leftover: { docker: "ok", volumes: "yes", container: "none" },
        docker_by_hand: { system: "AlmaLinux 10.1", family: "redhat" },
        docker_stopped: { docker: "stopped" },
        docker_password: { docker: "refused", root: "password" },
        older: { docker: "sudo", container: "older", files: "yes", volumes: "yes" },
        stopped: { docker: "sudo", container: "stopped", files: "yes", volumes: "yes" },
        not_connected: { docker: "sudo", container: "running", files: "yes", volumes: "yes", who: "expired" },
        ready: { docker: "sudo", container: "none", volumes: "no", memory_mb: "1987", disk_free_mb: "12000", notes: "low_disk low_memory" },
      };
      facts({ outcome, ...more[outcome] })(w);
      if (next === "install") {
        // Once: then this server is as its other facts say.
        w.answers = [""];
        w.before = (what) => void (what === "install" && delete w.server.facts.outcome);
      }
      if (next === "wait") {
        let sleeps = 0;
        w.before = (what) => {
          if (what !== "sleep" || ++sleeps !== 3) return;
          facts({ docker: "sudo", image: "no", container: "none", volumes: "no" })(w);
          delete w.server.facts.outcome;
        };
      }
    },
  }));

const ends: Case[] = Object.keys(ENDS)
  .filter((end) => end !== "done")
  .map((outcome) => ({
    is: outcome,
    status: 1,
    set: (w: World) => {
      if (outcome === "sudo_again") facts({ root: "password", notes: "sudo_password" })(w);
      const at = outcome.startsWith("docker") || ["sudo_again", "old_work"].includes(outcome) ? "docker" : outcome === "image_failed" ? "image" : outcome === "files_failed" ? "files" : "start";
      const reasons: Record<string, string> = {
        docker_failed: "E: Unable to locate package docker.io",
        image_failed: "write /var/lib/docker/tmp: disk quota exceeded",
        files_failed: "Permission denied",
        start_failed: "driver failed programming external connectivity",
      };
      w.server.ends = { at, outcome, reason: reasons[outcome] };
      yes(w);
    },
  }));

const stopping: Case[] = [
  { is: "not_set_up", set: (w) => void (w.hub.failures = [{ error: { code: "not_set_up", message: "" } }]) },
  { is: "old_program", set: (w) => void (w.hub.failures = [{ error: { code: "old_program", message: "" } }]) },
  { is: "hub_too_old", set: (w) => void (w.hub.failures = [{ error: { code: "hub_too_old", message: "This hub is an older version." } }]) },
  { is: "hub_away", set: (w) => void (w.hub.failures = [{ error: { code: "no_hub", message: "dial tcp: i/o timeout" } }]) },
  {
    is: "hub_refused",
    set: (w) => void (w.hub.failures = [{ error: { code: "platform_quota_exceeded", message: "Cloudflare's daily limit is reached until midnight UTC." } }]),
  },
  { is: "key_lost", set: (w) => (recorded(w), void (w.hub.server = { deviceId: "dev_1", name: "build-box", state: "offline" })) },
  { is: "no_name", set: (w) => void (w.server.door = "nameless") },
  { is: "no_reply", set: (w) => void (w.server.door = "off") },
  { is: "ssh_closed", set: (w) => void (w.server.door = "shut") },
  { is: "not_let_in", set: (w) => void (w.server.door = "foreign") },
  { is: "no_ssh", set: (w) => void (w.server.door = "odd") },
  { is: "other_key", set: (w) => void (w.server.door = "changed") },
  { is: "no_answer", set: (w) => void (w.server.says = () => "Welcome to RouterOS!\n[admin@MikroTik] > sh -s\nbad command name sh\n") },
  { is: "lost", set: (w) => (yes(w), void (w.server.cuts = [3]), void (w.before = (what) => void (what === "sleep" && (w.server.away = 9)))) },
  { is: "no_room", set: (w) => void (w.server.facts["disk_free_mb"] = "4800") },
  { is: "not_online", set: (w) => (yes(w), void (w.hub.takes = 3_600_000)) },
  { is: "not_agreed", set: (w) => void (w.answers = ["no"]) },
  { is: "needs_yes", set: (w) => void (w.terminal = false) },
  { is: "setup_running", set: (w) => void (w.locked = true) },
  { is: "no_password", options: { yes: true }, set: (w) => (facts({ root: "password" })(w), void (w.terminal = false)) },
  {
    is: "half_way",
    set: (w) => {
      facts({ root: "password" })(w);
      yes(w);
      w.server.cuts = [2];
    },
  },
  { is: "waited_long", set: facts({ system: "Arch Linux", family: "arch" }) },
  { is: "no_key", options: { key: true }, set: (w) => void (w.terminal = false) },
  { is: "bad_key", options: { key: true }, set: (w) => void (w.env = { ANTHROPIC_API_KEY: "sk-ant-oat01-EXAMPLEtokenEXAMPLEtoken" }) },
  {
    is: "failed_here",
    set: (w) => {
      const io = w.io.bind(w);
      w.io = () => ({ ...io(), release: () => Promise.reject(new Error("/Users/sam/.lunafold/setup-state.json is no JSON")) });
    },
  },
];
const stops = stopping.map((c) => ({ status: 1, ...c }));

const stopped: Case[] = [
  { is: "while it looks", set: (w) => stopAt(w, "look") },
  { is: "at the question", set: (w) => stopAt(w, "ask") },
  { is: "while Docker is set up", set: (w) => (yes(w), stopAt(w, "line", 2)) },
  { is: "while the hub waits for the server", set: (w) => (yes(w), void (w.hub.takes = 40_000), stopAt(w, "hub", 4)) },
  { is: "during the sign-in", set: (w) => (yes(w), stopAt(w, "login")) },
];
const interrupted = stopped.map((c) => ({ status: 130, ...c }));

/** Without sessions of our own (config.md §3): what a person gets. */
const named = (cases: Case[], is: string): Case => cases.find((c) => c.is === is) ?? expect.fail(is);
const cut = (what: string, n?: number) => ({ set: (w: World) => (yes(w), stopAt(w, what, n)) });
const alone: Case[] = [
  ...["a new server without Docker", "the same, and the owner wants to see every change first", "a server where Docker runs: nobody is asked"].map((is) => named(runs, is)),
  ...["sudo asks for a password", "nobody at the terminal, and --yes", "the same command again: nothing is missing", "a server that another computer added"].map((is) => named(runs, is)),
  named(stops, "needs_yes"),
  { is: "Ctrl-C at the question", set: (w) => stopAt(w, "ask"), status: 130 },
  { is: "the same command again", first: [{ set: (w) => stopAt(w, "ask") }], set: yes },
  { is: "Ctrl-C while Docker is set up", ...cut("line", 2), status: 130 },
  { is: "the same command again", first: [cut("line", 2)] },
  { is: "Ctrl-C while the hub waits for the server", ...cut("hub", 3), status: 130 },
  { is: "the same command again", first: [cut("hub", 3)] },
  { is: "Ctrl-C once the hub shows it", ...cut("record", 2), status: 130 },
  { is: "the same command again", first: [cut("record", 2)] },
];

/** The launch position: what sleeps in this version sleeps here too (launch.md §2). Docker is on these servers already. */
const docker = facts({ docker: "ok", image: "no", container: "none", volumes: "no" });
const launch: Case[] = [
  ...["a server where Docker runs: nobody is asked", "sudo asks for a password, and Docker is there", "a server that another computer added", "an older Lunafold on the server"].map((is) => named(runs, is)),
  ...["Lunafold there does not run", "Lunafold runs there, and the hub does not have it any more"].map((is) => named(runs, is)),
  { is: "a name of its own", options: { address: "root@203.0.113.7", name: "Build box 2" }, set: docker },
  { is: "nobody at the terminal, and --yes", options: { yes: true }, set: (w) => (docker(w), void (w.terminal = false)) },
  { is: "the same command again: nothing is missing", first: [{ set: docker }] },
  { is: "Ctrl-C while the hub waits for the server", set: (w) => (docker(w), stopAt(w, "hub", 3)), status: 130 },
  { is: "the same command again", first: [{ set: (w) => (docker(w), stopAt(w, "hub", 3)) }] },
  { is: "the yes was not for the files", set: (w) => (docker(w), void (w.files = false)) },
  { is: "a graphics card without its driver", set: (w) => (docker(w), void (w.server.gpu = { state: "found", needs: "driver toolkit" })) },
  { is: "too little room", set: (w) => (docker(w), facts({ disk_free_mb: "4800" })(w)), status: 1 },
  {
    is: "Docker is missing, and its owner installs it",
    set: (w) => {
      facts({ docker: "missing", outcome: "docker_by_hand" })(w);
      const since = w.clock.time;
      w.before = () => {
        if (w.clock.time - since < 120_000 || w.server.facts.docker !== "missing") return;
        docker(w);
        delete w.server.facts.outcome;
      };
    },
  },
];

const screens: World[] = [];
async function saved(cases: Case[], columns: number, sessions = true, awake = true): Promise<string> {
  let text = "";
  for (const { is, set, options = {}, first = [], status = 0 } of cases) {
    const w = new World();
    w.sessions = sessions;
    if (!awake) delete w.env.LUNAFOLD_AWAKE;
    for (const run of first) {
      run.set?.(w);
      await w.add(run.options);
      // What was under way at Ctrl-C comes to its end.
      await w.clock.turn();
      w.before = null;
      w.answers = [];
    }
    set?.(w);
    const ended = await w.add(options);
    expect(ended, `${is}\n${w.drawn(80)}`).toBe(status);
    screens.push(w);
    text += `== ${is}\n${w.drawn(columns)}(${ended})\n\n`;
  }
  return text;
}

describe.each([80, 50])("the screens at %i columns", (columns) => {
  const all: Record<string, Case[]> = { runs, looks, ends, stops, interrupted };
  it.each(Object.keys(all))("%s", async (name) => {
    await expect(await saved(all[name] ?? [], columns)).toMatchFileSnapshot(`transcripts/${name}-${columns}.txt`);
  });
  it("without sessions of our own", async () => {
    await expect(await saved(alone, columns, false)).toMatchFileSnapshot(`transcripts/alone-${columns}.txt`);
  });
  it("as a person of the launch gets them", async () => {
    const text = await saved(launch, columns, false, false);
    await expect(text).toMatchFileSnapshot(`transcripts/launch-${columns}.txt`);
    expect(text.replace(/^== .*$/gm, "")).not.toMatch(/conversation|session|reply|driver|NVIDIA|--gpu/i);
  });
});

it("says the same without sessions of our own, but for the agent's part", async () => {
  // Those are about a key, or end with a sign-in that is still missing there.
  const theirs = /API key|sign-in|nobody at the terminal|that another computer added$|follows it$|^(no|bad)_key$/;
  const both = [...runs, ...looks, ...ends, ...stops, ...interrupted].filter((c) => !theirs.test(c.is));
  expect(both.length).toBeGreaterThan(60);
  for (const { is, set, options, first = [] } of both) {
    const [on, off] = await Promise.all(
      [true, false].map(async (sessions) => {
        const w = new World();
        w.sessions = sessions;
        for (const run of first) {
          run.set?.(w);
          await w.add(run.options);
          await w.clock.turn();
          Object.assign(w, { before: null, answers: [] });
        }
        set?.(w);
        const status = await w.add(options);
        // With a sign-in in the call of the install, the time ends where that opened.
        return { w, status, said: w.lines().map((line) => line.replace(/, in (\d+ min )?\d+ s\.$/, ", in a while.")) };
      }),
    );
    if (on === undefined || off === undefined) throw new Error(is);
    expect([off.status, off.said], is).toEqual([on.status, on.said.filter((line) => !line.startsWith("Sign in to Claude on "))]);
    // The table names what an earlier Lunafold left on a server.
    expect(off.w.text().replaceAll("files and sign-ins", ""), is).not.toMatch(/sign[- ]?in|session|reply|Claude|\bagent/i);
    expect([off.w.logins, off.w.record.own?.signIn], is).toEqual([[], is === "key_lost" ? "confirmed" : undefined]);
    expect(JSON.stringify(off.w.calls), is).not.toContain("--sign-in");
  }
});

it("has a screen for every outcome, end and stop", () => {
  expect(looks.map((c) => c.is)).toEqual(Object.keys(OUTCOMES).filter((o) => o !== "busy" && o !== "connected"));
  expect(stops.map((c) => c.is)).toEqual(Object.keys(STOPS));
  const said = screens.map((w) => w.text()).join("\n");
  for (const row of [OUTCOMES.busy, OUTCOMES.connected]) expect(said).toContain(row.line);
});

it("says what the owner knows, and nothing of a secret or of our own words", () => {
  for (const w of screens) {
    const words = w.events.filter((e) => e.kind !== "command" && e.kind !== "program").map((e) => e.text);
    expect(words.join("\n")).not.toMatch(/router|machine|device|enroll|provider key|Setup stopped/i);
    const text = w.text().replaceAll("\r\n", "\n");
    expect(text).not.toMatch(/[\u0000-\u0009\u000b-\u001f\u007f-\u009f\u2014]/);
    expect(text).not.toContain(CODE.slice(0, 20));
    expect(text).not.toContain(KEY.slice(0, 30));
    expect(text).not.toContain("sk-ant-oat01-");
  }
});

it("ends with at most two lines when it stops", () => {
  for (const w of screens) {
    const at = w.events.findIndex((e) => e.kind === "stop");
    if (at === -1) continue;
    const rest = w.events.slice(at);
    expect(rest.map((e) => e.kind)).toEqual(rest.length === 1 ? ["stop"] : ["stop", "command"]);
  }
});

it("leaves no lock and no open connection behind", () => {
  for (const w of screens) {
    if (!w.text().includes("Another setup is at work")) expect(w.locked).toBe(false);
    expect(w.shared).toBe(false);
  }
});

afterAll(() => {
  expect(screens.length).toBeGreaterThan(0);
});

it("explains itself where the address is missing, and where it is wrong", async () => {
  const said = [[], ["--help"], ["sam@build box"], ["build-box:2222"], ["-oProxyCommand=x"], ["--key", "sk-ant-api03-x", "build-box"], ["build-box", "--name", "a/b"], ["build-box", "--image", "x"]].map(
    (argv) => {
      const answer = parseAdd(argv, true);
      return `$ npx lunafold add ${argv.join(" ")}\n${"text" in answer ? `${answer.text}(${answer.status})` : "no text"}\n`;
    },
  );
  await expect(said.join("\n")).toMatchFileSnapshot("transcripts/arguments.txt");
});
