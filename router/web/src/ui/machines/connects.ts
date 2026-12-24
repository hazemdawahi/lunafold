import { useMemo } from "react";
import type { DeploymentStatus } from "../../contract.ts";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";

// What this hub can take on besides the machines it has. An older hub got its machines when it was set up and takes no
// more after that, so the page offers nothing it could not keep: the last row of every list of machines shows once a hub
// says that it takes a computer or a server.

export type Connectable = "computer" | "server";
const KINDS: readonly Connectable[] = ["computer", "server"];

export function connectsOf(status: DeploymentStatus | null): Connectable[] {
  const said: unknown = status?.connects;
  return Array.isArray(said) ? KINDS.filter((k) => (said as unknown[]).includes(k)) : [];
}

export function useConnects(): readonly Connectable[] {
  const status = useStore(app, (s) => s.status);
  return useMemo(() => connectsOf(status), [status]);
}

/** Machines with the sheet open: the address for the last row of any list of machines. */
export const CONNECT_HREF = "#/machines?connect=1";

/** The name of that row, and of its sheet. */
export const connectWords = (kinds: readonly Connectable[]): string => (kinds.length > 1 ? "Connect a machine" : kinds[0] === "server" ? "Add a server" : "Add a computer");

/**
 * Typed on the new computer: the workspace's name, which setup looks for in the Cloudflare account. A name that a shell
 * would read more in, or setup as an address with a code, is the hub's address instead: this page's own.
 */
export function joinCommand(workspace: string, host: string = location.host): string {
  const name = /^[\w.][\w.-]*$/.test(workspace) ? workspace : /^[^-"'$\\!`/\p{C}][^"'$\\!`/\p{C}]*$/u.test(workspace) ? `"${workspace}"` : host;
  return `npx lunafold join ${name}`;
}
/** Typed on a computer that is there already: the line of the guide (docs/guide/machines.md). */
export const ADD_COMMAND = "npx lunafold add user@server";
