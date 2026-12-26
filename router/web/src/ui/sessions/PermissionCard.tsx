import { useMemo } from "react";
import { Shield, ShieldCheck, ShieldX } from "lucide-react";
import { D, type AcpPermissionOption, type PermissionRequestedData, type PermissionResolvedData } from "../../contract.ts";
import { stepUpFresh } from "../../auth/stepUp.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { agentName } from "../../state/agents.ts";
import { answerHere, answerPermission, noteGiven, useApproveStepUp, useGiven } from "../../state/answers.ts";
import { askedOf, type AskedChange } from "../../state/asked.ts";
import { answerWords } from "../../state/chatWords.ts";
import { machineOf } from "../../state/machines.ts";
import { lateOption, useOnWay } from "../../state/onWay.ts";
import type { DiffPiece } from "../../state/steps.ts";
import { answersOf, mainAnswer, ownTitle } from "../home/quick.ts";
import { asksWords, mayWords } from "../home/words.ts";
import { nextAsk, useFocusKept } from "../focus.ts";
import { useSettled } from "../hooks.ts";
import { answerLook, ASK } from "../shared/Ask.tsx";
import { AnswerButton, AnswerName, Answers, AskWords } from "../shared/Answers.tsx";
import { PlanText } from "../shared/PlanText.tsx";
import { RequestWords, useRequest } from "../shared/RequestWords.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { useUnlockLine } from "../shared/useUnlockLine.ts";
import { Fields, useDisplay, usePathWords } from "./content.tsx";
import { useHere } from "./context.ts";
import { DiffView } from "./Diff.tsx";
import { cn } from "@/lib/utils";

// A request for a permission, in the conversation: the same panel as on Home, with the agent's request in words, nothing
// of it left out, and the agent's own answers (auth.md §9, stream.md §10). A change to a file stands in it as the steps
// show theirs, and a plan with its headings and lists, but without a link beside the answers. Allowing an action of a
// session on a computer asks for the owner's unlock (auth.md §4.4). Once it is answered it is one quiet line, at once
// under the finger. The answers themselves are in state/answers.ts.

export { answerPermission, needsApproveStepUp } from "../../state/answers.ts";

/** So many lines of a long request show; it is opened first, and only then it can be allowed. */
const LINES = 12;
/** One or two lines more are shown at once: the button for them would take their place. */
const MOST = LINES + 2;

/** The two texts of a change, from its lines: the colours are found in them. */
function pieceOf({ path, rows }: AskedChange): DiffPiece {
  const side = (gone: "added" | "removed") => rows.flatMap((r) => (r.kind === gone ? [] : [r.text])).join("\n");
  return { path, oldText: side("added"), newText: side("removed"), line: null };
}

function AskedDiff({ change, max }: { change: AskedChange; max: number }) {
  const words = usePathWords();
  const piece = useMemo(() => pieceOf(change), [change]);
  const asked = useMemo(() => ({ rows: change.rows, max }), [change, max]);
  return (
    <div data-slot="request-change" className="mt-3">
      <DiffView piece={piece} words={words(change.path)} asked={asked} />
    </div>
  );
}

