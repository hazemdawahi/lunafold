// Runs before each test file: what it wakes of what sleeps in this version (position.ts, contracts/launch.md §2).
import { expect } from "vitest";
import { wakes } from "./position.ts";

const { testPath } = expect.getState();
if (testPath === undefined) throw new Error("vitest does not say which test file this is: nobody knows what it wakes");
process.env.LUNAFOLD_E2E_AWAKE = wakes(testPath);
