// What the hub keeps of a device's own report (files-api.md §12, D-611): each field checked by itself, what is shown
// checked against the contract's schema, and when a page has to hear of it.
import { describe, expect, it } from "vitest";
import mac from "../../contracts/examples/files-api/Device.hardware.json";
import gpuReady from "../../contracts/examples/files-api/Device.gpu.json";
import gpuOff from "../../contracts/examples/files-api/Device.gpu-off.json";
import gpuRestart from "../../contracts/examples/stream/DeviceStatusMsg.gpu-restart.json";
import server from "../../contracts/examples/stream/DeviceStatusMsg.hardware.json";
import agents from "../../contracts/schema/agents.json";
import common from "../../contracts/schema/common.json";
import config from "../../contracts/schema/config.json";
import filesApi from "../../contracts/schema/files-api.json";
import stream from "../../contracts/schema/stream.json";
import { DEFAULTS, WARNING_CODES, type AgentAuthStatus, type GpuReport } from "../../contracts/ts/src/index.ts";
import { sameAgents, sameReport, showReport, takeAgents, takeGpu, takeReport, type Report } from "../src/control/reports.ts";
import { utf8Bytes } from "../src/lib/json.ts";

type Json = any;
const GIB = 2 ** 30;
const MAX = DEFAULTS.hardwareBytesMax;

// -- the contract's schema -----------------------------------------------------------------------------------

const FILES: Json = { "agents.json": agents, "common.json": common, "config.json": config, "files-api.json": filesApi, "stream.json": stream };
const KNOWN = new Set(["$ref", "anyOf", "enum", "description", "type", "const", "pattern", "minLength", "maxLength", "minimum", "maximum", "items", "minItems", "maxItems", "required", "properties", "minProperties", "unevaluatedProperties", "uniqueItems", "allOf", "if", "then", "else"]);

/** What of `v` does not fit `s`, a part of the schema `file`; only the words that the parts used here have, and any other word fails. */
function problems(v: Json, s: Json, at: string, file = "files-api.json"): string[] {
  if (s === false) return [`${at}: is there`];
  for (const word of Object.keys(s)) if (!KNOWN.has(word)) throw new Error(`the test does not know the schema word ${word}`);
  if (s.$ref !== undefined) {
    const [other, name] = s.$ref.split("#/$defs/");
    return problems(v, FILES[other || file].$defs[name], at, other || file);
  }
  if (s.anyOf !== undefined) return s.anyOf.some((one: Json) => problems(v, one, at, file).length === 0) ? [] : [`${at}: fits none`];
  if (s.enum !== undefined) return s.enum.includes(v) ? [] : [`${at}: is ${v}`];
  if ("const" in s) return v === s.const ? [] : [`${at}: is not ${s.const}`];
  const type = v === null ? "null" : Array.isArray(v) ? "array" : Number.isInteger(v) ? "integer" : typeof v;
  if (s.type !== undefined && ![s.type].flat().includes(type)) return [`${at}: is ${type}`];
  const size = type === "string" ? Array.from(v).length : type === "array" ? v.length : type === "object" ? Object.keys(v).length : v;
  const out: string[] = [];
  if (size < (s.minimum ?? s.minLength ?? s.minItems ?? s.minProperties ?? -Infinity) || size > (s.maximum ?? s.maxLength ?? s.maxItems ?? Infinity)) out.push(`${at}: size ${size}`);
  if (s.pattern !== undefined && !new RegExp(s.pattern, "u").test(v)) out.push(`${at}: does not match`);
  if (type === "array") v.forEach((x: Json, i: number) => out.push(...problems(x, s.items, `${at}[${i}]`, file)));
  if (type === "object") {
    for (const k of s.required ?? []) if (!(k in v)) out.push(`${at}: has no ${k}`);
    // A part of an `if` has no type, and says nothing about the other fields.
    for (const [k, x] of s.properties === undefined ? [] : Object.entries(v)) {
      if (Object.hasOwn(s.properties, k)) out.push(...problems(x, s.properties[k], `${at}.${k}`, file));
      else if (s.type !== undefined) out.push(`${at}: has ${k}`);
    }
  }
  if (s.if !== undefined) out.push(...problems(v, (problems(v, s.if, at, file).length === 0 ? s.then : s.else) ?? {}, at, file));
  if (s.uniqueItems && new Set(v.map((x: Json) => JSON.stringify(x))).size < v.length) out.push(`${at}: has one twice`);
  for (const one of s.allOf ?? []) out.push(...problems(v, one, at, file));
  return out;
}

