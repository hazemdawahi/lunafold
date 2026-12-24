import { useMemo } from "react";
import type { DeploymentStatus } from "../../contract.ts";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";

// What this hub can take on besides the machines it has. Today's hub gets its machines when it is set up and no more
// after that, so the page offers nothing it could not keep: "Connect a machine" shows once a hub says that it takes a
// computer or a server. A build that brings this changes this file, and every list of machines has its last row.

export type Connectable = "computer" | "server";
const KINDS: readonly Connectable[] = ["computer", "server"];

/** What a newer hub says of itself; today's says nothing. */
type Saying = DeploymentStatus & { connects?: unknown };

export function connectsOf(status: DeploymentStatus | null): Connectable[] {
  const said = (status as Saying | null)?.connects;
  return Array.isArray(said) ? KINDS.filter((k) => said.includes(k)) : [];
}

export function useConnects(): readonly Connectable[] {
  const status = useStore(app, (s) => s.status);
  return useMemo(() => connectsOf(status), [status]);
}

/** Machines with the sheet open: the address for the last row of any list of machines. */
export const CONNECT_HREF = "#/machines?connect=1";

/** Typed on the new computer: the hub's address is this page's own. */
export const joinCommand = (host: string = location.host): string => `npx lunafold join ${host}`;
/** Typed on a computer that is there already: the line of the guide (docs/guide/machines.md). */
export const ADD_COMMAND = "npx lunafold add user@server";
