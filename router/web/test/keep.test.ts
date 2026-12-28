import { afterEach, describe, expect, it } from "vitest";
import kept from "../../../contracts/examples/files-api/KeepAnswer.json";
import never from "../../../contracts/examples/files-api/KeepAnswer.never-in-the-hub.json";
import refused from "../../../contracts/examples/files-api/KeepAnswer.refused.json";
import stopping from "../../../contracts/examples/files-api/KeepAnswer.stopping.json";
import folder from "../../../contracts/examples/files-api/KeptFolder.json";
import lock from "../../../contracts/examples/state/Lock.kept.json";
import { ApiError, describeError, networkError } from "../src/api/errors.ts";
import type { Device, KeepAnswer, KeepReason, KeptFolder } from "../src/contract.ts";
import { app, onViewerMessage, signedOut } from "../src/state/app.ts";
import { answerWords, failWords, whyNot } from "../src/state/keepWords.ts";
import { device } from "./helpers/hub.ts";

// A project that one computer keeps (contracts/keep-here.md): the words of a computer's answer, and what the page holds of the
// folders that the hub has closed. The rows and the menu are in dashboard.test.tsx and in e2e/keep-cases.ts.

const says = (a: unknown) => answerWords(a as KeepAnswer, "ml-training", "MacBook Air");

describe("the words of an answer", () => {
  it("says what has happened, and speaks of other copies only where there are some", () => {
    expect(says(kept)).toBe("ml-training is only on MacBook Air now. The copies on your other machines stay there and stop syncing. Your hub still has the old copy.");
    expect(says({ state: "kept", hubCopy: true })).toBe("ml-training is only on MacBook Air now. Your hub still has the old copy.");
    expect(says(never)).toBe("ml-training is only on MacBook Air now.");
  });

  it("says why not, with the machine", () => {
    const why = (reason: KeepReason) => says({ ...refused, reason });
    expect(why("session")).toBe("A session is working in ml-training on gpu-box. Stop it first.");
    expect(why("command")).toBe("A command is running in ml-training on gpu-box. Wait for it or stop it first.");
    expect(why("results")).toBe("Results from gpu-box are still on their way to ml-training. Try again when they are here.");
    expect(why("review")).toBe("A change in ml-training waits for your yes. Answer it first.");
    expect(why("new" as never)).toBe("Not possible right now.");
  });

  it("says that the rest follows, or only what it waits for", () => {
    expect(says({ state: "stopping" })).toBe("Nothing of ml-training goes up any more. The rest follows by itself.");
    expect(says(stopping)).toBe("A command is running in ml-training on gpu-box. Wait for it or stop it first.");
  });

  it("tells a computer that is silent from a hub that is away, and a folder that cannot stay alone from both", () => {
    expect(failWords(new ApiError(503, { code: "unavailable" }), "MacBook Air", "src")).toBe("MacBook Air does not answer. Try again.");
    expect(failWords(new ApiError(501, { code: "not_supported" }), "My PC", "src")).toBe("Update Lunafold on My PC.");
    expect(failWords(new ApiError(422, { code: "invalid_request" }), "MacBook Air", "src")).toBe("src is part of another project, so it cannot stay on MacBook Air alone.");
    expect(failWords(networkError(null), "MacBook Air", "src")).toBeNull();
    expect(failWords(new ApiError(404, { code: "not_found" }), "MacBook Air", "src")).toBeNull();
  });

  it("says why a computer cannot be asked: it is off, or its Lunafold is older", () => {
    const on = (patch: Partial<Device>) => whyNot({ device: device({ presence: "online", capabilities: ["keep_here"], ...patch }) }, "My PC");
    expect(on({})).toBeUndefined();
    expect(on({ capabilities: ["data"] })).toBe("Update Lunafold on My PC");
    expect(on({ capabilities: undefined })).toBe("Update Lunafold on My PC");
    expect(on({ presence: "sleeping", capabilities: [] })).toBe("Off now");
    expect(whyNot({ device: null }, "My PC")).toBe("Off now");
  });

  it("says who keeps a folder that takes no change, and leaves another lock as it was", () => {
    const locked = (details: object) => describeError(new ApiError(423, { code: "locked", details: details as never }));
    expect(locked({ path: "ml-training/a.py", lock })).toBe("This project stays on MacBook Air only.");
    expect(locked({ path: "a.docx", lock: { ...lock, kept: undefined } })).toBe("Another app is using this file.");
    expect(locked({})).toBe("Another app is using this file.");
  });
});

describe("the closed folders", () => {
  afterEach(() => signedOut());
  const say = (more: object) => onViewerMessage({ v: 1, type: "projects.changed", ts: 1, spaceId: folder.spaceId, projects: [], ...more } as never);

  it("are the whole list of each linked folder, and none where the hub names none", () => {
    say({ kept: [folder] });
    say({ spaceId: "spc_other", kept: [] });
    expect(app.get().kept).toEqual({ [folder.spaceId]: [folder] as KeptFolder[], spc_other: [] });
    say({});
    expect(app.get().kept[folder.spaceId]).toEqual([]);
    say({ kept: [folder] });
    signedOut();
    expect(app.get().kept).toEqual({});
  });

  it("end what a computer said of a click on them, and of no other", () => {
    const [closed, other] = [`${folder.spaceId}:${folder.path}`, `${folder.spaceId}:shop`];
    app.set({ keeping: { [closed]: "The rest follows by itself.", [other]: "Stop it first." } });
    say({});
    expect(Object.keys(app.get().keeping)).toEqual([closed, other]);
    say({ kept: [folder] });
    say({ kept: [] });
    expect(app.get().keeping).toEqual({ [other]: "Stop it first." });
    signedOut();
    expect(app.get().keeping).toEqual({});
  });
});