const { hardware, diskFreeBytes, gpu } = filesApi.$defs.Device.properties;
const SHOWN = { type: "object", properties: { hardware, diskFreeBytes, gpu }, unevaluatedProperties: false };

/** Takes a status as the hub gets it, as JSON; what is kept and what is shown fit the contract, whatever came in. */
function taken(status: unknown, last?: Report): Report {
  const report = takeReport(JSON.parse(typeof status === "string" ? status : JSON.stringify(status)), last);
  const { warnings, ...shown } = report;
  expect(problems(showReport(report), SHOWN, "shown")).toEqual([]);
  expect(showReport(JSON.parse(JSON.stringify(report)))).toEqual(shown);
  for (const w of warnings ?? []) if ((WARNING_CODES as readonly string[]).includes(w.code)) expect(problems(w, { $ref: "common.json#/$defs/Warning" }, "warning")).toEqual([]);
  return report;
}

const FULL = {
  cpus: 32,
  cpuModel: "AMD EPYC 7763 64-Core Processor",
  memoryBytes: 64 * GIB,
  diskBytes: 512 * GIB,
  gpus: [{ model: "NVIDIA GeForce RTX 4090", vramBytes: 24 * GIB }],
  xcode: true,
};
const without = (o: object, name: string) => Object.fromEntries(Object.entries(o).filter(([k]) => k !== name));

