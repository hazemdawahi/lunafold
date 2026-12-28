import { installPush, look, screenNow, signOutPush } from "./push.ts";
import { tellScreen, withOurs } from "./app.ts";
import { models } from "./models.ts";
import { copyModels, type Remembered } from "./remember.ts";
import { installSending } from "./sending.ts";
import { beforeLogout } from "./signOut.ts";

// What the page starts with where Lunafold runs sessions of its own (`app.ourSessions`), and only there: the taps that are
// sent again, the rings, and the model of each session in the copy of last time. It comes with the shell of that side
// (ui/shell/parts/ours.ts), so a page without sessions loads and runs none of it.

/** Once for each page, before that side is drawn. */
export function installOurs(last: Remembered | null): void {
  if (last) models.set({ seen: last.models });
  copyModels(models);
  installSending();
  installPush(tellScreen);
  beforeLogout(signOutPush);
  withOurs({ screenNow, look });
}
