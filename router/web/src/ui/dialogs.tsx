import type { ComponentChildren } from "preact";
import { createStore, useStore } from "../state/store.ts";
import { Sheet } from "./kit.tsx";

// Promise-based confirmation and choice sheets (one at a time).

export interface Choice<T extends string> {
  id: T;
  label: string;
  kind?: "primary" | "danger";
}

interface Pending {
  title: string;
  body: ComponentChildren;
  choices: Choice<string>[];
  resolve(id: string | null): void;
}

const dialogs = createStore<{ current: Pending | null }>({ current: null });

export function choose<T extends string>(title: string, body: ComponentChildren, choices: Choice<T>[]): Promise<T | null> {
  dialogs.get().current?.resolve(null);
  return new Promise<T | null>((resolve) => {
    dialogs.set({ current: { title, body, choices, resolve: resolve as (id: string | null) => void } });
  });
}

export async function confirm(title: string, body: ComponentChildren, confirmLabel = "Confirm", danger = false): Promise<boolean> {
  const r = await choose(title, body, [{ id: "ok", label: confirmLabel, kind: danger ? "danger" : "primary" }]);
  return r === "ok";
}

function settle(id: string | null): void {
  const cur = dialogs.get().current;
  dialogs.set({ current: null });
  cur?.resolve(id);
}

export function DialogHost() {
  const cur = useStore(dialogs, (s) => s.current);
  if (!cur) return null;
  return (
    <Sheet title={cur.title} onClose={() => settle(null)}>
      <div>{cur.body}</div>
      <div class="actions">
        {cur.choices.map((c) => (
          <button
            key={c.id}
            class={c.kind === "danger" ? "btn block danger solid" : c.kind === "primary" ? "btn block primary" : "btn block"}
            onClick={() => settle(c.id)}
          >
            {c.label}
          </button>
        ))}
        <button class="btn block" onClick={() => settle(null)}>
          Cancel
        </button>
      </div>
    </Sheet>
  );
}