describe("takeReport", () => {
  it("keeps what is right: the contract's own examples come through whole", () => {
    expect(taken({ hardware: FULL, diskFreeBytes: 100 * GIB })).toEqual({ hardware: FULL, diskFreeBytes: 100 * GIB });
    expect(taken(server.status)).toEqual({ hardware: server.status.hardware, diskFreeBytes: server.status.diskFreeBytes });
    expect(taken(mac)).toEqual({ hardware: mac.hardware, diskFreeBytes: 0 }); // a full disk has 0 free
  });

  const NUMBERS = ["64", 1.5, -1, null, [64]];
  it.each<[string, unknown[]]>([
    ["cpus", [...NUMBERS, 0, DEFAULTS.hardwareCpusMax + 1]],
    ["cpuModel", [7, null, "", " \n\u202e\u200b", ["AMD"], { toString: "AMD" }]],
    ["memoryBytes", [...NUMBERS, 0, MAX + 1, 2 ** 63]],
    ["diskBytes", [...NUMBERS, 0, MAX + 1, 2 ** 63]],
    ["gpus", ["RTX 4090", null, {}, [], [null, "RTX 4090", 7, [], {}, { vramBytes: GIB }, { model: 4090 }, { model: "\u0000" }]]],
    ["xcode", [false, 1, "true", null, {}]],
  ])("a wrong hardware.%s is left out and costs no other field", (name, wrong) => {
    for (const v of wrong) {
      const got = taken({ hardware: { ...FULL, [name]: v }, diskFreeBytes: GIB });
      expect(got, JSON.stringify(v)).toEqual({ hardware: without(FULL, name), diskFreeBytes: GIB });
      expect(taken({ hardware: { [name]: v } }), JSON.stringify(v)).toEqual({}); // never an empty hardware
    }
  });

  it("a wrong free disk or a wrong hardware leaves the other one", () => {
    for (const v of [...NUMBERS, MAX + 1, 2 ** 63]) expect(taken({ hardware: FULL, diskFreeBytes: v })).toEqual({ hardware: FULL });
    for (const v of [null, "RTX 4090", 7, [FULL], {}, { size: "big" }]) expect(taken({ hardware: v, diskFreeBytes: 5 })).toEqual({ diskFreeBytes: 5 });
    expect(takeReport({ hardware: { cpus: NaN, memoryBytes: Infinity }, diskFreeBytes: -Infinity })).toEqual({});
  });

  it("takes each limit itself", () => {
    const most = { cpus: DEFAULTS.hardwareCpusMax, memoryBytes: MAX, diskBytes: MAX };
    expect(taken({ hardware: most, diskFreeBytes: MAX })).toEqual({ hardware: most, diskFreeBytes: MAX });
    expect(taken({ hardware: { cpus: 1, memoryBytes: 1, diskBytes: 1 }, diskFreeBytes: 0 })).toEqual({ hardware: { cpus: 1, memoryBytes: 1, diskBytes: 1 }, diskFreeBytes: 0 });
  });

  it("a card keeps its name when its memory is wrong, and a wrong card costs only itself", () => {
    const cards = [{ model: "A", vramBytes: "24 GB" }, { vramBytes: GIB }, { model: "B", vramBytes: GIB, price: 1 }];
    expect(taken({ hardware: { gpus: cards } })).toEqual({ hardware: { gpus: [{ model: "A" }, { model: "B", vramBytes: GIB }] } });
  });

  // The cases of TestHardwareText in app/internal/contract/hardware_test.go: both sides clean a text alike.
  it.each([
    ["NVIDIA GeForce RTX 4090", "NVIDIA GeForce RTX 4090"],
    ["  Intel(R)\tXeon(R)   CPU \n", "Intel(R) Xeon(R) CPU"],
    ["a\x1b[31mb\r\nc", "a [31mb c"],
    ["gpu\u202eevil\u2028x\u200by", "gpu evil x y"],
    ["bad\ufffdbytes", "bad bytes"],
    ["bad\ud800bytes", "bad bytes"],
    ["a\u0085b\u00a0c\u3000d", "a b c d"],
    ["处理器 9", "处理器 9"],
    ["处".repeat(200), "处".repeat(64)],
    ["😀".repeat(65), "😀".repeat(64)],
    ["a".repeat(63) + " tail", "a".repeat(63)],
  ])("cleans and cuts a text like the device: %j", (raw, clean) => {
    expect(taken({ hardware: { cpuModel: raw, gpus: [{ model: raw }] } })).toEqual({ hardware: { cpuModel: clean, gpus: [{ model: clean }] } });
  });

  it("a report of 256 KB leaves a small record", () => {
    const card = { model: "NVIDIA H100 80GB HBM3 ".repeat(20), vramBytes: 80 * GIB, notes: "x".repeat(400) };
    const cards = Array.from({ length: 290 }, (_, i) => ({ ...card, model: `${i} ${card.model}` }));
    const big = { hardware: { ...FULL, cpuModel: "\u202e".repeat(500), gpus: cards, more: { deep: [cards[0]] } }, diskFreeBytes: 1 };
    expect(JSON.stringify(big).length).toBeGreaterThan(250 * 1024);
    const kept = taken(big);
    expect(kept.hardware!.gpus!.map((g) => g.model.split(" ")[0])).toEqual(Array.from({ length: DEFAULTS.hardwareGpusMax }, (_, i) => `${i}`));
    expect(kept.hardware!.cpuModel).toBeUndefined();
    expect(utf8Bytes(JSON.stringify(kept))).toBeLessThan(4096);
    expect(taken({ hardware: { cpuModel: "x".repeat(256 * 1024) } })).toEqual({ hardware: { cpuModel: "x".repeat(64) } });
  });

  it("16 cards with the longest names and numbers stay under 4 KB", () => {
    const most = (c: string): number => {
      const name = c.repeat(DEFAULTS.hardwareTextMaxChars);
      const gpus = Array.from({ length: 16 }, () => ({ model: name, vramBytes: MAX }));
      const kept = taken({ hardware: { cpus: DEFAULTS.hardwareCpusMax, cpuModel: name, memoryBytes: MAX, diskBytes: MAX, gpus, xcode: true }, diskFreeBytes: MAX });
      expect(kept.hardware!.gpus).toHaveLength(16);
      return utf8Bytes(JSON.stringify(kept));
    };
    for (const c of ["W", '"', "\\", "处"]) expect(most(c), c).toBeLessThan(4096);
    // No card has such a name; a device that somebody took over can send one, and then it is still a small record.
    expect(most("😀")).toBeLessThan(6 * 1024);
  });

  it("__proto__, constructor and other names nobody knows do nothing", () => {
    const evil = '"__proto__":{"cpus":9,"model":"x","hardware":{"cpus":9},"polluted":1},"constructor":{"prototype":{"polluted":1}},"toString":1,"host":"x"';
    const got = taken(`{${evil},"hardware":{${evil},"cpus":4,"gpus":[{${evil},"model":"A"},{${evil}}]},"diskFreeBytes":5}`);
    expect(JSON.stringify(got)).toBe('{"hardware":{"cpus":4,"gpus":[{"model":"A"}]},"diskFreeBytes":5}');
    expect(taken(`{${evil}}`)).toEqual({});
    expect(taken(`{"hardware":{${evil}}}`)).toEqual({});
    expect(({} as Json).polluted).toBeUndefined();
    for (const o of [got, got.hardware!, got.hardware!.gpus![0]!]) expect(Object.getPrototypeOf(o)).toBe(Object.prototype);
  });
});

