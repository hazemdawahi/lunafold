import { describe, expect, it } from "vitest";
import { valuesYesText, type ValuesFile, type ValuesProject, type ValuesView, type ValuesYes } from "../../../contracts/ts/src/values.ts";
import type { ProjectView } from "../src/state/projects.ts";
import { takeBackText, valuesOn, valuesProjectName } from "../src/state/values.ts";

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
});
