// @vitest-environment happy-dom
import { describe, expect, it } from "vitest";
import { valuesYesText, type ValuesFile, type ValuesProject, type ValuesView, type ValuesYes } from "../../../contracts/ts/src/values.ts";
import type { ProjectView } from "../src/state/projects.ts";
import { askValuesFor, startedIn, takeBackText, valuesAskedFor, valuesOn, valuesProjectName } from "../src/state/values.ts";

// The values on a server's page (values.md §5.4, §5.6, §6.1): which projects have a row, whether they were given, and
// which computer has to wake up first.

const SPACE = "spc_1";
const KEY = `B${"C".repeat(86)}`;
const OLD_KEY = `B${"D".repeat(86)}`;
const SERVER = { deviceId: "dev_server", sealKey: KEY };
const MAC = "dev_mac";
const shop: ValuesProject = { spaceId: SPACE, root: "shop" };
const api: ValuesProject = { spaceId: SPACE, root: "work/api" };

const file = (project: ValuesProject, name: string, names: string[], sealedFor: string | null = KEY): ValuesFile => ({
  ...project,
  name,
  names,
  by: MAC,
  at: 1,
  copies: sealedFor === null ? [] : [{ to: SERVER.deviceId, version: 1, sealKey: sealedFor, by: MAC, at: 1 }],
});
const yes = (project: ValuesProject | null, deviceId: string | null, key = KEY, yesId = "yes_1"): ValuesYes => ({
  yesId,
  statement: valuesYesText({ lunafold: "values-yes", v: 1, deploymentId: "dep_1", passkeyId: "psk_1", project, deviceId, keys: [{ deviceId: SERVER.deviceId, sealKey: key }], at: 1, nonce: "n" }),
  clientDataJSON: "",
  authenticatorData: "",
  signature: "",
});
const rows = (view: ValuesView, worked: ValuesProject[] = [], awake = true) =>
  valuesOn(view, SERVER, worked, () => awake).map((v) => [v.project.root, v.names, v.yeses.map((y) => y.yesId), v.waitsFor]);

describe("values on a server", () => {
  it("lists what the owner gave, and what a session ran without; nothing else", () => {
    const files = [file(shop, ".env.local", ["B"]), file(shop, ".env", ["A"]), file(api, ".env", ["C"]), file({ spaceId: SPACE, root: "other" }, ".env", ["D"])];
    expect(rows({ files, yeses: [yes(shop, SERVER.deviceId)] }, [api])).toEqual([
      ["shop", 2, ["yes_1"], null],
      ["work/api", 1, [], null],
    ]);
    expect(valuesOn({ files, yeses: [yes(shop, SERVER.deviceId)] }, SERVER, [], () => true)[0]!.files.map((f) => f.name)).toEqual([".env", ".env.local"]);
    expect(rows({ files: [], yeses: [yes(shop, SERVER.deviceId)] }, [shop])).toEqual([]);
    // A file without a name in it asks for nothing.
    expect(rows({ files: [file(shop, ".env", [])], yeses: [] }, [shop])).toEqual([]);
  });

  it("takes a yes for the server's present key only", () => {
    const files = [file(shop, ".env", ["A"], null)];
    expect(rows({ files, yeses: [yes(shop, SERVER.deviceId, OLD_KEY)] }, [shop])).toEqual([["shop", 1, [], null]]);
    expect(rows({ files, yeses: [yes(shop, "dev_other")] }, [shop])).toEqual([["shop", 1, [], null]]);
  });

  it("counts a yes that vouches for no key of this server once a copy for its key is there, as the server itself asks (values.md §3.3, §6.1)", () => {
    for (const later of [yes(shop, null, OLD_KEY), yes(null, null, OLD_KEY), yes(null, null), yes(null, SERVER.deviceId)]) {
      expect(rows({ files: [file(shop, ".env", ["A"], null)], yeses: [later] }, [shop])).toEqual([["shop", 1, [], null]]);
      expect(rows({ files: [file(shop, ".env", ["A"])], yeses: [later] })).toEqual([["shop", 1, ["yes_1"], null]]);
    }
    expect(rows({ files: [file(shop, ".env", ["A"], null)], yeses: [yes(shop, null)] })).toMatchObject([["shop", 1, ["yes_1"], {}]]);
  });

  it("names the computer whose values are not there yet, one that sleeps first, and nothing once the copies are there", () => {
    const view = { files: [file(shop, ".env", ["A"], null)], yeses: [yes(shop, SERVER.deviceId)] };
    expect(rows(view, [], false)).toEqual([["shop", 1, ["yes_1"], { computer: MAC, awake: false }]]);
    expect(rows(view, [], true)).toEqual([["shop", 1, ["yes_1"], { computer: MAC, awake: true }]]);
    expect(rows({ ...view, files: [file(shop, ".env", ["A"])] }, [], false)).toEqual([["shop", 1, ["yes_1"], null]]);
    const both = { ...view, files: [...view.files, { ...file(shop, ".env.local", ["B"], null), by: "dev_pc" }] };
    expect(valuesOn(both, SERVER, [], (id) => id === MAC)[0]!.waitsFor).toEqual({ computer: "dev_pc", awake: false });
  });

  it("leaves a statement alone that is not in its one form", () => {
    const broken = { ...yes(shop, SERVER.deviceId), statement: "{}" };
    expect(rows({ files: [file(shop, ".env", ["A"])], yeses: [broken] })).toEqual([]);
  });

  it("says what taking back does, also where the yes was for more", () => {
    const back = (...yeses: ValuesYes[]) => takeBackText(valuesOn({ files: [file(shop, ".env", ["A"])], yeses }, SERVER, [], () => true)[0]!, "shop", "build-box");
    const stays = "What a program has read already stays with it: change a secret that must end.";
    expect(back(yes(shop, SERVER.deviceId))).toBe(`build-box takes them out of the files of shop. ${stays}`);
    expect(back(yes(shop, null))).toBe(`You gave them for shop on all your machines, so they are taken out everywhere there. ${stays}`);
    expect(back(yes(null, SERVER.deviceId))).toBe(`You gave them for every project on build-box, so they are taken out everywhere there. ${stays}`);
    expect(back(yes(null, null))).toBe(`You gave them for every project on all your machines, so they are taken out everywhere there. ${stays}`);
  });

  it("calls a project by the owner's name for it, else by its folder", () => {
    const projects = [{ spaceId: SPACE, root: "shop", name: "The shop" }] as unknown as ProjectView[];
    expect([valuesProjectName(shop, projects), valuesProjectName(api, projects)]).toEqual(["The shop", "api"]);
    // Another project with that name: then its path says which one it is.
    const twins = ["work/api", "play/api"].map((root) => ({ spaceId: SPACE, root, name: "api" })) as unknown as ProjectView[];
    expect(valuesProjectName(api, twins)).toBe("work/api");
  });

  it('calls the linked folder itself "dev" in a sentence, and "All of dev" only where a project has that name too', () => {
    const top = { spaceId: SPACE, root: "" };
    const all = [{ ...top, name: "dev" }, { spaceId: SPACE, root: "shop", name: "shop" }] as unknown as ProjectView[];
    expect(valuesProjectName(top, all)).toBe("dev");
    const twin = { spaceId: SPACE, root: "tools/dev", name: "dev" };
    const both = [...all, twin as unknown as ProjectView];
    expect([valuesProjectName(top, both), valuesProjectName(twin, both)]).toEqual(["All of dev", "tools/dev"]);
  });
});

