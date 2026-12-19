import { describe, expect, it } from "vitest";
import { chooseFolder } from "../../src/steps/folder.ts";
import { FOLDER, HOME, World } from "../helpers/world.ts";

const DESKTOP = `${HOME}/Desktop/notes`;
const WARNING =
  "! ~/Desktop/notes is in iCloud Drive: iCloud syncs the same files and can replace them with placeholders to save space, which breaks Lunafold's sync. Choose a folder outside iCloud Drive, such as ~/lunafold.";
const QUESTION = "Sync this folder anyway?";

/** The folder step of a fresh setup (init made ~/.lunafold first): its error, or null. */
async function choose(w: World, args: string[] = []): Promise<unknown> {
  w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
  const ctx = await w.ctx(args);
  return chooseFolder(ctx).then(
    () => null,
    (e: unknown) => e,
  );
}

/** A Mac whose Desktop is in iCloud Drive ("Desktop & Documents Folders"), with a project folder on it. */
function desktopInICloud(): World {
  const w = new World();
  w.fs.mkdirSync(DESKTOP);
  w.icloud = [`${HOME}/Desktop`];
  return w;
}

const savedPath = (w: World) => (w.state().folder as { path?: string } | undefined)?.path;

describe("a folder in iCloud Drive", () => {
  it("outside iCloud Drive: one check, no warning, no question", async () => {
    const w = new World();
    expect(await choose(w, ["--folder", FOLDER])).toBeNull();
    expect(w.icloudChecks).toEqual([FOLDER]);
    expect(w.output()).not.toContain("iCloud");
    expect(w.prompt.asked).not.toContain(QUESTION);
    expect(savedPath(w)).toBe(FOLDER);
  });

  it("on a Desktop iCloud syncs: warns and asks; the default answer stops before anything is saved", async () => {
    const w = desktopInICloud();
    expect(await choose(w, ["--folder", DESKTOP])).toMatchObject({
      code: "folder_in_icloud",
      message: "~/Desktop/notes is in iCloud Drive.",
      hint: "Use a folder outside iCloud Drive, such as ~/lunafold: run setup in it, or pass --folder <path>.",
    });
    expect(w.out).toEqual([WARNING]);
    expect(w.prompt.asked).toEqual([QUESTION]);
    expect(savedPath(w)).toBeUndefined();
  });

  it("yes syncs it anyway, typed or passed with --folder", async () => {
    const typed = desktopInICloud();
    typed.prompt.on(/^Folder to sync$/, DESKTOP).on(/^Sync this folder anyway\?$/, true);
    expect(await choose(typed)).toBeNull();
    expect(typed.out[0]).toBe(WARNING);
    expect(savedPath(typed)).toBe(DESKTOP);
    const passed = desktopInICloud();
    passed.prompt.on(/^Sync this folder anyway\?$/, true);
    expect(await choose(passed, ["--folder", DESKTOP])).toBeNull();
    expect(savedPath(passed)).toBe(DESKTOP);
  });

  it("a dry run takes the default answer and stops there", async () => {
    const w = desktopInICloud();
    expect(await choose(w, ["--folder", DESKTOP, "--dry-run"])).toMatchObject({ code: "folder_in_icloud" });
    expect(w.out).toEqual([WARNING, `[dry run] ${QUESTION} → no`]);
  });

  it("under ~/Library/Mobile Documents without asking macOS", async () => {
    const w = new World();
    const cloudDocs = `${HOME}/Library/Mobile Documents/com~apple~CloudDocs/notes`;
    w.fs.mkdirSync(cloudDocs);
    expect(await choose(w, ["--folder", cloudDocs])).toMatchObject({ code: "folder_in_icloud" });
    expect(w.out[0]).toContain("~/Library/Mobile Documents/com~apple~CloudDocs/notes is in iCloud Drive");
    expect(w.icloudChecks).toEqual([]);
  });

  it("a check that fails counts as not in iCloud Drive, quietly", async () => {
    const w = new World();
    w.icloud = "fail";
    expect(await choose(w, ["--folder", FOLDER])).toBeNull();
    expect(w.icloudChecks).toEqual([FOLDER]);
    expect(w.out.filter((l) => l.startsWith("! "))).toEqual([]);
    expect(w.prompt.asked).not.toContain(QUESTION);
    expect(savedPath(w)).toBe(FOLDER);
  });
});
