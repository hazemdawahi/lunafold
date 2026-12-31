import { createContext, useContext, useEffect, useId, useRef, type ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { D, type AcpPermissionOption, type SessionRequest, type SessionSummary } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { stepUpFresh } from "../../auth/stepUp.ts";
import { baseName } from "../../files/paths.ts";
import { DOT, relativeTime } from "../../lib/format.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { agentName, agentNext } from "../../state/agents.ts";
import { askedOf } from "../../state/asked.ts";
import { answerPermission, answerQuestion, answerWith, takeRequest, useApproveStepUp } from "../../state/answers.ts";
import { app, openNewSession, toast } from "../../state/app.ts";
import { useWordsComing } from "../../state/details.ts";
import { HELD_LINE, heldWords } from "../../state/heldWords.ts";
import { useHasList } from "../../state/list.ts";
import { systemWords } from "../../state/joining.ts";
import { machineOf, type Machine } from "../../state/machines.ts";
import { offersFor } from "../../state/moves.ts";
import { useFileOf, type Need } from "../../state/needs.ts";
import { lateAnswer, lateOption, useOnWay } from "../../state/onWay.ts";
import { optimistic, patchSession } from "../../state/optimistic.ts";
import { useProjects } from "../../state/projects.ts";
import { requestNeedsOwner, sessionTitle } from "../../state/sessions.ts";
import { sessionWords } from "../../state/sessionWords.ts";
import { placeName } from "../../state/start.ts";
import { draftAgain, lastDraft } from "../../state/startDraft.ts";
import { trustTitle } from "../../state/trustCard.ts";
import { useStore } from "../../state/store.ts";
import { warningWords } from "../../state/warningWords.ts";
import { startWaitsWords } from "../../state/startWords.ts";
import { useSettled, useSpaces } from "../hooks.ts";
import { AddAnswers, AddMore, AddTitle } from "../machines/AddWords.tsx";
import { CONNECT_HREF, offersLine } from "../machines/connects.ts";
import { href, navigate } from "../router.ts";
import { TrustAsk } from "../sessions/ValuesLine.tsx";
import { AnswerChoice, AnswerChoices } from "../shared/AnswerChoices.tsx";
import { AnswerLink, answerLook } from "../shared/Ask.tsx";
import { AnswerButton, AnswerName, Answers, AskWords } from "../shared/Answers.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { takeOffer } from "../shared/PickLists.tsx";
import { RequestWords, useRequest } from "../shared/RequestWords.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { useUnlockLine } from "../shared/useUnlockLine.ts";
import { Whose, writer } from "../shared/Whose.tsx";
import { part } from "../shell/part.tsx";
import { goOnEverywhere, heldChoice, putBack } from "./guards.ts";
import { useGhost } from "./ghost.ts";
import { Late, SOON, useJoined } from "./motion.tsx";
import { answersOf, mainAnswer, ownTitle, questionsOf, quickQuestion } from "./quick.ts";
import { AskComing } from "./skeletons.tsx";
import { asksWords, awayWords, mayWords, waitingWords, wakeWords } from "./words.ts";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { cn } from "@/lib/utils";

// One thing that needs the owner. Closed it is one line: what it is, and which session or file it is about. Open it says
// who asks and what, whole, and has the answers. An answer shows at once: the card goes, and what the hub refuses comes
// back with one line. What needs the owner's unlock, or cannot be taken back, waits for the hub with a busy button.

// Most days ask for neither: one download has both, and the card over the page (App.tsx).
const rare = () => import("../machines/JoinCard.tsx");
const JoinAnswer = part(rare, (m) => m.JoinAnswer, () => null);
const HeldAnswers = part(rare, (m) => m.HeldAnswers, () => null);

const TEXT = "type-quiet [overflow-wrap:anywhere]";
const BOX = "mt-2.5 rounded-xl bg-muted px-3.5 py-2.5 type-code [overflow-wrap:anywhere]";
const LINK = "rounded-sm underline underline-offset-[3px] outline-none hover:decoration-current focus-visible:ring-[3px] focus-visible:ring-ring/60";

/** "2 min": how long it has waited. */
const since = (at: number, now: number) => relativeTime(at, Math.max(now, at)).replace(/ ago$/, "");

/** A machine's name stays on one line: "build-box" is not cut at its hyphen. Only one that is as long as a line is. */
function MachineName({ text }: { text: string }) {
  return <RemoteText className={cn(text.length <= 24 && "whitespace-nowrap")} text={text} />;
}

/** A sentence with the name of a machine in it. */
function Named({ text, name }: { text: string; name: string | null | undefined }) {
  const at = name ? text.indexOf(name) : -1;
  if (!name || at < 0) return <Sentence text={text} />;
  return (
    <>
      <Sentence text={text.slice(0, at)} />
      <MachineName text={name} />
      <Sentence text={text.slice(at + name.length)} />
    </>
  );
}

/** The session a card is about: its title is the way to it. */
function InSession({ s }: { s: SessionSummary }) {
  return (
    <a href={href(["s", s.sessionId])} className={cn(LINK, "decoration-transparent")}>
      <RemoteText text={sessionTitle(s)} />
    </a>
  );
}

/** Who asks, and in which session; `more` requests of the same session come after this one. */
function Asks({ s, more }: { s: SessionSummary; more: number }) {
  return (
    <>
      {agentName(s.agent)} asks in <InSession s={s} />
      {more > 0 ? `${DOT}${more} more after it` : null}
    </>
  );
}

interface CardProps {
  id: string;
  /** What it asks about: another request is another card. */
  about: string;
  /** Its answers have changed: they take no tap for a moment, as when the card has just come. */
  answers?: string;
  quiet?: ReactNode;
  title: ReactNode;
  /** Under the title: a box, a second sentence. */
  more?: ReactNode;
  /** The answers. */
  children?: ReactNode;
  /** What stands over the answers needs the whole width: a change to a file, a plan. */
  wide?: boolean;
  /** The answers say what they mean: a row or a column each. */
  told?: boolean;
  /** A quiet line under the answers. */
  foot?: ReactNode;
}

/** The open card: its words, and the answers under them, or beside them where there is room. */
function Card({ id, about, answers = "", quiet, title, more, children, wide = false, told = false, foot }: CardProps) {
  const settled = useSettled(`${about} ${answers}`);
  const joined = useJoined();
  const goes = useGhost<HTMLDivElement>();
  const List = told ? AnswerChoices : Answers;
  return (
    <div
      key={about}
      ref={goes}
      data-slot="need-open"
      className={cn(
        joined ? SOON : "appear",
        "flex flex-col gap-4 px-5 pt-[18px] pb-5 @2xl/page:flex-row @2xl/page:flex-wrap @2xl/page:items-center @2xl/page:justify-between @2xl/page:gap-x-6 @2xl/page:px-7 @2xl/page:py-5",
      )}
    >
      <AskWords id={id} quiet={quiet} title={title} className={wide || told ? "@2xl/page:basis-full" : "@2xl/page:flex-[1_1_20rem]"}>
        {more}
      </AskWords>
      {/* Beside the words the round end of the last answer hangs over the ends of the lines a little. */}
      {children ? <List className={cn(told ? "@2xl/page:basis-full" : !wide && "@2xl/page:-mr-2", !settled && "pointer-events-none")}>{children}</List> : null}
      {foot ? <p className="-mt-1 type-quiet @2xl/page:-mt-2 @2xl/page:basis-full">{foot}</p> : null}
    </div>
  );
}

/** Opens this card again at its place (NeedsPanel.tsx). */
const Back = createContext<() => void>(() => undefined);

/**
 * For an answer that takes its card off the page at once. When it did not get through the card is back, and it is the
 * open one again: the next question never stands under the finger that taps "Yes" a second time.
 */
function useAnswered(): (answer: Promise<boolean>) => Promise<void> {
  const back = useContext(Back);
  return async (answer) => {
    if (!(await answer)) back();
  };
}

type Of<K extends Need["kind"]> = Extract<Need, { kind: K }>;

function Permission({ id, need, machines }: { id: string; need: Of<"permission">; machines: readonly Machine[] }) {
  const { session: s, request } = need;
  const shown = useRequest(request.toolCall, 8);
  const { asked } = shown;
  const own = ownTitle(request.toolCall);
  const on = machineOf(s, machines)?.name ?? null;
  const options = Array.isArray(request.options) ? request.options : [];
  const main = mainAnswer(options);
  const needsUnlock = useApproveStepUp(s);
  const asksUnlock = options.some(needsUnlock) && !stepUpFresh(D.stepUpApproveMaxAgeMs);
  const take = () => takeRequest(s.sessionId, request.requestId);
  const send = (o: AcpPermissionOption, went = false) => answerPermission(s.sessionId, request.requestId, o, s, went);
  const going = useOnWay(request.requestId);
  const late = lateOption(going);
  const { line, unlock } = useUnlockLine(asksUnlock && !shown.folded);
  const answered = useAnswered();
  return (
    <Card
      id={id}
      about={request.requestId}
      answers={shown.folded ? "folded" : "whole"}
      quiet={<Asks s={s} more={need.more} />}
      title={<Named text={mayWords(asked.kind, on)} name={on} />}
      wide={asked.change !== null || asked.plan !== null}
      more={
        <>
          {own ? <RemoteText className={cn(TEXT, "mt-1.5 block")} text={own} /> : null}
          <RequestWords request={shown} className="mt-2.5" />
          {line ? <p className="mt-2.5 type-label text-muted-foreground">{line}</p> : null}
        </>
      }
    >
      {/* No answer that allows stands beside words that are folded away (contracts/auth.md §9). */}
      {shown.folded ? (
        <AnswerButton look="main" onClick={shown.showAll}>
          {shown.showWords}
        </AnswerButton>
      ) : null}
      {answersOf(options)
        .filter((o) => (late === null ? !shown.folded || !o.kind.startsWith("allow") : o.optionId === late))
        .map((o) => {
          const look = answerLook(o === main ? "main" : "soft");
          if (!needsUnlock(o)) {
            return (
              <AnswerButton key={o.optionId} look={o === main ? "main" : "soft"} busy={late !== null} onClick={() => answered(answerWith(take, (went) => send(o, went)))}>
                <AnswerName name={o.name} sending={late !== null} />
              </AnswerButton>
            );
          }
          // The line over the answers names the unlock: the button needs no key of its own.
          return (
            <UnlockButton key={o.optionId} {...look} className={cn(look.className, "[&>svg]:hidden")} reason="Allow this action on your computer" maxAgeMs={D.stepUpApproveMaxAgeMs} sending={going && late !== null} {...unlock} run={() => send(o).then(take)}>
              <AnswerName name={o.name} sending={late !== null} />
            </UnlockButton>
          );
        })}
    </Card>
  );
}

/** So many questions of a longer form show before it opens; Claude asks four at a time at most. */
const QUESTIONS_MAX = 4;

function Question({ id, need }: { id: string; need: Of<"question"> }) {
  const { session: s, request } = need;
  const quick = quickQuestion(request, { linked: true });
  const told = quick?.choices.some((c) => c.note) ?? false;
  const answered = useAnswered();
  const answer = (field: string, value: string | boolean, name: string) =>
    answered(
      answerWith(
        () => takeRequest(s.sessionId, request.requestId),
        (went) => answerQuestion(s.sessionId, request.requestId, { action: "accept", content: { [field]: value } }, { went, name }),
      ),
    );
  const late = lateAnswer(useOnWay(request.requestId));
  const inSession = href(["s", s.sessionId]);
  return (
    <Card
      id={id}
      about={request.requestId}
      quiet={<Asks s={s} more={need.more} />}
      title={<RemoteText className={cn("whitespace-pre-line", !quick && "line-clamp-4")} text={request.message} />}
      more={(quick?.notes ?? questionsOf(request).slice(0, QUESTIONS_MAX)).map((text) => (
        <RemoteText key={text} className={cn(TEXT, "mt-1 block", !quick && "line-clamp-2")} text={text} />
      ))}
      told={told}
      foot={
        quick?.own ? (
          <a href={inSession} className={cn(LINK, "relative text-muted-foreground decoration-current/40 after:absolute after:-inset-x-2 after:-inset-y-3")}>
            Answer in your own words
          </a>
        ) : null
      }
    >
      {quick ? (
        quick.choices.map((c) => {
          const sending = late?.action === "accept" && late.content[quick.field] === c.value;
          const label = <AnswerName name={c.label} sending={sending} />;
          const run = () => answer(quick.field, c.value, c.label);
          if (late && !sending && !told) return null;
          return told ? (
            <AnswerChoice key={String(c.value)} label={label} note={c.note ? <RemoteText text={c.note} /> : null} busy={sending} disabled={late !== null && !sending} onClick={run} />
          ) : (
            <AnswerButton key={String(c.value)} busy={sending} onClick={run}>
              {label}
            </AnswerButton>
          );
        })
      ) : (
        <AnswerLink look="main" href={inSession}>
          Answer
        </AnswerLink>
      )}
    </Card>
  );
}

function Trust({ id, need, machines, coming }: { id: string; need: Of<"trust">; machines: readonly Machine[]; coming: boolean }) {
  const spaces = useSpaces();
  const { trust, session: s, request } = need;
  const agent = s ? agentNext(s) : request?.agent;
  const waits = " waits for you";
  const card = (asked: { words: ReactNode; answers: ReactNode } | null) => (
    <Card
      id={id}
      about={`${need.key}:${trust?.listedAt ?? ""}`}
      quiet={
        s ? (
          <>
            <InSession s={s} />
            {waits}
          </>
        ) : (
          `A new session${waits}`
        )
      }
      title={trust ? <RemoteText text={trustTitle(trust, spaces, agent, machines)} /> : "This folder needs your yes"}
      more={asked?.words}
    >
      {asked?.answers}
      {s ? (
        <AnswerLink look={trust || coming ? "soft" : "main"} href={href(["s", s.sessionId])}>
          Open the session
        </AnswerLink>
      ) : (
        <AnswerButton onClick={() => app.set({ openRequest: request })}>Open the question</AnswerButton>
      )}
    </Card>
  );
  if (!trust) return card(null);
  return (
    <TrustAsk card={trust} agent={agent} trust={(listedAt) => (s ? sessionsApi.trustSession(s.sessionId, listedAt) : sessionsApi.trustRequest(request!.requestId, listedAt))} reload={() => undefined}>
      {card}
    </TrustAsk>
  );
}

/** A session that a pause or an error has stopped, with the one button that helps (state/sessionWords.ts). */
function Stopped({ id, need, machines, now }: { id: string; need: Of<"stopped">; machines: readonly Machine[]; now: number }) {
  const { session: s } = need;
  const { line, help, detail, button, on } = sessionWords(s, machines, now);
  const more = [help, detail].filter(Boolean).join(" ");
  const answered = useAnswered();
  const retry = () =>
    answered(
      optimistic(
        () => patchSession(s.sessionId, { state: "running", pausedReason: null, errorReason: null }),
        () => sessionsApi.retry(s.sessionId),
        "Not started again.",
      ),
    );
  return (
    <Card
      id={id}
      about={`${need.key}:${s.pausedReason ?? s.errorReason ?? ""}`}
      quiet={<InSession s={s} />}
      title={<Named text={line} name={on?.name} />}
      more={
        more ? (
          <p className={cn(TEXT, "mt-1.5")}>
            <Sentence text={more} />
          </p>
        ) : null
      }
    >
      {button?.does === "retry" ? (
        <AnswerButton look="main" onClick={retry}>
          Retry
        </AnswerButton>
      ) : button?.does === "change_limit" ? (
        <AnswerLink look="main" href="#/machines?limits=1">
          Change the limit
        </AnswerLink>
      ) : null}
      <AnswerLink look={button ? "soft" : "main"} href={href(["s", s.sessionId])}>
        Open the session
      </AnswerLink>
    </Card>
  );
}

/** "A new session in docs": more than one may wait. An older hub does not say where. */
function NewSessionIn({ r: { spaceId, cwd } }: { r: SessionRequest }) {
  const projects = useProjects();
  if (spaceId === undefined || cwd === undefined) return "A new session";
  return (
    <>
      A new session in <RemoteText text={placeName({ spaceId, cwd }, projects)} />
    </>
  );
}

/** Takes a start off the list at once: one that failed is closed, one that waits is taken back. The hub may still say no. */
const endStart = (r: SessionRequest, failed: string): Promise<boolean> =>
  optimistic(
    () => {
      app.set((s) => ({ requests: s.requests.filter((x) => x.requestId !== r.requestId) }));
      return () => app.set((s) => ({ requests: s.requests.some((x) => x.requestId === r.requestId) ? s.requests : [...s.requests, r] }));
    },
    () => sessionsApi.cancelRequest(r.requestId),
    failed,
  );

/** The next form, with the words of that start where this page had them: never over something else that is written there already. */
function writeAgain(r: SessionRequest): void {
  if (!lastDraft()) draftAgain(r.requestId);
  openNewSession();
}

/** Why a new session could not start, until the owner has closed it. */
function NotStarted({ id, need }: { id: string; need: Of<"not_started"> }) {
  const { request: r } = need;
  const answered = useAnswered();
  const close = () => answered(endStart(r, "Not closed."));
  return (
    <Card
      id={id}
      about={need.key}
      title={
        <>
          <NewSessionIn r={r} /> did not start.
        </>
      }
      more={r.error ? <RemoteText className={cn(TEXT, "mt-1.5 block")} text={describeError(r.error, r.agent && agentName(r.agent))} /> : null}
    >
      <AnswerButton
        look="main"
        onClick={() => {
          writeAgain(r);
          return close();
        }}
      >
        New session
      </AnswerButton>
      <AnswerButton onClick={close}>Close</AnswerButton>
    </Card>
  );
}

/** Why a new session has not started yet, and what the owner can do about it. It starts by itself once that is done, or its machine is there. */
function StartWaits({ id, need }: { id: string; need: Of<"start_waits"> }) {
  const { request: r, on } = need;
  const { line, help } = startWaitsWords(r.pausedReason!, on, r.agent);
  const answered = useAnswered();
  return (
    <Card
      id={id}
      about={`${need.key}:${r.pausedReason}`}
      quiet={
        <>
          <NewSessionIn r={r} />
          {requestNeedsOwner(r) ? " waits for you" : null}
        </>
      }
      title={<Sentence text={line} />}
      more={
        help ? (
          <p className={cn(TEXT, "mt-1.5")}>
            <Sentence text={help} />
          </p>
        ) : null
      }
    >
      {r.pausedReason === "budget_exceeded" ? (
        <AnswerLink look="main" href="#/machines?limits=1">
          Change the limit
        </AnswerLink>
      ) : null}
      <AnswerButton onClick={() => answered(endStart(r, "Not taken back."))}>Do not start it</AnswerButton>
    </Card>
  );
}

/**
 * "Your laptop is asleep. This session waits.": one tap, and it goes on somewhere else. An ordinary move, never by itself.
 * Where no other machine can go on with it, the card says what helps.
 */
function Asleep({ id, need, machines }: { id: string; need: Of<"asleep">; machines: readonly Machine[] }) {
  const { session: s, waitsFor: on, to, more } = need;
  const all = more + 1;
  const offer = to ? offersFor(s, machines).find((o) => o.to.id === to.id) : undefined;
  const answered = useAnswered();
  return (
    <Card
      id={id}
      about={`${need.key}:${to?.id ?? ""}`}
      quiet={
        <>
          <InSession s={s} />
          {more > 0 ? ` and ${more} more` : null}
        </>
      }
      title={<Named text={`${awayWords(on, machines)}. ${waitingWords(all)}`} name={on?.name} />}
      more={
        to ? null : (
          <p className={cn(TEXT, "mt-1.5")}>
            <Named text={wakeWords(on, machines, all)} name={on?.name} />
          </p>
        )
      }
    >
      {to && offer ? (
        <AnswerButton look="main" onClick={() => answered(takeOffer(s, offer))}>
          <span>
            Continue on <MachineName text={to.name} />
          </span>
        </AnswerButton>
      ) : more > 0 && on ? (
        <AnswerLink href={href(["machines", on.id])}>Show the sessions</AnswerLink>
      ) : (
        <AnswerLink href={href(["s", s.sessionId])}>Open the session</AnswerLink>
      )}
    </Card>
  );
}

/** The most of the held paths a card names; the hub sends a sample, not the whole change. */
const SAMPLE_MAX = 8;


/** A large delete or change that the hub holds until the owner has chosen (guards.ts). */
function Held({ id, need, folder, now }: { id: string; need: Of<"held_delete">; folder: ReactNode; now: number }) {
  const { guard: g } = need;
  const { count, back, onward, deletes } = heldChoice(g);
  const answered = useAnswered();
  const listed = useHasList();
  return (
    <Card
      id={id}
      about={need.key}
      quiet={
        <>
          {folder}
          {[count, `undone by itself ${relativeTime(g.expiresAt, now)}`].map((words) => (words ? `${DOT}${words}` : ""))}
        </>
      }
      title={
        <>
          <Named text={heldWords(g)} name={g.principal.name} />.
        </>
      }
      more={
        <>
          <p className={cn(TEXT, "mt-1.5")}>{HELD_LINE}</p>
          {g.samplePaths.length > 0 ? (
            <ul aria-label="Some of the files" className={cn(BOX, "flex flex-col")}>
              {g.samplePaths.slice(0, SAMPLE_MAX).map((p) => (
                <li key={p}>
                  <RemoteText text={p} />
                </li>
              ))}
            </ul>
          ) : null}
          {listed ? <HeldAnswers g={g} back={back} onward={onward} /> : null}
        </>
      }
    >
      {listed ? null : (
        <>
          {/* What deletes nothing has two equal answers: neither is the safe one. */}
          {deletes ? null : <AnswerButton onClick={() => goOnEverywhere(g)}>{onward}</AnswerButton>}
          <AnswerButton look={deletes ? "main" : "soft"} onClick={() => answered(putBack(g))}>
            {back}
          </AnswerButton>
          {deletes ? (
            <AnswerButton look="danger" onClick={() => goOnEverywhere(g)}>
              {onward}
            </AnswerButton>
          ) : null}
        </>
      )}
    </Card>
  );
}

/** While the page changes no file (contracts/launch.md). */
const KEEP_ONE = " Keep the one you want on your computer and delete the other.";

/**
 * A file that two machines changed at once: one of the two stays, and the toast can undo it (files/twoVersions.ts). The
 * answers name the machine each version is from. When the file itself is gone the copy is all that is left, and the one
 * answer gives it the file's name again.
 */
function TwoVersions({ id, need, now }: { id: string; need: Of<"two_versions">; now: number }) {
  const { ns, copy } = need;
  const path = copy.conflictOf?.path ?? copy.path;
  const file = useFileOf(ns, copy);
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  // Files are written by code of its own, which Home does not start with.
  const files = () => import("../../files/twoVersions.ts");
  const name = <RemoteText text={baseName(path)} />;
  // The page of the file, at any width (`full=1`), where the two can be looked at beside each other.
  const at = href(["file", ns], { path: file === null ? copy.path : path, full: 1 });
  if (file === undefined) return <AskComing id={id} title={`Two machines changed ${escapeRemote(baseName(path))} at once`} />;
  return (
    <Card
      id={id}
      about={`${need.key}:${file === null ? "gone" : ""}`}
      quiet={
        <>
          <a href={at} className={cn(LINK, "decoration-current/40")}>
            <RemoteText text={path} />
          </a>
          {`${DOT}${since(need.at, now)}`}
        </>
      }
      title={file === null ? <>{name} is gone, and this version of it is left</> : <>Two machines changed {name} at once</>}
      more={
        <p className={cn(TEXT, "mt-1.5")}>
          {file === null ? (
            <>
              It is from <MachineName text={writer(copy)} />.
            </>
          ) : (
            `Both versions are kept.${awake ? "" : KEEP_ONE}`
          )}
        </p>
      }
    >
      {file === "unknown" || !awake ? (
        <AnswerLink look="main" href={at}>
          Open the file
        </AnswerLink>
      ) : file === null ? (
        <AnswerButton onClick={async () => (await files()).useOther(ns, copy)}>
          <span>Make it {name} again</span>
        </AnswerButton>
      ) : (
        <>
          <AnswerButton onClick={async () => (await files()).keepThis(ns, copy)}>
            <span>
              Keep <Whose of={file} other={copy} />
            </span>
          </AnswerButton>
          <AnswerButton onClick={async () => (await files()).useOther(ns, copy)}>
            <span>
              Keep <Whose of={copy} other={file} />
            </span>
          </AnswerButton>
        </>
      )}
    </Card>
  );
}

/** A new server that asks to come in, or whose add stopped: the same words and answers as in the sheet that adds machines. */
function NewServer({ id, need: { key, kind, add }, machines }: { id: string; need: Of<"server_asks" | "server_stopped">; machines: readonly Machine[] }) {
  const answered = useAnswered();
  const asks = kind === "server_asks";
  // The line is made in the sheet, and shows nowhere else.
  const line = useStore(app, (s) => offersLine(s.status));
  const gone = async (done: Promise<boolean>) => {
    await answered(done);
    if (asks && (await done)) toast("It was not let in. Make a new line.", "info", D.webUndoMs, line ? { label: "New line", run: () => navigate(CONNECT_HREF) } : undefined);
  };
  return (
    <Card id={id} about={`${key}:${kind}`} title={<AddTitle add={add} />} more={<AddMore add={add} machines={machines} className="mt-2" />}>
      {!asks && add.via === "line" && line ? (
        <AnswerLink look="main" href={CONNECT_HREF}>
          Try again
        </AnswerLink>
      ) : null}
      <AddAnswers add={add} gone={gone} />
    </Card>
  );
}

function Warned({ id, need }: { id: string; need: Of<"warning"> }) {
  const { title, text, detail, links = [] } = warningWords(need.warning);
  const { d, on, at } = need.warning.seen;
  return (
    <Card
      id={id}
      about={need.key}
      title={<Named text={`${title}.`} name={need.warning.seen.on} />}
      more={
        <>
          {text ? (
            <p className={cn(TEXT, "mt-1.5")}>
              <Sentence text={text} />
            </p>
          ) : null}
          {detail ? <RemoteText className={cn(BOX, "block")} text={detail} /> : null}
          {d.reason === "deletes" && at?.kind === "computer" ? <HeldAnswers on={on} back="Put the files back" onward="Delete everywhere" /> : null}
        </>
      }
    >
      {links.length > 0
        ? links.map((l) => (
            <AnswerLink key={l.label} look={links.length === 1 ? "main" : "soft"} href={l.href} {...(l.href.startsWith("https:") ? { target: "_blank", rel: "noopener noreferrer" } : {})}>
              {l.label}
            </AnswerLink>
          ))
        : null}
    </Card>
  );
}

interface Face {
  slot: string;
  /** Its line while it is closed. */
  line: ReactNode;
  /** What it is about, beside the line. */
  about?: ReactNode;
  card: (id: string) => ReactNode;
}

function useFace(need: Need, machines: readonly Machine[], now: number): Face {
  const spaces = useSpaces();
  const listed = useHasList();
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  const s = "session" in need ? need.session : null;
  const coming = useWordsComing(s?.sessionId ?? null);
  const about = s ? <RemoteText text={sessionTitle(s)} /> : undefined;
  const agent = agentName(s?.agent);
  const open = (to: SessionSummary, words: string) => (
    <AnswerLink look="main" href={href(["s", to.sessionId])}>
      {words}
    </AnswerLink>
  );
  switch (need.kind) {
    case "join": {
      const who = <RemoteText text={need.join.name} />;
      const line = <>{who} wants to join</>;
      return { slot: "need-card", line, about: systemWords(need.join), card: (id) => <Card id={id} about={need.key} wide title={listed ? line : <>Add {who}?</>} more={<JoinAnswer join={need.join} />} /> };
    }
    case "permission":
      return { slot: "need-card", line: asksWords(agent, askedOf(need.request.toolCall).kind), about, card: (id) => <Permission key={need.request.requestId} id={id} need={need} machines={machines} /> };
    case "question":
      return { slot: "need-card", line: `${agent} asks a question`, about, card: (id) => <Question id={id} need={need} /> };
    case "asks": {
      const line = `${agent} waits for your answer`;
      return {
        slot: "need-card",
        line,
        about,
        card: (id) =>
          coming ? (
            <AskComing id={id} title={line} />
          ) : (
            <Card id={id} about={need.key} quiet={<InSession s={need.session} />} title={`${line}.`}>
              {open(need.session, "Answer")}
            </Card>
          ),
      };
    }
    case "asks_in_terminal": {
      const on = machineOf(need.session, machines)?.name;
      const line = `${agent} asks in its terminal`;
      return {
        slot: "need-card",
        line,
        about,
        card: (id) => (
          <Card id={id} about={need.key} quiet={<InSession s={need.session} />} title={<Named text={`${line}${on ? ` on ${on}` : ""}.`} name={on} />}>
            {open(need.session, "Open the session")}
          </Card>
        ),
      };
    }
    case "asleep": {
      const more = need.more > 0 ? ` and ${need.more} more` : null;
      return {
        slot: "need-card",
        line: <Named text={awayWords(need.waitsFor, machines)} name={need.waitsFor?.name} />,
        about: (
          <>
            {about}
            {more}
          </>
        ),
        card: (id) => <Asleep id={id} need={need} machines={machines} />,
      };
    }
    case "stopped": {
      const { line, on } = sessionWords(need.session, machines, now);
      return { slot: "need-card", line: <Named text={line.replace(/\.$/, "")} name={on?.name} />, about, card: (id) => <Stopped id={id} need={need} machines={machines} now={now} /> };
    }
    case "trust":
      return {
        slot: "need-card",
        line: need.trust ? <RemoteText text={trustTitle(need.trust, spaces, s ? agentNext(s) : need.request?.agent, machines)} /> : "A folder needs your yes",
        about: about ?? "A new session",
        card: (id) => <Trust id={id} need={need} machines={machines} coming={coming} />,
      };
    case "start_waits":
      return { slot: "need-card", line: <Sentence text={startWaitsWords(need.request.pausedReason!, need.on, need.request.agent).line.replace(/\.$/, "")} />, about: <NewSessionIn r={need.request} />, card: (id) => <StartWaits id={id} need={need} /> };
    case "not_started":
      return {
        slot: "need-card",
        line: (
          <>
            <NewSessionIn r={need.request} /> did not start
          </>
        ),
        about: need.request.error ? <RemoteText text={describeError(need.request.error, need.request.agent && agentName(need.request.agent))} /> : undefined,
        card: (id) => <NotStarted id={id} need={need} />,
      };
    case "server_asks":
    case "server_stopped":
      return { slot: "need-card", line: need.kind === "server_asks" ? "A new server asks to come in" : "Adding a server stopped", about: <RemoteText text={need.add.name} />, card: (id) => <NewServer id={id} need={need} machines={machines} /> };
    case "held_delete": {
      const space = spaces.find((x) => x.spaceId === need.guard.namespace);
      const folder = space ? <RemoteText text={space.name} /> : `${agentName(/^agt_(.+)/.exec(need.guard.namespace)?.[1])}'s files`;
      return { slot: "guard-card", line: <Named text={heldWords(need.guard)} name={need.guard.principal.name} />, about: folder, card: (id) => <Held id={id} need={need} folder={folder} now={now} /> };
    }
    case "two_versions": {
      const path = need.copy.conflictOf?.path ?? need.copy.path;
      return {
        slot: "two-versions",
        line: (
          <>
            <RemoteText text={baseName(path)} /> changed on two machines
          </>
        ),
        about: <RemoteText text={path} />,
        card: (id) => <TwoVersions id={id} need={need} now={now} />,
      };
    }
    case "many_versions": {
      const line = `${need.copies.length} files changed on two machines at once`;
      return {
        slot: "two-versions",
        line,
        card: (id) => (
          <Card id={id} about={need.key} title={`${line}.`} more={<p className={cn(TEXT, "mt-1.5")}>Both versions of each are kept.{awake ? null : KEEP_ONE}</p>}>
            <AnswerLink look="main" href="#/needs?show=files">
              Show the files
            </AnswerLink>
          </Card>
        ),
      };
    }
    case "warning":
      return { slot: "need-warning", line: <Named text={warningWords(need.warning).title} name={need.warning.seen.on} />, card: (id) => <Warned id={id} need={need} /> };
  }
}

/** The line of a card that is closed: what it is, and what it is about. */
function Line({ id, face }: { id: string; face: Face }) {
  // Where a card has just closed it comes in the card's place.
  const joined = useJoined();
  return (
    <CollapsibleTrigger
      className={cn(
        joined && "appear",
        // At the round ends of the panel its two lines keep a little more clear of the edge.
        "group-first/need:min-h-16 group-first/need:pt-3 group-nth-last-2/need:min-h-16 group-nth-last-2/need:pb-3 @2xl/page:group-first/need:min-h-[52px] @2xl/page:group-first/need:pt-2 @2xl/page:group-nth-last-2/need:min-h-[52px] @2xl/page:group-nth-last-2/need:pb-2",
        "flex min-h-[60px] w-full items-center gap-3 rounded-(--radius-panel) py-2 pr-[18px] pl-5 text-left outline-none press focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset @2xl/page:min-h-[52px] @2xl/page:pr-6 @2xl/page:pl-7",
      )}
    >
      <span id={id} className="flex min-w-0 flex-1 flex-col @2xl/page:flex-row @2xl/page:items-baseline @2xl/page:gap-3">
        <span className="line-clamp-2 type-row font-semibold text-balance @2xl/page:line-clamp-1 @2xl/page:max-w-[70%] @2xl/page:shrink-0">{face.line}</span>
        {face.about ? <span className="min-w-0 truncate type-quiet text-muted-foreground">{face.about}</span> : null}
      </span>
      <ChevronDown aria-hidden="true" className="size-[18px] shrink-0" />
    </CollapsibleTrigger>
  );
}

/**
 * One need: a line with its card behind it. `open` is one at a time, and which one is the panel's to say. `onBack` is
 * called when an answer that showed at once did not get through.
 */
export function NeedItem({ need, open, onOpen, onBack, machines, now }: { need: Need; open: boolean; onOpen: () => void; onBack: () => void; machines: readonly Machine[]; now: number }) {
  const id = useId();
  const face = useFace(need, machines, now);
  const joined = useJoined();
  const late = useContext(Late);
  // Words that take the place of bars in a card that is open already have nothing to wait for.
  const wasOpen = useRef(false);
  useEffect(() => void (wasOpen.current = open));
  return (
    <Collapsible asChild open={open} onOpenChange={(next) => next && onOpen()}>
      <section
        data-slot={face.slot}
        data-part={need.key}
        aria-labelledby={id}
        className={cn(
          joined && SOON,
          "group/need relative min-w-0 not-first:before:absolute not-first:before:inset-x-5 not-first:before:top-0 not-first:before:h-px not-first:before:bg-(--ask-line) @2xl/page:not-first:before:inset-x-7",
        )}
      >
        {open ? null : <Line id={id} face={face} />}
        <CollapsibleContent>
          {open ? (
            <Late value={late && !wasOpen.current}>
              <Back value={onBack}>{face.card(id)}</Back>
            </Late>
          ) : null}
        </CollapsibleContent>
      </section>
    </Collapsible>
  );
}
