import type { AddAgentRequest, AgentsResponse, AgentSignInRequest, AgentSignInResponse } from "../contract.ts";
import { http, seg } from "./http.ts";

const signIn = (deviceId: string, kind: string) => `/v1/devices/${seg(deviceId)}/agents/${seg(kind)}/sign-in`;

/** Agents (files-api.md §12.1). All but the end of a sign-in need a fresh passkey step-up. Loads with their screens. */
export const agentsApi = {
  add: (kind: string) => http.post<AgentsResponse>("/v1/agents", { kind } satisfies AddAgentRequest),
  remove: (kind: string) => http.del<AgentsResponse>(`/v1/agents/${seg(kind)}`),
  signIn: (deviceId: string, kind: string, methodId: string) => http.post<AgentSignInResponse>(signIn(deviceId, kind), { methodId } satisfies AgentSignInRequest),
  cancelSignIn: (deviceId: string, kind: string) => http.post<void>(`${signIn(deviceId, kind)}/cancel`, {}),
};