describe("the projects that a job brings to a server's page", () => {
  const view = (root: string): ProjectView => ({ id: root, hubId: root, spaceId: SPACE, root, name: root || "dev", kind: "folder", missing: false, lastActivityAt: null, servers: null, href: "" });
  const projects = [view("shop"), view("work/api"), view("")];
  const job = (cwd: string, deviceId = SERVER.deviceId) => ({ jobId: "job_1", spaceId: SPACE, cwd, deviceId, startedAt: 1, endedAt: null, asOf: 1, waits: "env" as const });

  it("are those of its folder, on this server only", () => {
    const worked = startedIn([job("shop/web"), job("work/api", "dev_other")], SERVER.deviceId, projects);
    expect(worked).toEqual([expect.objectContaining(shop)]);
    const values: ValuesView = { files: [file(shop, ".env", ["A"], null), file(api, ".env", ["B"], null)], yeses: [] };
    expect(valuesOn(values, SERVER, [], () => true)).toEqual([]);
    expect(valuesOn(values, SERVER, worked, () => true).map((v) => [v.project.root, v.yeses])).toEqual([["shop", []]]);
  });

  it("are asked for once, by the tap on the line that needs the yes", () => {
    const all = valuesOn({ files: [file(shop, ".env", ["A"], null)], yeses: [] }, SERVER, [shop], () => true);
    const asked = (deviceId = SERVER.deviceId, of = all) => valuesAskedFor(of, deviceId, projects)?.project.root ?? null;
    expect(asked()).toBeNull();
    askValuesFor(job("shop/web"));
    // Another server's page, and one whose values have not come yet, leave it.
    expect(asked("dev_other")).toBeNull();
    expect(asked(SERVER.deviceId, [])).toBeNull();
    expect(asked()).toBe("shop");
    expect(asked()).toBeNull();
    // They were given meanwhile.
    askValuesFor(job("shop"));
    expect(asked(SERVER.deviceId, valuesOn({ files: [file(shop, ".env", ["A"])], yeses: [yes(shop, SERVER.deviceId)] }, SERVER, [], () => true))).toBeNull();
    expect(asked()).toBeNull();
  });

  it("are asked for on the page that the tap opened, and on no later visit", () => {
    const all = valuesOn({ files: [file(shop, ".env", ["A"], null)], yeses: [] }, SERVER, [shop], () => true);
    const asked = (of = all) => valuesAskedFor(of, SERVER.deviceId, projects)?.project.root ?? null;
    const visit = (hash: string) => {
      location.hash = hash;
      window.dispatchEvent(new Event("hashchange"));
    };
    const page = `#/machines/${SERVER.deviceId}`;
    visit("#/");
    // While the hub knows no values of the project nothing is asked. They come while he is there: then it is.
    askValuesFor(job("shop"));
    visit(page);
    expect(asked([])).toBeNull();
    visit(`${page}?doc=shop`);
    expect(asked()).toBe("shop");
    // He has left: the next visit is for another reason.
    visit("#/");
    askValuesFor(job("shop"));
    visit(page);
    expect(asked([])).toBeNull();
    visit("#/machines");
    visit(page);
    expect(asked()).toBeNull();
  });
});
