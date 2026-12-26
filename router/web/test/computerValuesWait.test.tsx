// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ValuesComputer, ValuesView } from "../../../contracts/ts/src/values.ts";
import { D } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import type { Machine } from "../src/state/machines.ts";
import { ComputerValues } from "../src/ui/values/ComputerValues.tsx";
import { device, LAPTOP, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";

// The owner's computers that are on send first; only what is still missing after that is offered to his own key
// (contracts/values.md §11.4).

let root: HTMLElement;
beforeEach(() => {
  vi.useFakeTimers();
  root = document.body.appendChild(document.createElement("div"));
  app.set({ auth: "signed_in", status: status({ devices: [device(), device({ deviceId: "dev_2", name: "MacBook-Pro" })] }) });
});
afterEach(() => {
  render(null, root);
  root.remove();
  vi.useRealTimers();
  app.set({ auth: "unknown", status: null });
});

const show = (why: "coming" | "off") => {
  const c: ValuesComputer = { deviceId: LAPTOP, sealKey: "K", yes: { yesId: "yes_1", statement: "{}", clientDataJSON: "", authenticatorData: "", signature: "" }, projects: 3, here: 1, waits: [{ why, by: "dev_2", projects: 2 }], openable: 2 };
  render(<ComputerValues m={{ id: LAPTOP, name: "Air", kind: "computer" } as Machine} view={{ files: [], yeses: [], computers: [c] } as ValuesView} reload={() => undefined} />, root);
};
const offers = () => [...root.querySelectorAll("button")].some((b) => b.textContent === "Bring them");

it("offers the owner's key at once when no computer that has them is on, and else after its time", async () => {
  show("off");
  expect(offers()).toBe(true);
  render(null, root);
  show("coming");
  expect(offers()).toBe(false);
  await act(() => vi.advanceTimersByTimeAsync(D.ownerKeyAfterMs - 1000));
  expect(offers()).toBe(false);
  await act(() => vi.advanceTimersByTimeAsync(2000));
  expect(offers()).toBe(true);
  expect(root.textContent).toContain("2 are on the way.");
});
