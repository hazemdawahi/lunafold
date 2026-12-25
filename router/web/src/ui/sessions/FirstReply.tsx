import { app } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { useStore } from "../../state/store.ts";
import { CONNECT_HREF, useConnects } from "../machines/connects.ts";

/**
 * Under the first finished reply of a workspace: the one link on, to a server (contracts/DECISIONS.md D-649). Only while
 * this hub takes one, has none, and this session is the only one. A download of its own, as a workspace has it once.
 */
export function FirstReply() {
  const only = useStore(app, (s) => Object.keys(s.sessions).length === 1);
  const takes = useConnects().includes("server");
  const has = useMachines().some((m) => m.kind === "server");
  if (!only || !takes || has) return null;
  return (
    <a data-slot="first-reply" href={CONNECT_HREF} className="queue-word -ml-3 inline-flex items-center">
      Add a server
    </a>
  );
}
