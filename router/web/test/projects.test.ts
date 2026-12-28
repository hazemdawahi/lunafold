import { afterEach, describe, expect, it } from "vitest";
import type { Project } from "../src/contract.ts";
import { onViewerMessage, app } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { agentAndModel, modelGroups, modelOf, models, noteModel } from "../src/state/models.ts";
import { projectAt, projectByAddress, projectInWords, projectName, projectOf, projectsOf, renameProject } from "../src/state/projects.ts";
import { startsWith } from "../src/state/start.ts";
import { setFetch } from "../src/api/http.ts";
import { json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, NS, serverDevice, session, status } from "./helpers/hub.ts";

// Projects from today's hub and from one that knows them (src/state/projects.ts), the model of a session, and what the
// next session in a project starts with (src/state/start.ts).

const spaces = { spaces: [{ ...status().spaces[0]!, spaceId: NS, name: "dev" }] };
const at = (sessionId: string, cwd: string, lastActivityAt: number) => session({ sessionId, cwd, lastActivityAt, spaceId: NS });
const names = (list: ReturnType<typeof projectsOf>) => list.map((p) => [p.name, p.root, p.href]);

describe("projectsOf", () => {
  it("finds the folders where sessions ran; one inside another belongs to the outer one, and the linked folder comes last", () => {
    const list = projectsOf(spaces, byId(at("a", "shop/web", 5), at("b", "shop", 3), at("c", "lunafold", 9), at("d", "", 20), at("e", "shopping", 1)));
    expect(names(list)).toEqual([
      ["lunafold", "lunafold", `#/p/${NS}?root=lunafold`],
      ["shop", "shop", `#/p/${NS}?root=shop`],
      ["shopping", "shopping", `#/p/${NS}?root=shopping`],
      ["dev", "", `#/p/${NS}`],
    ]);
    expect(list[1]!.lastActivityAt).toBe(5);
    expect(projectName(list[3]!)).toBe("All of dev");
    // In a sentence: "the packages of dev".
    expect([list[0]!, list[3]!, { name: "" }].map(projectInWords)).toEqual(["lunafold", "dev", "your folder"]);
  });

  it("gives a session's folder a place before the status has come", () => {
    expect(names(projectsOf(null, byId(at("a", "shop", 5))))).toEqual([["shop", "shop", `#/p/${NS}?root=shop`], ["", "", `#/p/${NS}`]]);
  });

  const hub: Project[] = [
    { projectId: "prj_01m4ct3ve8hmpcbsmmqz5y9jyz", spaceId: NS, root: "", kind: "workspace", name: "dev", mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt: null },
    { projectId: "prj_shop", spaceId: NS, root: "shop", kind: "repository", name: "The shop", mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt: 2 },
    { projectId: "prj_quiet", spaceId: NS, root: "notes", kind: "repository", name: "notes", mainProjectId: null, parentProjectId: null, state: "missing", lastActivityAt: null },
  ];

  it("takes the hub's own projects when it sends them, with their names, and the newest activity the page knows", () => {
    const sessions = byId({ ...at("a", "elsewhere", 7), projectId: "prj_shop" } as never);
    const list = projectsOf(spaces, sessions, { [NS]: hub });
    expect(list.map((p) => [p.hubId, p.name, p.missing, p.lastActivityAt, p.href])).toEqual([
      ["prj_shop", "The shop", false, 7, "#/p/prj_shop"],
      ["prj_quiet", "notes", true, null, "#/p/prj_quiet"],
      ["prj_01m4ct3ve8hmpcbsmmqz5y9jyz", "dev", false, null, "#/p/prj_01m4ct3ve8hmpcbsmmqz5y9jyz"],
    ]);
    // The hub's word for a session counts, not its folder.
    expect(projectOf(sessions.a!, list)?.hubId).toBe("prj_shop");
  });

  it("finds the innermost project of a path, and a project by both of its addresses", () => {
    const list = projectsOf(spaces, {}, { [NS]: [...hub, { ...hub[1]!, projectId: "prj_web", root: "shop/web", name: "web" }] });
    expect(["shop/web/src", "shop/api", "shopping", ""].map((p) => projectAt(NS, p, list)?.root)).toEqual(["shop/web", "shop", "", ""]);
    expect(projectAt("spc_other", "shop", list)).toBeNull();
    // An address from before the hub had projects opens the hub's own.
    expect(projectByAddress(NS, "shop", list)?.hubId).toBe("prj_shop");
    expect(projectByAddress("prj_web", "", list)?.name).toBe("web");
    expect(projectByAddress("prj_gone", "", list)).toBeNull();
  });

  it("replaces a folder's list with each message, and renames only what the hub has", async () => {
    onViewerMessage({ v: 1, type: "projects.changed", ts: 1, spaceId: NS, projects: hub } as never);
    expect(app.get().projects[NS]).toHaveLength(3);
    const sent: unknown[] = [];
    setFetch(async (input, init) => {
      sent.push([init.method, input, JSON.parse(String(init.body))]);
      return json(200, { ...hub[1], name: "Shop" });
    });
    const [shop] = projectsOf(spaces, {}, app.get().projects);
    await renameProject(shop!, "Shop");
    expect(sent).toEqual([["PATCH", "/v1/projects/prj_shop", { name: "Shop" }]]);
    expect(app.get().projects[NS]!.map((p) => p.name)).toEqual(["dev", "Shop", "notes"]);
    await expect(renameProject(projectsOf(spaces, byId(at("a", "shop", 1)))[0]!, "x")).rejects.toThrow("Your hub cannot rename a project yet.");
    expect(sent).toHaveLength(1);
  });
  afterEach(() => app.set({ projects: {} }));
});