describe("the hardware of the report before", () => {
  const last = { hardware: FULL, diskFreeBytes: GIB, warnings: [{ code: "git_locked", message: "", details: null, deviceId: null }] } as Report;

  it("stays while a device that has just started has not read it, and nothing else does", () => {
    for (const hardware of [undefined, null, {}, 5, { cpus: 0 }]) expect(taken({ hardware, warnings: [] }, last), JSON.stringify(hardware)).toEqual({ hardware: FULL });
    expect(sameReport(last, taken({ diskFreeBytes: GIB, warnings: last.warnings }, last))).toBe(true); // so a restart wakes no page
  });

  it("goes when the device says other hardware, whole", () => {
    expect(taken({ hardware: { cpus: 2 } }, last)).toEqual({ hardware: { cpus: 2 } });
    expect(taken({}, {})).toEqual({});
  });
});

describe("the warnings of a report", () => {
  const W = { code: "git_locked", message: "git holds index.lock", details: { path: "demo/.git", spaceId: "spc_1" }, deviceId: null };
  const got = (warnings: unknown) => taken(typeof warnings === "string" ? `{"warnings":${warnings}}` : { warnings, diskFreeBytes: 5 }).warnings;

  it("something else in the place of the list, or in it, is left out and costs nothing else", () => {
    for (const v of [5, {}, { length: 1, 0: W }, '"abc"', null, [], [null, 7, "x", [], {}], [{ ...W, code: 5 }, { ...W, code: ["git_locked"] }]]) expect(got(v), JSON.stringify(v)).toBeUndefined();
    for (const code of ["", "constructor", "__proto__", "hasOwnProperty", "Git_locked", "git_locked\n", "git-locked"]) expect(got([{ ...W, code }]), code).toBeUndefined();
    expect(got([null, W, 5, W])).toEqual([W, W]);
    expect(taken({ warnings: 5, hardware: FULL, diskFreeBytes: 1 })).toEqual({ hardware: FULL, diskFreeBytes: 1 });
  });

  it("each code of the contract goes through, and one that only a newer device knows", () => {
    const all = [...WARNING_CODES, "from_a_newer_device"].map((code) => ({ ...W, code }));
    expect(got(all)).toEqual(all);
  });

  it("the details that devices send come through whole", () => {
    const list = [
      { path: "demo/a\nb", rule: "control_character" },
      { path: "demo", kept: ["demo/a", "demo/b"], count: 21, reason: "newer" },
      { count: 3, bytes: 5e9, reasons: { size: 2, git: 1 }, paths: ["plugins/x"] },
      { agent: "claude", loginExpiresAt: 1797431405000 },
      {},
      null,
    ].map((details) => ({ ...W, details }));
    expect(got(list)).toEqual(list);
  });

  it("a wrong part of a warning costs only itself, and no device speaks for another", () => {
    expect(got([{ code: "git_locked" }, { code: "git_locked", message: 5, details: [1], deviceId: "dev_other", more: 1 }])).toEqual([{ ...W, message: "", details: null }, { ...W, message: "", details: null }]);
    expect(got([{ ...W, details: { path: "a", odd: [["b"]], deep: { x: { y: 1 } }, n: null, yes: true } }])).toEqual([{ ...W, details: { path: "a", n: null, yes: true } }]);
  });

  it("what is nested without an end costs nothing", () => {
    const deep = (n: number) => "[".repeat(n) + "]".repeat(n);
    expect(got(deep(50_000))).toBeUndefined();
    expect(got(`[{"code":"git_locked","message":"m","details":{"path":"a","x":${deep(50_000)},"y":${'{"y":'.repeat(20_000)}1${"}".repeat(20_000)}}}]`)).toEqual([{ ...W, message: "m", details: { path: "a" } }]);
  });

  it("thousands of them leave the first ones that fit", () => {
    const kept = got(Array.from({ length: 2500 }, (_, i) => ({ ...W, message: `处 ${i}` })))!;
    expect(kept.length).toBeGreaterThan(200);
    expect(kept.map((w) => w.message)).toEqual(kept.map((_, i) => `处 ${i}`));
    const size = utf8Bytes(JSON.stringify(kept));
    expect(size).toBeLessThan(DEFAULTS.deviceWarningsMaxBytes + 500); // the commas
    expect(size).toBeGreaterThan(DEFAULTS.deviceWarningsMaxBytes - 200);
  });

  it("a very long list of paths goes before its warning does, and the warnings after it stay", () => {
    const paths = Array.from({ length: 5000 }, (_, i) => `node_modules/some-package/dist/file-${i}.js`);
    const lost = { ...W, code: "lease_lost_edits", details: { spaceId: "spc_1", cwd: "demo", paths } };
    expect(got([lost, W, { ...W, message: "x".repeat(40_000) }, W])).toEqual([{ ...lost, details: { spaceId: "spc_1", cwd: "demo" } }, W, W]);
  });
});

