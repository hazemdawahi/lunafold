// What contracts/ts/src/data-moves.ts has beside its types is what the schema, the examples and config.md §9 say.
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { DATA_FOLDERS, DEFAULTS, dataFolderIn, dataHoldText, dataTogetherText, type DataHold, type DataTransferOrder } from "../src/index.ts";

const contracts = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const json = (...path: string[]): unknown => JSON.parse(readFileSync(join(contracts, ...path), "utf8"));
const example = <T>(name: string): T => json("examples", "data-moves", `${name}.json`) as T;
const sha256 = (text: string): string => createHash("sha256").update(text).digest("hex");

it("has the data names of data.md §2.2", () => {
  const names = json("examples", "data", "DataNames.json") as Record<string, string[]>;
  expect(DATA_FOLDERS).toEqual({ inputs: names["inputFolders"], results: names["resultFolders"], others: names["otherFolders"] });
});

// app/internal/contract/datamoves_test.go has the same two vectors.
it("names what a device holds as the examples do", () => {
  const held = [
    { path: "train/data", version: 1, manifestId: "bcb1154d0628c4e96ea296dcd022859421a4f023edad809e1bbaffd41631963a" },
    { path: "train/data/train.bin", version: 1, manifestId: "7e9437349427180262300a5b7ca7578cb970b57fd7e9603b92549382b0640683" },
  ];
  expect(sha256(dataHoldText(held))).toBe(example<DataHold>("DataHold").digest);
  expect(sha256(dataHoldText([]))).toBe(example<DataHold>("DataHold.nothing").digest);
});

it("names the members of a folder as the example does", () => {
  const { transfer, together } = example<DataTransferOrder>("DataTransferOrder.together");
  const pack = { path: "train/data", manifestId: "bcb1154d0628c4e96ea296dcd022859421a4f023edad809e1bbaffd41631963a" };
  expect(sha256(dataTogetherText([pack, transfer.set]))).toBe(together!.id);
});

it("takes at most dataSayMax of everything in one message", () => {
  const { $defs } = json("schema", "data-moves.json") as { $defs: Record<string, { properties: Record<string, { maxItems?: number }> }> };
  for (const [def, list] of [["DataSay", "changes"], ["DataSaid", "answers"], ["DataHold", "held"], ["DataHoldResult", "unknown"], ["DataChanged", "sets"]] as const) {
    expect($defs[def]!.properties[list]!.maxItems, `${def}.${list}`).toBe(DEFAULTS.dataSayMax);
  }
});

describe("dataFolderIn", () => {
  it.each([
    ["train", "train/data/train.bin", "file", "train/data", "inputs"],
    ["train", "train/data", "pack", "train/data", "inputs"],
    ["train", "train/Data/deep/models/x.bin", "file", "train/Data", "inputs"],
    ["train", "train/src/runs/1/last.pt", "file", "train/src/runs", "results"],
    ["data", "data/runs/last.pt", "file", "data/runs", "results"],
    ["", "data/big.bin", "file", "data", "inputs"],
    ["", "models/x.gguf", "file", "models", "others"],
    ["train", "training/data/x.bin", "file", "training/data", "inputs"],
  ] as const)("in %j, %s (%s) belongs to %s", (root, path, kind, folder, is) => {
    expect(dataFolderIn(root, { path, kind })).toEqual({ path: folder, is });
  });
  it.each([
    ["train", "train/big.bin"],
    ["data", "data/big.bin"],
    ["", "data"],
  ])("in %j, %s belongs to none", (root, path) => expect(dataFolderIn(root, { path, kind: "file" })).toBeNull());
});