describe("the model of a session", () => {
  afterEach(() => models.set({ seen: {} }));
  const option = { id: "model", name: "Model", type: "select", category: "model", currentValue: "sonnet", options: [{ value: "opus", name: "Opus 5.6", description: "For hard work" }, { value: "sonnet", name: "Sonnet 5.6" }] };

  it("is what an open session says, then what was last seen for it, else the agent's name", () => {
    const s = session({ configOptions: [option] as never });
    expect(modelOf(s, s)).toEqual({ agent: "Claude", label: "Sonnet 5.6", known: true });
    expect(modelOf(s)).toEqual({ agent: "Claude", label: "Claude", known: false });
    noteModel(s);
    expect(modelOf(s, null, models.get().seen).label).toBe("Sonnet 5.6");
    expect(modelOf({ sessionId: "x", agent: "codex" }).label).toBe("Codex");
  });

  it("lists the models, also from groups, and nothing for what it does not understand", () => {
    const models = (o: unknown) => modelGroups(session({ configOptions: o as never })).flatMap((g) => g.models.map((m) => [m.id, m.name, m.note, m.current]));
    const flat = [["opus", "Opus 5.6", "For hard work", false], ["sonnet", "Sonnet 5.6", null, true]];
    expect(models([option])).toEqual(flat);
    expect(models([{ ...option, options: [{ group: "claude", name: "Claude", options: option.options }] }])).toEqual(flat);
    for (const odd of [null, [], [{ id: "mode", options: option.options }], [{ ...option, options: "many" }], [{ ...option, options: [null, 3, { value: "" }] }]]) expect(models(odd)).toEqual([]);
  });

  it("groups them by agent, the session's own first, and says agent and model in one name", () => {
    const s = session({ configOptions: [option] as never });
    expect(modelGroups(s, ["codex", "claude"]).map((g) => [g.agent, g.name, g.models.length])).toEqual([["claude", "Claude", 2], ["codex", "Codex", 0]]);
    expect(modelGroups(session({ configOptions: null }), ["claude"])).toEqual([]);
    expect(agentAndModel(modelOf(s, s))).toBe("Claude Sonnet 5.6");
    expect(agentAndModel(modelOf(s))).toBe("Claude");
    expect(agentAndModel({ agent: "Claude", label: "Claude Opus", known: true })).toBe("Claude Opus");
  });
});

describe("what the next session starts with", () => {
  const machines = machinesOf(status({ devices: [device({ presence: "online" }), serverDevice()] }));

  it("is the agent, the model and the machine used last in its project", () => {
    const onLaptop = { where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP } as const;
    const sessions = byId(at("a", "shop", 5), { ...at("b", "shop", 9), agent: "codex" }, { ...at("c", "lunafold", 20), ...onLaptop }, { ...at("d", "shop", 3), agent: "codex" });
    const projects = projectsOf(spaces, sessions);
    const start = (cwd: string | null) => {
      const s = startsWith(cwd === null ? null : { spaceId: NS, cwd }, { sessions, projects, machines, seen: { a: "Opus", d: "Large", c: "Sonnet" } });
      return [s.agent, s.model, s.machine?.name];
    };
    // The newest session of the project says the agent; its own model is not known, so an older one's of that agent is.
    expect(start("shop")).toEqual(["codex", "Large", "build-box"]);
    expect(start("lunafold/app")).toEqual(["claude", "Sonnet", "Studio MacBook"]);
    expect(start(null)).toEqual(["claude", "Sonnet", "Studio MacBook"]);
  });

  it("is the first agent and no model where nothing has run", () => {
    expect(startsWith({ spaceId: NS, cwd: "new" }, { sessions: {}, projects: projectsOf(spaces, {}), machines: [], seen: {} })).toEqual({ agent: "claude", model: null, machine: null });
  });
});
