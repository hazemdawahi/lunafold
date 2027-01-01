import { useMemo } from "react";
import { SERVER_ADDRESS, D, type DeploymentStatus, type DeviceSync, type WaitsForYes } from "../../contract.ts";
import { formatStored } from "../../lib/format.ts";
import { app } from "../../state/app.ts";
import { hasList } from "../../state/list.ts";
import { useStore } from "../../state/store.ts";

// What this hub can take on besides the machines it has, as it says itself (contracts/files-api.md §14.1). One that says
// nothing is from before: the page offers nothing it could not keep, and no list of machines has its last row.

export type Connectable = "computer" | "server";
const KINDS: readonly Connectable[] = ["computer", "server"];

const saidBy = (status: DeploymentStatus | null): readonly string[] => (Array.isArray(status?.connects) ? status.connects : []);

/** With a list of machines both come in through a computer of the owner's, whatever the hub has room for (contracts/trust.md §15, §17). */
export function connectsOf(status: DeploymentStatus | null): Connectable[] {
  const said = saidBy(status);
  return KINDS.filter((k) => hasList(status) || said.includes(k));
}

/** Whether the hub can make the line for a server without SSH: a way to add a server, no kind of its own. */
export const offersLine = (status: DeploymentStatus | null): boolean => !hasList(status) && ["server", "line"].every((k) => saidBy(status).includes(k));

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
  const name = /^[\w.][\w.-]*$/.test(workspace) ? workspace : /^[^-"“”„'$\\!`%/\p{C}][^"“”„'$\\!`%/\p{C}]*$/u.test(workspace) ? `"${workspace}"` : host;
  return `npx lunafold join ${name}`;
}

/**
 * Typed on a computer that is there already: the line of the guide (docs/guide/servers.md), or with the address of a
 * server whose add stopped. The owner pastes it into a terminal, so an address of another form, which could start another
 * command, is never in it. zsh reads the brackets of an IPv6 address as a pattern, unless they are quoted. With a list of
 * machines no address of the hub's is in it at all: the owner puts his own in.
 */
export function addCommand(address = ""): string {
  const known = SERVER_ADDRESS.test(address) && !hasList(app.get().status) ? address : "user@server";
  return `npx lunafold add ${/[[\]]/.test(known) ? `'${known}'` : known}`;
}
export const ADD_COMMAND = addCommand();

/** A server that gets nothing before the yes to the whole folder (contracts/whole-folder.md §2). */
export function waitsForYesWords({ address }: WaitsForYes): string {
  const command = addCommand(address);
  return `It waits for your yes. To give it, type on your computer${command === ADD_COMMAND ? ", with your server's address in place of user@server" : ""}: \`${command}\``;
}

/** One whose disk has too little room for the folder, so that nothing of it came (contracts/whole-folder.md §3). */
export const noRoomWords = ({ spaceBytes, freeBytes }: NonNullable<DeviceSync["noRoom"]>): string =>
  `It has too little room: your projects are ${formatStored(spaceBytes)}, and it has ${formatStored(freeBytes)} free, of which Lunafold fills at most ${D.machineSpaceMaxPercent} %.`;
