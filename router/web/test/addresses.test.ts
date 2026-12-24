import { describe, expect, it } from "vitest";
import { hrefWith, newAddress, parseHash, screenKey } from "../src/ui/addresses.ts";

// Every address of an earlier version opens its new place (contracts/DECISIONS.md D-410): the table, row by row.

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
const now = (hash: string) => newAddress(parseHash(hash));

describe("newAddress", () => {
  it("knows the new place of every address that has moved", () => {
    const moved: Array<[string, string]> = [
      ["#/sessions", "#/"],
      ["#/files", "#/projects"],
      [`#/history/${NS}?path=docs%2Fplan.md`, `#/file/${NS}?path=docs%2Fplan.md&full=1&show=versions`],
      [`#/conflicts/${NS}`, "#/needs?show=files"],
      [`#/locks/${NS}?prefix=docs`, `#/files/${NS}?path=docs&show=locks`],
      [`#/locks/${NS}`, `#/files/${NS}?show=locks`],
      ["#/status", "#/machines"],
      ["#/more/devices", "#/machines"],
      ["#/more", "#/settings"],
      ["#/more/settings", "#/settings"],
      ["#/more/passkeys", "#/settings/passkeys"],
      ["#/more/web-sessions", "#/settings/browsers"],
      ["#/more/app-passwords", "#/settings/file-apps"],
      ["#/more/opened", "#/settings/file-apps"],
      // Cut short, or of a version nobody knows: the nearest place, never an empty page.
      ["#/history", "#/projects"],
      [`#/history/${NS}`, `#/files/${NS}`],
      ["#/locks", "#/projects"],
      ["#/more/brand-new", "#/settings"],
    ];
    expect(moved.map(([from]) => [from, now(from)])).toEqual(moved);
    // A new address is never one that moves again.
    for (const [, to] of moved) expect([to, now(to)]).toEqual([to, null]);
  });

  it("leaves every address alone that stays, the ones the hub and a notification open among them", () => {
    const stay = ["", "#/", "#/s/5c8e2f1a", `#/files/${NS}`, `#/files/${NS}?path=docs`, `#/file/${NS}?path=a.md`, `#/file/${NS}?path=a.md&full=1`, `#/edit/${NS}?path=a.md`, `#/deleted/${NS}?prefix=docs`, "#/share?id=ab", "#/share?error=too_large", "#/needs", "#/projects", `#/p/${NS}?root=shop`, "#/machines", "#/machines/hub", "#/settings/passkeys", "#/something-else"];
    expect(stay.map((h) => [h, now(h)])).toEqual(stay.map((h) => [h, null]));
  });

  it("takes the open file along", () => {
    expect(now(`#/status?doc=${NS}%3Adocs%2Fplan.md`)).toBe(`#/machines?doc=${NS}%3Adocs%2Fplan.md`);
    expect(now(`#/sessions?doc=${NS}%3Aa.md`)).toBe(`#/?doc=${NS}%3Aa.md`);
  });
});

describe("screenKey", () => {
  it("is the same for one screen with something else open on it, and another for another folder", () => {
    const folder = parseHash(`#/files/${NS}?path=docs`);
    expect(screenKey(parseHash(hrefWith(folder, { doc: `${NS}:docs/a.md`, show: "locks" })))).toBe(screenKey(folder));
    expect(screenKey(parseHash(`#/file/${NS}?path=a.md&full=1&show=versions`))).toBe(screenKey(parseHash(`#/file/${NS}?path=a.md`)));
    expect(screenKey(parseHash(`#/files/${NS}?path=docs/deep`))).not.toBe(screenKey(folder));
  });
});
