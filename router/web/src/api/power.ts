import type { MachineStatus, PowerStopRequest } from "../contract.ts";
import { http, seg } from "./http.ts";

const ask = (id: string, what: string, body: PowerStopRequest, keepalive = true) => http.post<MachineStatus>(`/v1/machines/${seg(id)}/${what}`, body, { keepalive });

/** Stop, Start and Restart of a server of the owner's own (power.md §14). They go through when the page is closed right after the tap, too. */
export const powerApi = {
  start: (id: string) => ask(id, "start", {}),
  stop: (id: string, body: PowerStopRequest = {}) => ask(id, "stop", body),
  restart: (id: string, body: PowerStopRequest = {}) => ask(id, "restart", body),
  offerKey: (id: string) => ask(id, "start-key", {}, false),
  dropKey: (id: string) => http.del<void>(`/v1/devices/${seg(id)}/start-key`),
};