function Open({ requested }: { requested: PermissionRequestedData }) {
  const { sessionId, session, machines } = useHere();
  const show = useDisplay();
  const call = useMemo(() => requested.toolCall ?? { toolCallId: "" }, [requested.toolCall]);
  const shown = useRequest(call, MOST);
  const { asked, folded } = shown;
  const settled = useSettled();
  const going = useOnWay(requested.requestId);
  const late = lateOption(going);
  const own = ownTitle(call);
  const options = Array.isArray(requested.options) ? requested.options : [];
  const main = mainAnswer(options);
  const needsUnlock = useApproveStepUp(session);
  const asksUnlock = options.some(needsUnlock) && !stepUpFresh(D.stepUpApproveMaxAgeMs);
  const { line, unlock } = useUnlockLine(asksUnlock && !folded);
  const { requestId } = requested;
  const answerOf = (o: AcpPermissionOption) => ({ requestId, outcome: { outcome: "selected" as const, optionId: o.optionId } });
  const send = (o: AcpPermissionOption, went = false) => answerPermission(sessionId, requestId, o, session, went);
  const drawn = asked.change !== null || asked.plan !== null;
  return (
    <div data-slot="card" data-asks="" className={cn(ASK, "rounded-(--radius-panel) p-5")}>
      <AskWords quiet={asksWords(agentName(session?.agent), asked.kind)} title={<RemoteText text={mayWords(asked.kind, session ? (machineOf(session, machines)?.name ?? null) : null)} />}>
        {own ? <RemoteText className="mt-1.5 block type-quiet [overflow-wrap:anywhere]" text={show(own)} /> : null}
        {asked.change ? <AskedDiff change={asked.change} max={folded ? LINES : Infinity} /> : null}
        {asked.plan !== null ? (
          <div data-folded={folded || undefined} className="asked-plan">
            <PlanText text={show(asked.plan)} className="type-row" />
          </div>
        ) : null}
        {drawn ? null : <RequestWords request={shown} className="mt-3" />}
        {drawn && !folded && asked.rest.length > 0 ? (
          <div className="mt-3">
            <Fields list={asked.rest} slot="request-rest" />
          </div>
        ) : null}
        {line ? <p className="mt-2.5 type-label text-muted-foreground">{line}</p> : null}
      </AskWords>
      <Answers className={cn("mt-4", !settled && "pointer-events-none")}>
        {/* No answer that allows stands beside words that are folded away (auth.md §9). */}
        {folded ? (
          <AnswerButton look="main" onClick={shown.showAll}>
            {shown.showWords}
          </AnswerButton>
        ) : null}
        {answersOf(options)
          .filter((o) => (late === null ? !folded || !o.kind.startsWith("allow") : o.optionId === late))
          .map((o) => {
            const look = o === main ? "main" : "soft";
            if (!needsUnlock(o)) {
              return (
                <AnswerButton key={o.optionId} look={look} busy={late !== null} onClick={() => answerHere(sessionId, answerOf(o), (went) => send(o, went))}>
                  <AnswerName name={o.name} sending={late !== null} />
                </AnswerButton>
              );
            }
            const { className, ...rest } = answerLook(look);
            // The line over the answers names the unlock: the button needs no key of its own.
            return (
              <UnlockButton key={o.optionId} {...rest} className={cn(className, "[&>svg]:hidden")} reason="Allow this action on your computer" maxAgeMs={D.stepUpApproveMaxAgeMs} sending={going && late !== null} {...unlock} run={() => send(o).then(() => noteGiven(sessionId, answerOf(o)))}>
                <AnswerName name={o.name} sending={late !== null} />
              </UnlockButton>
            );
          })}
      </Answers>
    </div>
  );
}

export function PermissionCard({ requested, resolved }: { requested: PermissionRequestedData; resolved: PermissionResolvedData | null }) {
  const { session } = useHere();
  const given = useGiven<PermissionResolvedData>(requested.requestId);
  const going = useOnWay(requested.requestId);
  const card = useFocusKept<HTMLElement>(nextAsk);
  const said = resolved ?? given;
  const options = Array.isArray(requested.options) ? requested.options : [];
  const chosen = said?.outcome.outcome === "selected" ? options.find((o) => said.outcome.outcome === "selected" && o.optionId === said.outcome.optionId) : undefined;
  // Neither a yes nor a no for an answer in the terminal: nobody tells which it was.
  const Icon = chosen?.kind.startsWith("allow") ? ShieldCheck : said?.by === "terminal" && !chosen ? Shield : ShieldX;
  return (
    <section ref={card} tabIndex={-1} data-slot="permission-card" aria-label="Permission request" className="min-w-0 outline-hidden">
      {said ? (
        <div className="line">
          <Icon aria-hidden="true" strokeWidth={1.8} />
          <p className="min-w-0 [overflow-wrap:anywhere]">
            {asksWords(agentName(session?.agent), askedOf(requested.toolCall).kind)}. Answer:{" "}
            <b>
              <AnswerName name={answerWords(said, options)} sending={!resolved && going?.shown} />
            </b>
          </p>
        </div>
      ) : null}
      {/* It opens again as it was when the hub does not take the answer. */}
      {resolved ? null : (
        <div hidden={given !== null}>
          <Open requested={requested} />
        </div>
      )}
    </section>
  );
}
