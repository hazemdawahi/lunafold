import { afterEach, describe, expect, it } from "vitest";
import type { ServerAdd } from "../src/contract.ts";
import type { ValuesFile, ValuesView } from "../../../contracts/ts/src/values.ts";
import { addsOf } from "../src/state/adds.ts";
import { app } from "../src/state/app.ts";
import { hasList } from "../src/state/list.ts";
import { allowValuesCommand, commandWord, removeCommand } from "../src/state/listCommands.ts";
import { advancedFields } from "../src/state/settings.ts";
import { valuesSentTo } from "../src/state/values.ts";
import { addCommand, connectsOf, offersLine } from "../src/ui/machines/connects.ts";
import { status } from "./helpers/hub.ts";

// With a signed list of machines the page shows, and says with which command a person changes something on a computer
// (src/state/list.ts, contracts/auth.md §13).

const id = "dev_01m4ct3ve8hmpcbsmmqz5y9jyz";
afterEach(() => app.set({ status: null }));

describe("a name in a command", () => {
  it("stands as it is, or in double quotes", () => {
    for (const name of ["gpu-box", "fsn1.example", "shop/site", "_x"]) expect(commandWord(name)).toBe(name);
    for (const name of ["Studio MacBook", "Büro", "a (2)", "a & b", "~x", "a;b"]) expect(commandWord(name)).toBe(`"${name}"`);
  });

  it("is in no command when a shell would read more in it, or a program an option", () => {
    for (const name of ["", "-rf", "$(id)", "`id`", 'a"b', "it's", "a\\b", "hi!", "%PATH%", "a\nb", "a\u202eb", "a“b", "a”b", "a„b"]) expect(commandWord(name)).toBeNull();
    expect(removeCommand({ id, name: "$(id)" })).toBe(`lunafold remove ${id}`);
    expect(removeCommand({ id, name: "My PC" })).toBe('lunafold remove "My PC"');
  });

  it("never makes the yes to one project's values one to all of them", () => {
    const server = { id, name: "gpu-box" };
    expect(allowValuesCommand(server, "shop/site")).toBe("lunafold values allow gpu-box shop/site");
    expect(allowValuesCommand(server, "")).toBe("lunafold values allow gpu-box .");
    expect(allowValuesCommand(server, "$(id)")).toBe("lunafold yes");
  });
});

describe("with a list", () => {
  const add: ServerAdd = { addId: "add_1", via: "line", state: "asks", name: "fsn1", createdAt: 1, expiresAt: Date.now() + 3_600_000 } as ServerAdd;

  it("the page knows it by its number alone", () => {
    expect([hasList(null), hasList(status()), hasList(status({ list: 1 }))]).toEqual([false, false, true]);
  });

  it("offers both kinds of machine, no line without a sign-in, and shows no server that asks by one", () => {
    const before = status({ connects: ["server", "line"], adds: [add] });
    expect([connectsOf(before), offersLine(before), addsOf(before).length]).toEqual([["server"], true, 1]);
    const now = status({ connects: ["server", "line"], adds: [add], list: 1 });
    expect([connectsOf(now), offersLine(now), addsOf(now).length]).toEqual([["computer", "server"], false, 0]);
  });

  it("has no address of the hub's in a command to type", () => {
    app.set({ status: status() });
    expect(addCommand("root@1.2.3.4")).toBe("npx lunafold add root@1.2.3.4");
    app.set({ status: status({ list: 1 }) });
    expect(addCommand("root@1.2.3.4")).toBe("npx lunafold add user@server");
  });

  it("shows no number for a big delete that would change nothing", () => {
    const keys = () => advancedFields().map((f) => f.key).filter((k) => k.startsWith("massDelete"));
    app.set({ status: status() });
    expect(keys()).toEqual(["massDeleteMinFiles", "massDeletePercent"]);
    app.set({ status: status({ list: 1 }) });
    expect(keys()).toEqual([]);
  });

  it("finds the values on a server by the copies that are there", () => {
    const file = (root: string, name: string, sealKey: string | null, at: number): ValuesFile =>
      ({ spaceId: "s", root, name, names: ["A", "B"], by: "c", at: 1, copies: [{ to: id, version: 2, sealKey, by: "c", at }] }) as ValuesFile;
    const view = { files: [file("shop", ".env", "K", 5), file("shop", ".env.local", "K", 9), file("shop", ".env.old", null, 11), file("gone", ".env", null, 3)], yeses: [] } as ValuesView;
    expect(valuesSentTo(view, id).map((v) => [v.project.root, v.files.length, v.names, v.at])).toEqual([["shop", 2, 4, 9]]);
    expect(valuesSentTo(view, "dev_other")).toEqual([]);
  });
});
