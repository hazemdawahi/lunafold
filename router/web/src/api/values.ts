import type { AuthenticationResponseJSON } from "../contract.ts";
import type { ValuesAgainRequest, ValuesView, ValuesYes, ValuesYesOptionsRequest, ValuesYesOptionsResponse } from "../../../../contracts/ts/src/values.ts";
import { http, seg } from "./http.ts";

// The values of a project's environment files (values.md §4.3): names, copies and the owner's yeses, never a value.
export const valuesApi = {
  view: () => http.get<ValuesView>("/v1/values", undefined, { retries: 0 }),
  yesOptions: (req: ValuesYesOptionsRequest) => http.post<ValuesYesOptionsResponse>("/v1/values/yes/options", req),
  giveYes: (ceremonyId: string, response: AuthenticationResponseJSON) => http.post<ValuesYes>("/v1/values/yes", { ceremonyId, response }),
  takeBack: (yesId: string) => http.del<void>(`/v1/values/yes/${seg(yesId)}`),
  /** The machine writes the computer's values over its own ones (values.md §6.6). */
  again: (req: ValuesAgainRequest) => http.post<void>("/v1/values/again", req),
};
