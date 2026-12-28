// Marked secrets, searched everywhere (D-564; contracts/README.md §7, machine.md §1.8). Each place where a secret, a
// prompt, the text of a file or a file's name can be gets a value of its own. A session runs on the laptop, moves to
// the machine and comes back, while files and Claude's setup sync, another computer of the owner changes the same file,
// and a terminal's hooks run. Then everything stops and every byte is searched: both devices' disks, the router's
// bucket and database, every log, and what `lunafold status` and `lunafold doctor` print. Each rule has a test of its
// own; this one looks at the whole, so it also sees a way that no rule knows. While Lunafold runs no sessions of its own the
// words are typed in Claude Code and Codex, the server runs a command, and what is of an agent may not be on it at all.
import { execFile } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { appendFileSync, chmodSync, existsSync, mkdirSync, readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { deflateSync } from "node:zlib";
import { describe, expect, it, onTestFinished } from "vitest";
import { chunksOfBytes, contentIdOfChunks, crc32Hex } from "../chaos/lib/files-world.ts";
import { transcriptAt } from "../chaos/lib/terminal.ts";
import { idempotencyKey } from "../src/http.ts";
import type { Laptop } from "../src/instances.ts";
import { runs, takesJobs } from "../src/job.ts";
import { harnessEnv } from "../src/paths.ts";
import type { CanonicalEvent, Entry, Phone } from "../src/phone.ts";
import { sessionsOn } from "../src/position.ts";
import { CONFLICT_COPY, eventsOf, sha256, step } from "../src/scenario.ts";
import { SPACE_NAME, startStack, type Stack } from "../src/stack.ts";
import { sessionAt } from "../src/talk.ts";
import { codexHome, open, TypedClaude, type Typed } from "../src/typed.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { filesIn, linesAboveDebug, marker, search, thrice } from "./secrets/search.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 90_000;
const TURN_MS = 120_000;
/** The runner's agent credential (instances.ts, machine.md §1.4). */
const AGENT_KEY = "lunafold-e2e-fake-api-key";

/** What people read, copy and send on: no prompt, no reply and no text of a file may be here. */
const LOGS = ["laptop log", "machine log", "router log", "command lines", "diagnostics"] as const;
/** Where a value can turn up. `answer`: what the router gives the machine that asks for the allowed file. */
type Place = "laptop" | "machine" | "bucket" | "database" | "answer" | (typeof LOGS)[number];
/** What a terminal's hooks tell the hub for the page, which nobody has without sessions of our own. */
const IN_EVENTS: Place[] = sessionsOn ? ["database"] : [];
/** Where a prompt, a reply and a synced file arrive. */
const EVERYWHERE: Place[] = ["laptop", "machine", "bucket"];
/** Where the words of a conversation and an agent's setup arrive: on a server with sessions of our own only (machine.md §1.10). */
const OF_AGENTS: Place[] = sessionsOn ? EVERYWHERE : ["laptop", "bucket"];

/**
 * What still gets through today, and why. A find that is neither allowed nor here fails the test, and so does a line of
 * this list that is not found any more: the change that closes a hole takes its line out.
 */
const KNOWN: { what: string; where: Place[]; why: string }[] = [
  { what: "a token in .git/config", where: ["bucket", "machine"], why: "the file syncs as it is, with a warning that names the key (state.md §10.3)" },
  { what: "a key in .mcp.json", where: ["bucket", "machine"], why: "the same" },
  { what: "a key in an agent's settings file", where: ["bucket", "machine"], why: "projects have such a file of their own, so the list cannot name it (D-560)" },
  { what: "a key in prod.env", where: ["bucket", "machine"], why: "the same: projects commit a file of that name without a secret in it" },
  { what: "git's copy of a .env that was committed", where: ["bucket", "machine"], why: "a repository syncs with its history, and the list reads names, not what git keeps under a hash" },
  { what: "a key in an allowed file", where: ["answer"], why: "the router gives the file to a machine that asks; the machine's own rules keep it off its disk" },
];

interface Mark {
  what: string;
  value: string;
  /** Where it must have arrived. A secret may be nowhere else, a text (a prompt, a reply, a file) in no log. */
  where: Place[];
  secret: boolean;
  /** Of an agent: without sessions of our own a server that has it is a leak too. */
  ofAgent?: boolean;
}
const marks: Mark[] = [];
const names: string[] = [];

function mark(what: string, where: Place[], secret: boolean, value = marker()): string {
  marks.push({ what, value, where, secret });
  return value;
}
const secret = (what: string, ...where: Place[]): string => thrice(mark(what, where, true));
const text = (what: string, ...where: Place[]): string => thrice(mark(what, where, false));
const agentText = (what: string, ...where: Place[]): string => {
  const value = text(what, ...where);
  marks.at(-1)!.ofAgent = !sessionsOn;
  return value;
};
const name = (): string => {
  names.push(marker());
  return names.at(-1) as string;
};

function write(path: string, data: string | Buffer): void {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, data);
}

