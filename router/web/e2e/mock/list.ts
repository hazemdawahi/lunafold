import { WITH_LIST } from "../../../src/control/doors.ts";
import type { State } from "./state.ts";
import { fail, type ApiReq } from "./util.ts";

// A hub with a signed list of machines (contracts/auth.md §13): `list` in its status turns it on. It has the hub's own table of who
// may use which route, so a page that asks for a closed one hears the same no here. A route of a feature that sleeps is in no row.

const DOORS = [...WITH_LIST].map(([name, who]) => ({ at: new RegExp(`^${name.replace(/\{\w+\}/g, "[^/]+")}$`), page: who.includes("page") }));

/** The routes that the table closes for the page, of those that were asked for. */
export const closedFor = (asked: readonly string[]): string[] => asked.filter((r) => DOORS.some((d) => !d.page && d.at.test(r)));

export function refuseWithList(st: State, r: ApiReq): void {
  if (st.status.list !== undefined && closedFor([`${r.method} ${r.path}`]).length > 0) fail(403, "forbidden", { reason: "list" });
}
