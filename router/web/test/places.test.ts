import { describe, expect, it } from "vitest";
import type { Device } from "../src/contract.ts";
import { machinesOf, type Machine } from "../src/state/machines.ts";
import { canBeKept, emptyServer, placeOf, serversOf } from "../src/state/places.ts";
import type { ProjectView } from "../src/state/projects.ts";
import { device, power, serverDevice, status } from "./helpers/hub.ts";

// Where the files of a project are (src/state/places.ts; contracts/DECISIONS.md D-1064): by the hub's word alone.

const SEEN = 1_797_431_405_000;
const mac = (name = "MacBook Air", patch: Partial<Device> = {}) => device({ deviceId: `dev_${name}`, name, lastSeenAt: SEEN, ...patch });
const box = (name: string, patch: Partial<Device> = {}) => serverDevice({ deviceId: `dev_${name}`, name, lastSeenAt: SEEN, presence: "online", fileSync: { reportedAt: SEEN, state: "in_sync", up: 0, down: 0 }, ...patch });
/** The machines as the page has them; the first server is the one that the hub has set up. */
function all(...devices: Device[]): Machine[] {
  const first = devices.find((d) => d.kind === "machine");
  return machinesOf(status({ devices, machine: first ? power({ deviceId: first.deviceId }) : power({ provider: "none", state: "not_configured", deviceId: null }) }));
}
const project = (servers: readonly string[] | null, name = "demo"): ProjectView => ({ id: name, hubId: name, spaceId: "spc", root: name, name, kind: "repository", missing: false, lastActivityAt: null, servers, href: "#/p/x" });
const every = project(null);
const PC = mac("My PC", { primary: false });
const names = (list: readonly Machine[]) => list.map((m) => m.name);

describe("where a project is", () => {
  it("without a server: the name of the one computer, or all of them", () => {
    expect(placeOf(every, all(mac()))).toBe("MacBook Air");
    expect(placeOf(project([]), all(mac()))).toBe("MacBook Air");
    expect(placeOf(every, all(mac(), PC))).toBe("All computers");
    expect(placeOf(every, [])).toBe("");
  });

  it("names every server that is set up when the hub names none, two by name and more as a number", () => {
    const five = ["a", "b", "c", "d", "e"].map((n) => box(n));
    expect(placeOf(every, all(mac(), box("gpu-box")))).toBe("All computers + gpu-box");
    expect(placeOf(every, all(mac(), PC, box("gpu-box"), box("nas")))).toBe("All computers + gpu-box + nas");
    expect(placeOf(every, all(mac(), ...five))).toBe("All computers + 5 servers");
    expect(names(serversOf(every, all(mac(), ...five)))).toEqual(["a", "b", "c", "d", "e"]);
    expect(placeOf(every, all(box("gpu-box")))).toBe("gpu-box");
  });

  it("names only the servers that the hub names", () => {
    const here = all(mac(), box("gpu-box"), box("nas"), box("web"));
    expect(placeOf(project(["dev_nas"]), here)).toBe("All computers + nas");
    expect(placeOf(project([]), here)).toBe("All computers");
    expect(placeOf(project(["dev_nas", "dev_web", "dev_gpu-box"]), here)).toBe("All computers + 3 servers");
    // One that was removed, or that this page does not know yet.
    expect(names(serversOf(project(["dev_nas", "dev_gone"]), here))).toEqual(["nas"]);
    expect(names(serversOf(project(["dev_nas"]), all(mac(), box("gpu-box"), box("nas", { revokedAt: SEEN }))))).toEqual([]);
  });

  it("counts a server that is off, and none that is still being added", () => {
    expect(placeOf(every, all(mac(), box("gpu-box", { presence: "offline" })))).toBe("All computers + gpu-box");
    expect(placeOf(every, all(mac(), box("gpu-box", { lastSeenAt: null, presence: "offline" })))).toBe("MacBook Air");
    const noDevice = machinesOf(status({ devices: [mac()], machine: power({ deviceId: null, state: "offline" }) }));
    expect(names(noDevice)).toHaveLength(2);
    expect(placeOf(every, noDevice)).toBe("MacBook Air");
  });

  it("counts a computer once it has said hello, and the first one before that too", () => {
    const new_ = mac("Studio", { primary: false, lastSeenAt: null, presence: "offline" });
    expect(placeOf(every, all(mac(), new_))).toBe("MacBook Air");
    expect(placeOf(every, all(new_))).toBe("Studio");
  });
});

describe("a server without a project", () => {
  const here = all(mac(), box("gpu-box"), box("nas"), box("new", { lastSeenAt: null, presence: "offline" }));
  const empty = (...projects: ProjectView[]) => names(here.filter((m) => emptyServer(m, projects)));

  it("is one that no project names, and only a hub that names servers can say so", () => {
    expect(empty(project(["dev_gpu-box"]), project([], "api"))).toEqual(["nas"]);
    expect(empty(project([]))).toEqual(["gpu-box", "nas"]);
    expect(empty(project(["dev_gpu-box"]), project(["dev_nas", "dev_gpu-box"], "api"))).toEqual([]);
    // The linked folder itself is the page's own view of it, which names none.
    expect(empty(project(["dev_gpu-box"]), project(null, "dev"))).toEqual(["nas"]);
  });

  it("is never told by a hub that names none, nor without a project at all", () => {
    expect(empty(every)).toEqual([]);
    expect(empty()).toEqual([]);
  });

  it("is never one that has not said yet how its files stand: the hub names a server once it has", () => {
    const [, just] = all(mac(), box("nas", { fileSync: undefined }));
    expect(emptyServer(just!, [project([])])).toBe(false);
  });
});

describe("a project that one computer keeps", () => {
  it("is on that computer, whatever machines there are", () => {
    expect(placeOf({ ...every, keptOn: "MacBook Air" }, all(mac(), PC, box("gpu-box")))).toBe("Only on MacBook Air");
    // The computer was removed: its name stays.
    expect(placeOf({ ...every, keptOn: "Old Mac" }, [])).toBe("Only on Old Mac");
  });

  it("can be a repository or a folder of the hub's list, never the linked folder, a worktree or one that this page found", () => {
    expect(canBeKept(every)).toBe(true);
    expect(canBeKept({ ...every, kind: "folder" })).toBe(true);
    expect(canBeKept({ ...every, kind: "worktree" })).toBe(false);
    expect(canBeKept({ ...every, kind: "workspace", root: "" })).toBe(false);
    expect(canBeKept({ ...every, hubId: null })).toBe(false);
  });
});