describe("takeAgents", () => {
  const good = server.status.agents[0] as Json;
  /** As the hub gets them; what is kept fits the contract, whatever came in. */
  function kept(said: unknown): AgentAuthStatus[] {
    const got = takeAgents(JSON.parse(typeof said === "string" ? said : JSON.stringify(said)));
    for (const a of got) expect(problems(a, { $ref: "agents.json#/$defs/AgentAuthStatus" }, "agent"), JSON.stringify(said)).toEqual([]);
    return got;
  }

  it("keeps the contract's own agents whole, and each kind and code", () => {
    for (const list of [server.status.agents, mac.agents]) expect(kept(list)).toEqual(list);
    for (const kind of agents.$defs.AuthKind.enum) expect(kept([{ ...good, kind }])).toEqual([{ ...good, kind }]);
    expect(kept([{ ...good, agent: "myagent2", warnings: WARNING_CODES }])).toEqual([{ ...good, agent: "myagent2", warnings: WARNING_CODES }]);
  });

  it("without a name there is no agent, and no list is none", () => {
    for (const v of [undefined, null, 5, {}, "claude"]) expect(takeAgents(v)).toEqual([]);
    for (const agent of [undefined, null, 5, ["claude"], { a: 1 }, "", "C", "__proto__", "claude code", "a".repeat(33)]) expect(kept([null, 7, [], { ...good, agent }, good]), JSON.stringify(agent)).toEqual([good]);
  });

  it("a wrong field takes the value that says nothing, and the others stay", () => {
    const none = { kind: "other", method: null, ok: false, cliVersion: null, adapterVersion: null, credentialSetAt: null, loginExpiresAt: null, warnings: [], checkedAt: 0 };
    for (const [name, value] of Object.entries(none)) {
      for (const wrong of [undefined, {}, ["none"], "\u0000", 1.5, -1, 1e300]) expect(kept([{ ...good, [name]: wrong }]), `${name} ${JSON.stringify(wrong)}`).toEqual([{ ...good, [name]: value }]);
    }
    expect(kept([{ ...good, ok: "true", cliVersion: "2.1", more: 1, warnings: [null, "constructor", "from_a_newer_device", "api_key_billing", "api_key_billing"] }])).toEqual([{ ...good, ok: false, cliVersion: null, warnings: ["api_key_billing"] }]);
    expect(kept([{ agent: "claude" }])).toEqual([{ agent: "claude", ...none }]);
  });

  it("says how an added agent stands: what is right of it, in the words of the contract", () => {
    const full = {
      ...good, agent: "goose", state: "ready", modes: [{ id: "ask", name: "Ask" }, { id: "all", name: "All" }], phoneModes: ["ask"],
      signIn: [{ id: "web", name: "Browser", where: "here" }], signingIn: true, name: "Goose",
    };
    expect(kept([full])).toEqual([full]);
    const { modes: _m, phoneModes: _p, signIn: _s, signingIn: _i, name: _n, ...bare } = full;
    for (const state of ["installing", "sign_in"]) expect(kept([{ ...bare, state }])).toEqual([{ ...bare, state, ok: false }]);
    for (const state of ["failed", "unsupported"]) expect(kept([{ ...bare, state, problem: "sk-a-key" }])).toEqual([{ ...bare, state, ok: false, problem: "other" }]);
    expect(kept([{ ...bare, state: "from_later", problem: "no_answer" }])).toEqual([{ ...bare, state: "failed", ok: false, problem: "no_answer" }]);
    const messy = { ...bare, modes: [...full.modes, full.modes[0], { id: "x" }, 5, { id: "y".repeat(65), name: "Y" }], phoneModes: ["ask", "ask", "gone", 5], signIn: [{ id: "a", name: "A", where: "anywhere" }], signingIn: "yes", name: "\u202e" };
    expect(kept([messy])).toEqual([{ ...bare, modes: full.modes, phoneModes: ["ask"] }]);
    const [many] = kept([{ ...bare, modes: Array.from({ length: 500 }, (_, i) => ({ id: `m${i}`, name: "处".repeat(500) })) }]);
    expect(many!.modes).toHaveLength(DEFAULTS.deviceAgentModesMax);
    expect(kept([{ ...good, modes: full.modes, signingIn: true }]), "a device from before says none of it").toEqual([good]);
  });

  it("a flood of them, and what is nested without an end, leaves a small list", () => {
    const flood = Array.from({ length: 2000 }, (_, i) => ({ ...good, agent: `a${i}`, method: "处".repeat(50), warnings: WARNING_CODES }));
    const got = kept(flood);
    expect(got.map((a) => a.agent)).toEqual(Array.from({ length: DEFAULTS.deviceAgentsMax }, (_, i) => `a${i}`));
    expect(utf8Bytes(JSON.stringify(got))).toBeLessThan(24 * 1024);
    expect(kept(`[{"agent":"claude","warnings":${"[".repeat(50_000)}${"]".repeat(50_000)}}]`)).toHaveLength(1);
  });

  it("only the time of the check is no news", () => {
    expect(sameAgents([], [])).toBe(true);
    expect(sameAgents([good], [{ ...good, checkedAt: good.checkedAt + 60_000 }])).toBe(true);
    for (const other of [[], [good, good], [{ ...good, ok: false }], [{ ...good, kind: "none" }], [{ ...good, warnings: ["api_key_billing"] }], [{ ...good, cliVersion: "9.9.9" }]] as AgentAuthStatus[][]) {
      expect(sameAgents([good], other), JSON.stringify(other)).toBe(false);
    }
  });
});

