import type { AgentKind, TrustCard } from "../../contract.ts";
import { sessionsApi } from "../../api/routes.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { trustText, trustTitle } from "../../state/trustCard.ts";
import { useSpaces } from "../hooks.ts";
import { answerLook, Answers, ASK, AskWords } from "../shared/Ask.tsx";
import { TrustButton } from "./TrustButton.tsx";
import { cn } from "@/lib/utils";

/**
 * The prompt waits for the owner to trust the folder (contracts/DECISIONS.md D-348). It asks at the end of the
 * conversation, as the agent does. After the tap, or when another screen was first, the hub sends the session again.
 */
export function TrustQuestion({ sessionId, card, agent }: { sessionId: string; card: TrustCard; agent?: AgentKind }) {
  const spaces = useSpaces();
  return (
    <section data-slot="session-banner" data-asks="" role="status" className={cn(ASK, "rounded-(--radius-panel) p-5")}>
      <AskWords quiet="Your prompt waits for you" title={<RemoteText text={trustTitle(card, spaces, agent)} />}>
        {/* What the folder can run is never cut: it is what the owner says yes to. */}
        <RemoteText className="mt-1.5 block type-quiet [overflow-wrap:anywhere]" text={trustText(card, agent)} />
      </AskWords>
      <Answers className="mt-4">
        <TrustButton {...answerLook("main")} card={card} trust={(listedAt) => sessionsApi.trustSession(sessionId, listedAt)} reload={() => undefined} />
      </Answers>
    </section>
  );
}
