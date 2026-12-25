import type { AgentKind, TrustCard } from "../../contract.ts";
import { sessionsApi } from "../../api/routes.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { agentName, FIRST_AGENT } from "../../state/agents.ts";
import { useMachines } from "../../state/machines.ts";
import { trustTitle, valuesOf } from "../../state/trustCard.ts";
import { useSpaces } from "../hooks.ts";
import { ASK } from "../shared/Ask.tsx";
import { Answers, AskWords } from "../shared/Answers.tsx";
import { TrustAsk } from "./ValuesLine.tsx";
import { cn } from "@/lib/utils";

/**
 * The prompt waits for the owner to trust the folder (contracts/DECISIONS.md D-348). It asks at the end of the
 * conversation, as the agent does. After the tap, or when another screen was first, the hub sends the session again.
 */
export function TrustQuestion({ sessionId, card, agent }: { sessionId: string; card: TrustCard; agent?: AgentKind }) {
  const spaces = useSpaces();
  const machines = useMachines();
  return (
    <section data-slot="session-banner" data-asks="" role="status" className={cn(ASK, "rounded-(--radius-panel) p-5")}>
      <TrustAsk card={card} agent={agent} trust={(listedAt) => sessionsApi.trustSession(sessionId, listedAt)} reload={() => undefined}>
        {({ words, answers }) => (
          <>
            <AskWords quiet={valuesOf(card) ? null : agent && agent !== FIRST_AGENT ? <RemoteText text={`${agentName(agent)} waits for you`} /> : "Your prompt waits for you"} title={<RemoteText text={trustTitle(card, spaces, agent, machines)} />}>
              {words}
            </AskWords>
            <Answers className="mt-4">{answers}</Answers>
          </>
        )}
      </TrustAsk>
    </section>
  );
}
