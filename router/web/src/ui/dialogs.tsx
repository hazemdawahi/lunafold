import type { ReactNode } from "react";
import { whenSignedOut } from "../state/app.ts";
import { createStore, useStore } from "../state/store.ts";
import { ChoiceDialog } from "./kit.tsx";

// Promise-based confirmation and choice dialogs (one at a time), shown as alert dialogs (kit.tsx ChoiceDialog).

export interface Choice<T extends string> {
  id: T;
  label: string;
  kind?: "primary" | "danger";
}

interface Pending {
  title: string;
  body: ReactNode;
  choices: Choice<string>[];
  resolve(id: string | null): void;
}

const dialogs = createStore<{ current: Pending | null }>({ current: null });

export function choose<T extends string>(title: string, body: ReactNode, choices: Choice<T>[]): Promise<T | null> {
  dialogs.get().current?.resolve(null);
  return new Promise<T | null>((resolve) => {
    dialogs.set({ current: { title, body, choices, resolve: resolve as (id: string | null) => void } });
  });
}

export async function confirm(title: string, body: ReactNode, confirmLabel = "Confirm", danger = false): Promise<boolean> {
  const r = await choose(title, body, [{ id: "ok", label: confirmLabel, kind: danger ? "danger" : "primary" }]);
  return r === "ok";
}

function settle(id: string | null): void {
  const cur = dialogs.get().current;
  dialogs.set({ current: null });
  cur?.resolve(id);
}
// A question names a session, a file, a machine: none of that stands over the sign-in.
whenSignedOut(() => settle(null));

export function DialogHost() {
  const cur = useStore(dialogs, (s) => s.current);
  if (!cur) return null;
  return <ChoiceDialog title={cur.title} body={cur.body} choices={cur.choices} onChoose={settle} />;
}
