import type { DataBringRequest, DataForgetRequest, DataLine, DataOnly, DataView } from "../contract.ts";
import { http } from "./http.ts";

/** Big files (contracts/data-moves.md §7, §8). Not in routes.ts, which the start needs: only what shows them loads this. */
export const bigFilesApi = {
  view: (spaceId: string) => http.get<DataView>("/v1/data", { spaceId }),
  /** The files that no other device has: they are gone from the list when this one goes. */
  only: (deviceId: string) => http.get<DataOnly>("/v1/data/only", { deviceId }),
  forget: (req: DataForgetRequest) => http.post<void>("/v1/data/forget", req),
  bring: (req: DataBringRequest) => http.post<DataLine>("/v1/data/bring", req),
};
