import type { AuthenticationResponseJSON, LoginVerifyRequest } from "../contract.ts";
import type { OwnerCopiesResponse, PutOwnerCopiesRequest, PutValuesFileResponse, ValuesAgainRequest, ValuesView, ValuesYes, ValuesYesOptionsRequest, ValuesYesOptionsResponse } from "../../../../contracts/ts/src/values.ts";
import { http, seg } from "./http.ts";

// The values of a project's environment files (values.md §4.3): names, copies and the owner's yeses, never a value.
export const valuesApi = {
  view: () => http.get<ValuesView>("/v1/values", undefined, { retries: 0 }),
  yesOptions: (req: ValuesYesOptionsRequest) => http.post<ValuesYesOptionsResponse>("/v1/values/yes/options", req),
  giveYes: (ceremonyId: string, response: AuthenticationResponseJSON, ownerKey?: LoginVerifyRequest["ownerKey"]) => http.post<ValuesYes>("/v1/values/yes", { ceremonyId, response, ownerKey }),
  takeBack: (yesId: string) => http.del<void>(`/v1/values/yes/${seg(yesId)}`),
  /** The owner's copies of what a computer still lacks, and those that the page sealed for it (values.md §11.4). */
  ownerCopies: (deviceId: string, passkeyId: string) => http.get<OwnerCopiesResponse>("/v1/values/owner/copies", { deviceId, passkeyId }),
  sendCopies: (req: PutOwnerCopiesRequest) => http.post<PutValuesFileResponse>("/v1/values/owner/copies", req),
  /** The machine writes the computer's values over its own ones (values.md §6.6). */
  again: (req: ValuesAgainRequest) => http.post<void>("/v1/values/again", req),
};
