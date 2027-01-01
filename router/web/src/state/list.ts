import type { DeploymentStatus } from "../contract.ts";
import { app } from "./app.ts";
import { useStore } from "./store.ts";

// Once the hub has a signed list of machines, this page shows, and changes nothing but its own sign-ins and the hub's own
// settings (contracts/auth.md §13). What a person changes, he changes on a computer: the page says with which command.

export const hasList = (status: DeploymentStatus | null): boolean => status?.list !== undefined;
export const useHasList = (): boolean => useStore(app, (s) => hasList(s.status));
