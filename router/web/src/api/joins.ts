import type { JoinDoorResponse, JoinRequest, JoinYesOptionsRequest, LoginOptionsResponse, LoginVerifyRequest, AuthenticationResponseJSON } from "../contract.ts";
import { http, seg } from "./http.ts";

const join = (id: string) => `/v1/join-requests/${seg(id)}`;

// A new computer joins (auth.md §4.7, files-api.md §12). Only the page of the machines asks for this, and its sheets.
export const joinsApi = {
  /** The line for a computer without the Cloudflare sign-in: shown this once, and it needs a step-up. */
  openDoor: () => http.post<JoinDoorResponse>("/v1/join-doors", {}),
  yesOptions: (id: string, number: string, ownerKey?: string) => http.post<LoginOptionsResponse>(`${join(id)}/yes/options`, { number, ownerKey } satisfies JoinYesOptionsRequest),
  yes: (id: string, ceremonyId: string, response: AuthenticationResponseJSON, ownerKey?: LoginVerifyRequest["ownerKey"]) => http.post<JoinRequest>(`${join(id)}/yes`, { ceremonyId, response, ownerKey }),
  deny: (id: string) => http.post<void>(`${join(id)}/deny`, {}),
};