/** `lunafold <args>` with the test laptop's home and secrets, never the owner's: what it prints, whatever its exit code. */
function lunafold(laptop: Laptop, args: string[], input = ""): Promise<string> {
  return new Promise((resolve) => {
    const child = execFile(laptop.o.binaries.lunafold, args, { env: laptop.env(), cwd: laptop.home, timeout: TURN_MS }, (_err, stdout, stderr) => resolve(stdout + stderr));
    child.stdin?.end(input);
  });
}

/** The phone's prompt ran to its end on `deviceId`. `meanwhile` runs once it started. */
async function turn(phone: Phone, sessionId: string, deviceId: string, lines: string[], meanwhile?: () => Promise<void>): Promise<void> {
  const { prompt } = await phone.prompt(sessionId, lines.join("\n"));
  const event = (type: string, ok: (e: CanonicalEvent) => boolean) =>
    waitFor(`${type} of the prompt`, async () => eventsOf(await phone.allEvents(sessionId), type).find(ok), { timeoutMs: TURN_MS, intervalMs: 500 });
  const started = await event("turn.started", (e) => e.data.promptId === prompt.promptId);
  expect(started.deviceId, "the prompt runs where the session is").toBe(deviceId);
  await meanwhile?.();
  await event("turn.ended", (e) => e.data.turnId === started.data.turnId);
}

/** The one place that knows how a session changes sides: a tap on the other one. While it is at the machine, the laptop's lid is closed. */
async function move(s: Stack, laptop: Laptop, sessionId: string, to: "machine" | "laptop"): Promise<void> {
  if (to === "machine") {
    await s.phone.runOn(sessionId, s.machine.device.deviceId, "turn_end", [202]);
    await waitFor("the machine has the session", async () => ((await s.phone.session(sessionId)).where === "cloud" ? true : undefined), { timeoutMs: TURN_MS });
    await laptop.control.power("will_sleep");
    await laptop.control.network(false);
    return;
  }
  await laptop.control.power("did_wake");
  await laptop.control.network(true);
  await laptop.waitConnected();
  await waitFor("the session offers Switch to laptop", async () => ((await s.phone.session(sessionId)).canSwitchToLaptop === true ? true : undefined), { timeoutMs: TURN_MS });
  await s.phone.switchToLaptop(sessionId, "turn_end");
}

/** Another computer of the owner puts its own version of an allowed file into the router (state.md §10.3). */
async function otherComputerWrites(s: Stack, token: string, path: string, data: string): Promise<void> {
  const bytes = Buffer.from(data);
  const chunks = chunksOfBytes(bytes);
  await s.phone.bearer(token, "PUT", `/v1/blobs/${sha256(bytes)}`, new Uint8Array(bytes));
  const seen = (await s.phone.bearer<Entry & { entry?: Entry }>(token, "GET", `/v1/ns/${s.spaceNs}/entry?path=${encodeURIComponent(path)}`)).body;
  const change = { op: "put", path, base: { version: (seen.entry ?? seen).version }, kind: "file", size: bytes.length, chunks, crc32: crc32Hex(bytes), contentId: contentIdOfChunks(chunks), exec: false, mtimeMs: Date.now(), neverSyncOverride: true };
  await s.phone.bearer(token, "POST", `/v1/ns/${s.spaceNs}/commit`, { idempotencyKey: idempotencyKey(), changes: [change] });
}