describe("showReport", () => {
  it("gives nothing for a device that never reported, and nothing that it does not name", () => {
    for (const none of [null, undefined, {}]) expect(showReport(none)).toEqual({});
    const later = { hardware: FULL, diskFreeBytes: 0, powers: ["x"], host: "h" } as unknown as Report;
    expect(Object.keys(showReport(later))).toEqual(["hardware", "diskFreeBytes"]);
  });
});

describe("the graphics card of a server", () => {
  const ready = gpuReady.gpu as GpuReport;
  const restart = gpuRestart.status.gpu as GpuReport;

  it("comes through whole, and a page sees it", () => {
    for (const gpu of [ready, gpuOff.gpu as GpuReport, restart, { ...restart, reason: "lost" }]) {
      const report = taken({ gpu });
      expect(report).toEqual({ gpu });
      expect(showReport(report)).toEqual({ gpu });
    }
    const whole = takeReport(gpuRestart.status);
    expect([whole.gpu, whole.power === undefined]).toEqual([restart, false]);
  });

  it("a wrong field that can be absent costs only itself", () => {
    const wrong: Record<string, unknown[]> = {
      reason: ["Lost", "a b", "x".repeat(41), "lost\n", 5, null],
      memoryMb: [0, 1.5, 2 ** 30 + 1, "23034"],
      driver: ["580;rm", "v580", "5".repeat(33), "580\n"],
      cuda: [0, 1001, "13"],
      restart: ["now", "owner", "anybody"], // of a card that is ready
    };
    for (const [name, values] of Object.entries(wrong)) {
      for (const v of values) expect(taken({ diskFreeBytes: 5, gpu: { ...ready, [name]: v } }), `${name} ${v}`).toEqual({ diskFreeBytes: 5, gpu: without(ready, name) });
    }
  });

  it("a wrong or missing field that has to be there leaves no card, and the rest of the report", () => {
    const wrong: Record<string, unknown[]> = {
      state: [5, null],
      maker: ["intel", "NVIDIA", {}],
      card: ["", "NVIDIA\nL4", "NVIDIA L4\n", "L4\u001b[31m", "L".repeat(DEFAULTS.gpuTextMaxChars + 1), "\u202eL4", ["NVIDIA L4"]],
      count: [0, 1025, 1.5, "1"],
      line: ["", "ready\nrm -rf", "ready\r", "ready\n", "caf\u00e9", "\u2028", "l".repeat(DEFAULTS.gpuLineMaxChars + 1), 5],
      at: [-1, 1.5, "now"],
    };
    for (const [name, values] of Object.entries(wrong)) {
      expect(taken({ diskFreeBytes: 5, gpu: without(ready, name) }), name).toEqual({ diskFreeBytes: 5 });
      for (const v of values) expect(taken({ diskFreeBytes: 5, gpu: { ...ready, [name]: v } }), `${name} ${JSON.stringify(v)}`).toEqual({ diskFreeBytes: 5 });
    }
    for (const v of [undefined, "anybody", null]) expect(takeGpu({ ...restart, restart: v })).toBeUndefined();
    for (const v of [null, [], [ready], "ready", 5]) expect(taken({ diskFreeBytes: 5, gpu: v })).toEqual({ diskFreeBytes: 5 });
  });

  it("a state of a newer server is one that does not work, and no other key gets in", () => {
    expect(takeGpu({ ...restart, state: "resting" })).toEqual({ ...without(restart, "restart"), state: "unavailable" });
    expect(takeGpu({ ...ready, path: "/var/lib/lunafold", key: "k" })).toEqual(ready);
  });

  it("the longest report fits, and a report without a card takes the last one away", () => {
    const long = { ...ready, card: "L".repeat(DEFAULTS.gpuTextMaxChars), line: "l".repeat(DEFAULTS.gpuLineMaxChars) };
    const last = taken({ hardware: FULL, gpu: long });
    expect(last.gpu).toEqual(long);
    const next = taken({ hardware: FULL }, last);
    expect(next).toEqual({ hardware: FULL });
    expect(sameReport(last, next)).toBe(false);
    expect(sameReport(taken({ gpu: ready }), taken({ gpu: ready }))).toBe(true);
    expect(sameReport(taken({ gpu: ready }), taken({ gpu: { ...ready, at: ready.at + 1 } }))).toBe(false);
  });
});