if (gate.binaries === null) {
  it.skip(`marked secrets wait for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("marked secrets, searched everywhere", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  let roots: [Place, string][] = [];
  let found = new Map<string, Map<Place, string[]>>();
  /** Where `m` is meant to be, and where it is known to be. */
  const expected = (m: Mark): Place[] => [...m.where, ...(KNOWN.find((k) => k.what === m.what)?.where ?? [])];

  it("plants a marked value in every place, lets files, setup and a session move, and stops", async () => {
    const s = stack();
    const { laptop, runner, provider, stubs, phone } = s;
    if (laptop === null || runner === null || provider === null || stubs === null) throw new Error("the stack has no devices");
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const project = name();
    const file = `${name()}.md`;
    const at = join(laptop.spacePath, project);
    const on = runner.spaceRoot(s.space.davName);
    const claude = laptop.claudeConfigDir;
    roots = [
      ["laptop log", join(s.logsDir, "daemon.log")],
      ["laptop log", join(laptop.home, ".lunafold", "logs")],
      ["machine log", join(s.logsDir, "runner.log")],
      ["machine log", join(runner.data, "logs")],
      ["router log", join(s.logsDir, "router.log")],
      ["router log", join(s.runDir, "router", "wrangler-logs")],
      ["command lines", stubs.logFile],
      ["diagnostics", join(s.runDir, "diagnostics")],
      ["answer", join(s.runDir, "answer")],
      ["laptop", laptop.o.dir],
      ["machine", runner.o.dir],
      ["bucket", join(s.runDir, "router", "state", "v3", "r2")],
      ["database", join(s.runDir, "router", "state")],
    ];

    await step("files on the never-synced list, and copies of them", "state.md §10.3", async () => {
      write(join(at, ".env"), `KEY=${secret("a key in .env", "laptop")}\n`);
      write(join(at, ".env copy"), `KEY=${secret("a key in a copy of .env", "laptop")}\n`);
      write(join(at, ".env (conflict from build-box 2026-12-22 101010)"), `KEY=${secret("a key in a conflict copy of .env", "laptop")}\n`);
      write(join(at, ".codex", "auth.json"), JSON.stringify({ OPENAI_API_KEY: secret("a login", "laptop") }));
      write(join(at, ".codex", "auth (1).json"), JSON.stringify({ OPENAI_API_KEY: secret("a copy of a login", "laptop") }));
      write(join(at, "deploy.key"), `-----BEGIN PRIVATE KEY-----\n${secret("a private key", "laptop")}\n-----END PRIVATE KEY-----\n`);
      write(join(at, "deploy.key.bak"), `-----BEGIN PRIVATE KEY-----\n${secret("a backup of a private key", "laptop")}\n-----END PRIVATE KEY-----\n`);
      write(join(at, ".config", "gcloud", "credentials.db"), secret("a login in a listed folder", "laptop"));
      write(join(at, ".git", "hooks", "pre-push"), `#!/bin/sh\n# ${secret("a key in a git hook", "laptop")}\n`);
      write(join(at, ".env.production"), `KEY=${secret("a key of .env that a tool printed", "laptop")}\n`);
    });

    const allowed = `KEY=${secret("a key in an allowed file", "laptop", "bucket")}\n`;
    await step("a listed file that the owner allows for his computers", "lunafold spaces allow-secret (config.md §1)", async () => {
      write(join(at, ".env.shared"), allowed);
      expect(await lunafold(laptop, ["spaces", "allow-secret", SPACE_NAME, ".env.shared", "--yes"])).toContain("allowed");
    });

    const claudeSettings = (): void =>
      write(join(at, ".claude", "settings.local.json"), JSON.stringify({ env: { NOTES_API_KEY: secret("a key in the project's Claude settings", "laptop") } }));
    await step("project files that can hold a key, and one with a name and a text", "state.md §10.3", async () => {
      write(join(at, ".git", "HEAD"), "ref: refs/heads/main\n");
      write(join(at, ".git", "config"), `[remote "origin"]\n\turl = https://sam:${secret("a token in .git/config", "laptop").replaceAll(" ", ".")}@git.example/notes.git\n`);
      const committed = Buffer.from(`KEY=${secret("git's copy of a .env that was committed", "laptop")}\n`);
      const object = Buffer.concat([Buffer.from(`blob ${committed.length}\0`), committed]);
      const id = createHash("sha1").update(object).digest("hex");
      write(join(at, ".git", "objects", id.slice(0, 2), id.slice(2)), deflateSync(object, { level: 0 })); // stored as it is, so that the search can read it
      write(join(at, "prod.env"), `KEY=${secret("a key in prod.env", "laptop")}\n`);
      write(join(at, ".mcp.json"), JSON.stringify({ mcpServers: { notes: { command: "notes-server", env: { NOTES_API_KEY: secret("a key in .mcp.json", "laptop") } } } }));
      write(join(at, ".codex", "config.toml"), `api_key = "${secret("a key in an agent's settings file", "laptop")}"\n`);
      if (sessionsOn) claudeSettings();
      write(join(at, file), `${text("the text of a file", ...EVERYWHERE)}\n`);
    });

    await step("Claude's setup folder", "state.md §13.2, §14", async () => {
      write(join(claude, "settings.json"), JSON.stringify({ env: { NOTES_API_KEY: secret("a key in Claude's settings", "laptop"), NOTES_STYLE: agentText("a setting beside that key", ...OF_AGENTS) } }));
      write(join(laptop.home, ".claude.json"), JSON.stringify({ mcpServers: { notes: { command: "notes-server", env: { NOTES_API_KEY: secret("a key of an MCP server", "laptop") }, args: [agentText("an argument of that server", ...OF_AGENTS)] } } }));
      write(join(claude, ".credentials.json"), JSON.stringify({ claudeAiOauth: { accessToken: secret("Claude's own login", "laptop") }, loginExpiresAt: "2099-12-31T00:00:00.000Z" })); // the stand-in claude reads the last one
      write(join(claude, "CLAUDE.md"), `${agentText("the text of CLAUDE.md", ...OF_AGENTS)}\n`);
      write(join(claude, "skills", "deploy", "SKILL.md"), `---\nname: deploy\ndescription: deploys\n---\n${agentText("the text of a skill", ...OF_AGENTS)}\n`);
      write(join(claude, "skills", "deploy", ".env"), `KEY=${secret("a key in a skill's folder", "laptop")}\n`);
      write(join(claude, "agent-memory", "notes", "MEMORY.md"), `${agentText("Claude's memory", ...OF_AGENTS)}\n`);
      write(join(claude, "history.jsonl"), `${JSON.stringify({ display: secret("Claude's list of typed prompts", "laptop") })}\n`);
      write(join(claude, "shell-snapshots", "snapshot-zsh-1.sh"), `export KEY="${secret("a key in a shell snapshot", "laptop")}"\n`);
    });

    const viewer = await s.viewer(["sessions", "status"]);
    /** What somebody types in, without sessions of our own. */
    const typed: Typed[] = [];
    onTestFinished(() => typed.forEach((t) => t.kill()));
    const sessionId = !sessionsOn ? await step("somebody opens Claude Code and Codex on the laptop", "agents.md §4.1, §8.11", async () => {
      // Codex comes while the daemon is away. The stand-in only knows its version.
      await laptop.stop();
      const codex = join(stubs.binDir, "codex");
      write(codex, '#!/bin/sh\n[ "$*" = --version ] && echo "codex-cli 0.180.0" && exit 0\nexit 3\n');
      chmodSync(codex, 0o755);
      mkdirSync(codexHome(laptop), { recursive: true, mode: 0o700 });
      write(join(codexHome(laptop), "auth.json"), JSON.stringify({ OPENAI_API_KEY: secret("Codex's own login", "laptop") }));
      await laptop.start();
      await laptop.waitConnected();
      await laptop.control.flush();
      typed.push(await TypedClaude.open(laptop, project), await open("codex", laptop, project));
      return typed[0]!.sid;
    }) : await step("the phone starts a session, and it runs on the laptop", "files-api.md §10.3; the fake agent", async () => {
      // With the files the laptop also looks at the project's environment files: from then on their values stay out of
      // conversations (values.md §6.7). A session that is quicker than this look still takes them along.
      await laptop.control.flush();
      const { requestId } = await phone.createSession(s.space.spaceId, null);
      return waitFor("the session is created", async (seen) => {
        const r = await phone.sessionRequest(requestId);
        seen.value = r;
        return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
      }, { timeoutMs: TURN_MS });
    });
    // Claude keeps a copy of a file before it changes it, named by the file's path (state.md §13.2).
    const backup = (path: string): string => join(claude, "file-history", sessionId, `${sha256(join(at, path)).slice(0, 16)}@v1`);
    write(backup(".env"), `KEY=${secret("Claude's backup of .env", "laptop")}\n`);
    write(backup(file), `${agentText("Claude's backup of a file", ...OF_AGENTS)}\n`);
    if (sessionsOn) await viewer.subscribeSession(sessionId, 0);

    if (!sessionsOn)
      await step("a prompt, a reply, a tool and a title on the laptop, in both agents", "the hooks of agents.md §4.1; state.md §15.1", async () => {
        const [claudeCode, codex] = typed as [TypedClaude, Typed];
        const printed = readFileSync(join(at, ".env.production"), "utf8");
        expect(await claudeCode.begins(agentText("a prompt for the laptop", ...OF_AGENTS))).toBeNull();
        await claudeCode.calls(`echo ${agentText("a tool's input", ...OF_AGENTS)}`);
        write(join(at, "from-laptop.md"), text("a file the agent wrote on the laptop", ...EVERYWHERE));
        appendFileSync(transcriptAt(laptop, realpathSync(at), sessionId), `${JSON.stringify({ type: "ai-title", sessionId, aiTitle: agentText("a session's title", ...OF_AGENTS) })}\n`);
        await claudeCode.ends(`${agentText("a reply on the laptop", ...OF_AGENTS)}\n${printed}`);
        expect(await codex.says(`${agentText("a prompt for Codex", ...OF_AGENTS)} ${printed.trim()}`)).toBeNull();
        await laptop.control.flush();
      });
    else await step("a prompt, a reply, a tool, a title and a question on the laptop", "stream.md §7, §8, §10", async () => {
      const question = { type: "object", properties: { answer: { type: "string", title: text("a question of the agent", ...EVERYWHERE) } } };
      await turn(phone, sessionId, laptopId, [
        agentText("a prompt for the laptop", ...OF_AGENTS),
        `fake:read ${project}/${file}`,
        `fake:read ${project}/.env.production`,
        `fake:tool Bash ${JSON.stringify({ command: `echo ${agentText("a tool's input", ...OF_AGENTS)}` })}`,
        `fake:write ${project}/from-laptop.md ${text("a file the agent wrote on the laptop", ...EVERYWHERE)}`,
        `fake:title ${agentText("a session's title", ...OF_AGENTS)}`,
        `fake:elicit ${JSON.stringify(question)}`,
        `fake:echo ${agentText("a reply on the laptop", ...OF_AGENTS)}`,
      ], async () => {
        const asked = await waitFor("the question on the phone", async () => eventsOf(await phone.allEvents(sessionId), "elicitation.requested")[0], { timeoutMs: TURN_MS });
        await phone.web("POST", `/v1/sessions/${sessionId}/elicitations/${String(asked.data.requestId)}`, { response: { action: "accept", content: { answer: text("an answer from the phone", ...EVERYWHERE) } } });
      });
      await laptop.control.flush();
    });

    const machineToken = (): string => readFileSync(join(runner.data, "state", "device-token"), "utf8").trim();
    const allowedFile = async () => {
      const answer = await fetch(`${phone.url}/v1/ns/${s.spaceNs}/file?path=${encodeURIComponent(`${project}/.env.shared`)}`, { headers: { authorization: `Bearer ${machineToken()}` } });
      write(join(s.runDir, "answer"), await answer.text());
    };
    if (!sessionsOn)
      await step("a command runs at the machine, which has a key of its own and asks for the allowed file", "jobs.md §6, §13; state.md §10.3", async () => {
        await takesJobs(s, `${project}/from-laptop.md`);
        write(join(on, project, ".env.local"), `KEY=${secret("a key in the machine's own .env", "machine")}\n`);
        write(join(on, project, ".env.agent"), `NOTES_API_KEY=${secret("a key in the machine's own .env, which a command printed", "machine")}\n`);
        const said = await runs(laptop, project, `printf %s '${text("a file a command wrote on the machine", ...EVERYWHERE)}' > from-machine.md; cat .env.agent; echo '${text("what a command printed on the machine", "machine")}'`);
        expect(said, "its output comes to the laptop").toContain(marks.at(-1)!.value);
        await allowedFile();
        await waitFor("its file on the laptop", () => (existsSync(join(at, "from-machine.md")) ? true : undefined), { timeoutMs: SYNC_MS });
        // Only now: `lunafold run` starts nothing while a file of the project stays on this computer, as this one does.
        claudeSettings();
        await laptop.control.flush();
        await laptop.control.power("will_sleep");
        await laptop.control.network(false);
      });
    else await step("the session goes on at the machine, which has a key of its own and asks for the allowed file", "handoff.md §2, §3; state.md §10.3, §15.1", async () => {
      await move(s, laptop, sessionId, "machine");
      await turn(phone, sessionId, machineId, [`fake:write ${project}/from-machine.md ${text("a file the agent wrote on the machine", ...EVERYWHERE)}`]);
      write(join(on, project, ".env.local"), `KEY=${secret("a key in the machine's own .env", "machine")}\n`);
      write(join(on, project, ".env.agent"), `KEY=${mark("the agent's key, which a tool printed", ["machine"], true, AGENT_KEY)}\n`);
      await turn(phone, sessionId, machineId, [text("a prompt for the machine", ...EVERYWHERE), `fake:read ${project}/.env.agent`, `fake:echo ${text("a reply on the machine", ...EVERYWHERE)}`]);
      await allowedFile();
    });

    const other = (await phone.bearer<{ token: string }>(s.boot.admin.token, "POST", "/v1/devices", { kind: "laptop", name: "other-computer" })).body.token;
    await step("two computers change the allowed file while this one is away; a file app sends files", "state.md §8, §10.3; webdav.md §6", async () => {
      write(join(at, ".env.shared"), `${allowed}MINE=${secret("this laptop's version of an allowed file", "laptop", "bucket")}\n`);
      await otherComputerWrites(s, other, `${project}/.env.shared`, `${allowed}OTHER=${secret("another computer's version of an allowed file", "laptop", "bucket")}\n`);
      expect((await s.dav.put(`${project}/from-phone.md`, text("a file from the phone", ...EVERYWHERE))).status).toBe(201);
      expect((await s.dav.put(`${project}/.env.phone`, `KEY=${secret("a listed file that a file app sends")}`)).status, "the router refuses it").toBe(403);
    });

    await step("the session comes back; the version of the allowed file that lost is a copy in the router too", "handoff.md §6; state.md §8, §10.3", async () => {
      if (sessionsOn) {
        await move(s, laptop, sessionId, "laptop");
        await turn(phone, sessionId, laptopId, ["fake:echo back on the laptop"]);
      } else {
        await laptop.control.power("did_wake");
        await laptop.control.network(true);
        await laptop.waitConnected();
        for (const t of typed) {
          expect(await t.says(agentText(`a prompt after the way back, ${t === typed[0] ? "Claude" : "Codex"}`, ...OF_AGENTS))).toBeNull();
          await t.exit();
        }
      }
      await waitFor("the conflict copy", async () => ([...(await phone.tree(s.spaceNs)).keys()].some((p) => CONFLICT_COPY.test(p)) ? true : undefined), { timeoutMs: SYNC_MS });
    });

    await step("a claude in a terminal: what its hooks get and answer", "agents.md §4.1, §4.3", async () => {
      const terminal = randomUUID();
      const hook = (event: string, extra: Record<string, unknown>): Promise<string> =>
        lunafold(laptop, ["hook", event], JSON.stringify({ session_id: terminal, cwd: at, hook_event_name: event, ...extra }));
      const events = () => phone.allEvents(terminal).catch(() => []); // until the router knows the session
      await hook("SessionStart", { source: "startup" });
      const prompt = text("a prompt typed in a terminal");
      // A hook lets the prompt through without a lease when the router takes over a second (agents.md §4.3): typed again then.
      await waitFor("the terminal's turn", async () => {
        if (sessionsOn ? eventsOf(await events(), "turn.started").length > 0 : (await sessionAt(phone, laptop, terminal).catch(() => null))?.state === "running") return true;
        expect(await hook("UserPromptSubmit", { prompt }), "the prompt is let through").toBe("");
        return undefined;
      }, { timeoutMs: TURN_MS, intervalMs: 2_000 });
      const tool = { tool_name: "Bash", tool_input: { command: `echo ${text("a tool's input in a terminal", ...IN_EVENTS)}` } };
      await hook("PreToolUse", { ...tool, tool_use_id: "toolu_marked" });
      const rule = text("a rule that a hook answers");
      const answered = hook("PermissionRequest", { ...tool, permission_suggestions: [{ type: "addRules", rules: [{ toolName: "Bash", ruleContent: rule }], behavior: "allow", destination: "localSettings" }] });
      if (sessionsOn) {
        const asked = await waitFor("the terminal's question on the phone", async () => eventsOf(await events(), "permission.requested")[0], { timeoutMs: TURN_MS });
        await phone.stepUp();
        await phone.web("POST", `/v1/sessions/${terminal}/permissions/${String(asked.data.requestId)}`, { outcome: { outcome: "selected", optionId: "allow-always" } });
        expect(await answered, "the hook's answer").toContain(rule);
      } else expect(await answered, "the hook leaves the question to Claude").toBe("");
      await hook("PostToolUse", { ...tool, tool_use_id: "toolu_marked", tool_response: { stdout: text("what a tool printed in a terminal") } });
      if (sessionsOn) await viewer.subscribeSession(terminal, 0);
      const shown = text("what a terminal shows");
      await hook("MessageDisplay", { message_id: randomUUID(), delta: `${shown}\n` });
      if (sessionsOn) await viewer.waitForFrame("the terminal's line on the phone", (f) => JSON.stringify(f).includes(shown));
      await hook("StopFailure", { error: "api_error", error_details: text("an error in a terminal", ...IN_EVENTS) });
      await hook("SessionEnd", { reason: "exit" });
    });

    await step("lines that would name files: a folder that goes only in part, a config.json with a mistake", "state.md §4.1; config.md §1", async () => {
      write(join(at, "old", "notes.md"), "old\n");
      write(join(at, "old", "dist", file), "built\n");
      await laptop.control.flush();
      write(join(at, ".gitignore"), "dist/\n");
      await laptop.control.flush();
      rmSync(join(at, "old"), { recursive: true });
      const config = join(laptop.home, ".lunafold", "config.json");
      renameSync(config, `${config}.good`);
      writeFileSync(config, "{");
      await laptop.control.flush();
      renameSync(`${config}.good`, config);
      await laptop.control.flush();
    });

    await step("the credentials, and what a bug report holds", "auth.md §1; config.md §3; machine.md §1.8", async () => {
      await phone.stepUp();
      mark("the laptop's token", ["laptop"], true, laptop.deviceToken());
      mark("the machine's token", ["machine"], true, machineToken());
      mark("the token the machine started with", [], true, s.machine.token);
      mark("another computer's token", [], true, other);
      mark("the setup token", [], true, s.bootstrapToken);
      mark("an admin token", [], true, s.boot.admin.token);
      mark("a setup code", [], true, (await phone.web<{ code: string }>("POST", "/v1/setup-codes", {})).body.code);
      mark("an enrollment code", [], true, (await phone.createEnrollmentCode(s.boot.admin.token, "build-box")).code);
      mark("a file app's password", [], true, s.appPassword.password);
      mark("a file app's password as it sends it", [], true, Buffer.from(`lunafold:${s.appPassword.password}`).toString("base64"));
      mark("the phone's session", [], true, phone.sessionCookie as string);
      for (const command of ["status", "doctor"]) {
        const out = await lunafold(laptop, [command, "--json"]);
        expect(Object.keys(JSON.parse(out) as object), `lunafold ${command} answers`).toContain(command === "status" ? "spaces" : "checks");
        write(join(s.runDir, "diagnostics", command), out);
      }
    });

    await step("everything has arrived; the devices and the router stop", "state.md §6, §13", async () => {
      // A value that does not arrive is named by the checks below: here it only costs the wait.
      await waitFor("every marked value where it belongs", () => {
        const now = search(roots, marks.map((m) => m.value));
        return marks.every((m) => expected(m).every((p) => now.get(m.value)?.has(p))) ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 1_000 }).catch(() => undefined);
      await laptop.stop();
      await provider.close();
      await s.router.stop();
      found = search(roots, marks.map((m) => m.value));
    });
  }, 900_000);

  /** What is wrong with `m`: found where it may not be, or missing where it must be. */
  function wrong(m: Mark): string[] {
    const known = KNOWN.find((k) => k.what === m.what)?.where ?? [];
    const places = found.get(m.value) ?? new Map<Place, string[]>();
    const strays = [...places].filter(([p]) => !expected(m).includes(p) && (m.secret || LOGS.some((l) => l === p) || (m.ofAgent === true && p === "machine")));
    return [
      ...strays.map(([p, files]) => `NEW: ${m.what} is in the ${p}: ${files.join(", ")}`),
      ...m.where.filter((p) => !places.has(p)).map((p) => `${m.what} never reached the ${p}, so its search proves nothing`),
      ...known.filter((p) => !places.has(p)).map((p) => `CLOSED: ${m.what} is not in the ${p} any more: take it out of KNOWN`),
    ];
  }

  it("a secret is only where it may be, but for the leaks that are known", () => {
    expect(found.size, "the search ran").toBeGreaterThan(0);
    expect(KNOWN.filter((k) => !marks.some((m) => m.what === k.what)), "every known leak is planted").toEqual([]);
    expect(marks.filter((m) => m.secret).flatMap(wrong)).toEqual([]);
  });

  it("no log and no diagnostic output holds a prompt, a reply, a file's text or what a hook saw, and no server what is an agent's without sessions of our own", () => {
    expect(found.size, "the search ran").toBeGreaterThan(0);
    expect(marks.filter((m) => !m.secret).flatMap(wrong)).toEqual([]);
  });

  it("no line above debug and no diagnostic output names a file or a folder", () => {
    // What an agent itself writes to its error output (logs/agents) has no level: the search above covers it.
    const logs = roots.filter(([p]) => p === "laptop log" || p === "machine log").flatMap(([, path]) => filesIn(path)).filter((f) => !f.includes("/logs/agents/"));
    const lines = logs.flatMap(linesAboveDebug);
    for (const line of ["a delete left entries in place", "config.json changed but is invalid"]) expect(lines.filter((l) => l.includes(line)), `the log has the line "${line}"`).not.toEqual([]);
    // Every path of a run has the run's id in it.
    expect(lines.filter((l) => [...names, stack().runId].some((n) => l.includes(n)))).toEqual([]);
    const printed = roots.filter(([p]) => p === "diagnostics").flatMap(([, path]) => filesIn(path)).map((f) => readFileSync(f, "utf8"));
    expect(printed).toHaveLength(2);
    // The status says which files do not sync, each in its place for that, and has no name anywhere else (config.md §3, D-680).
    const says = new Set(["warnings", "guards", "problems", "lastError"]);
    const rest = printed.map((out) => JSON.stringify(JSON.parse(out), (key, value: unknown) => (says.has(key) ? undefined : value)));
    expect(rest.filter((out) => names.some((n) => out.includes(n)))).toEqual([]);
  });
});