describe("sameReport", () => {
  const at = (free?: number, hw: object = FULL): Report => taken({ hardware: hw, diskFreeBytes: free });

  it("free disk is news from 1 GiB or 2 percent on, whichever is more, up and down", () => {
    for (const [was, step] of [[10 * GIB, GIB], [50 * GIB, GIB], [100 * GIB, 2 * GIB], [1000 * GIB, 20 * GIB]] as const) {
      for (const way of [1, -1]) {
        expect(sameReport(at(was), at(was + way * (step - 1))), `${was} ${way}`).toBe(true);
        expect(sameReport(at(was), at(was + way * step)), `${was} ${way}`).toBe(false);
      }
    }
  });

  it("a disk that is full, or is no longer, is news however little that is", () => {
    expect(sameReport(at(0), at(0))).toBe(true);
    for (const little of [1, 4096, 0.9 * GIB, 5 * GIB].map(Math.floor)) {
      expect(sameReport(at(little), at(0)), `${little}`).toBe(false);
      expect(sameReport(at(0), at(little)), `${little}`).toBe(false);
    }
  });

  it("other hardware is news, and so is a value that comes or goes", () => {
    expect(sameReport(at(GIB), at(GIB, { ...FULL, memoryBytes: 32 * GIB }))).toBe(false);
    expect(sameReport(at(GIB), at(GIB, { ...FULL, gpus: [...FULL.gpus, ...FULL.gpus] }))).toBe(false);
    expect(sameReport(at(GIB), at(GIB, without(FULL, "xcode")))).toBe(false);
    expect(sameReport(at(GIB), at())).toBe(false);
    expect(sameReport(at(), at(0))).toBe(false);
    for (const none of [null, undefined, {}]) {
      expect(sameReport(none, {})).toBe(true);
      expect(sameReport(none, at())).toBe(false);
      expect(sameReport(none, at(0, {}))).toBe(false);
    }
  });

  it("the order of the fields is no news, and a field that is added to Report later is", () => {
    expect(sameReport({ hardware: Object.fromEntries(Object.entries(FULL).reverse()) }, at())).toBe(true);
    expect(sameReport(at(), { ...at(), host: "h" } as Report)).toBe(false);
  });

  /** What the hub does with each status: it keeps the shown report while the next one is no news. */
  function follow(shown: Report | null, status: object): Report | null {
    const next = taken(status, shown ?? undefined);
    return sameReport(shown, next) ? shown : next;
  }

  it("a server that writes files wakes a page seldom, and a disk that fills slowly is told in the end", () => {
    let shown = follow(null, { hardware: FULL, diskFreeBytes: 40 * GIB });
    let news = 0;
    for (let i = 1; i <= 1000; i++) {
      const next = follow(shown, { hardware: FULL, diskFreeBytes: 40 * GIB - i * (10 * 2 ** 20) }); // 10 MiB a minute
      if (next !== shown) news++;
      shown = next;
      expect(Math.abs(shown!.diskFreeBytes! - (40 * GIB - i * (10 * 2 ** 20)))).toBeLessThan(GIB);
    }
    expect(news).toBe(9); // 1 GiB is 103 steps
  });

  it("the next report of an older version, without these fields, takes the free disk away and leaves the hardware", () => {
    const shown = follow(null, { hardware: FULL, diskFreeBytes: GIB });
    const older = { sync: { namespaces: [], guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 5, warnings: [] };
    expect(showReport(follow(shown, older))).toEqual({ hardware: FULL });
  });

  it("a warning that comes, goes or says something else is news", () => {
    const warned = (...messages: string[]) => taken({ hardware: FULL, warnings: messages.map((message) => ({ code: "git_locked", message, details: { path: message } })) });
    expect(sameReport(warned("a"), warned("a"))).toBe(true);
    for (const [was, is] of [[warned(), warned("a")], [warned("a"), warned()], [warned("a"), warned("b")], [warned("a"), warned("a", "b")]] as const) expect(sameReport(was, is)).toBe(false);
  });
});
