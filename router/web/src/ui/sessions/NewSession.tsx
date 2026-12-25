import { useEffect, useRef, useState } from "react";
import { X } from "lucide-react";
import { modeLabel } from "../../state/agentMode.ts";
import { app, type NewSessionAt } from "../../state/app.ts";
import { Attachments } from "../../state/attach.ts";
import { noteFirstWords, STARTING } from "../../state/firstWords.ts";
import { canTake, startsFor } from "../../state/moves.ts";
import { boxOf } from "../../state/outbox.ts";
import { textPrompt } from "../../state/prompt.ts";
import { useProjects } from "../../state/projects.ts";
import { forgetNext, startPlace, useStartWith, type Place } from "../../state/start.ts";
import { openSession, warmSession } from "../../state/sessionDeps.ts";
import { forgetDraft, keepDraft, keepFor, lastDraft, type StartDraft } from "../../state/startDraft.ts";
import { browserStarter, startRequest, type Starting } from "../../state/starting.ts";
import { useStore } from "../../state/store.ts";
import { currentRoute, href, navigate } from "../router.ts";
import { OfflineLine } from "../shared/Lines.tsx";
import { useUnlock } from "../shared/useUnlock.ts";
import { useDropTarget } from "./Attach.tsx";
import { AWAY, CLOSE, SCROLLS } from "./NewSessionWaiting.tsx";
import { StartForm } from "./StartForm.tsx";
import { StartingView } from "./StartingView.tsx";
import { startIn, useStartMode } from "./StartMode.tsx";
import { giveEntry, StartRoom } from "./StartRoom.tsx";

// New session: "What would you like to build?", what it runs with, and Start. The tap turns the form into the first
// picture of the session: the moon goes, the owner's words go up to their place, and what the start waits for stands in
// the prompt box. When the hub has the session its own page comes in underneath, with the same words at the same place,
// and this one goes. From the tap to the first word there is no empty page: before this code is there its stand-in
// shows (NewSessionWaiting.tsx), and this one goes on where that one was.

/** The session is loaded ahead for so long at most: its page then has its first message at once. */
const WARM_WITHIN_MS = 1200;
/** The session's page has had this long to show what the session began with; then it shows what it has. */
const SHOWS_WITHIN_MS = 4000;
/** With a mouse a new screen fades in (index.css): it covers what is under it after so long. */
const FADED_IN_MS = 160;
/** The form is there for a moment more while the session begins, on its way out (newSession.css). */
const FORM_GOES_MS = 200;
/** And so is the start when the form comes back. */
const START_GOES_MS = 100;

/**
 * The hub keeps the first prompt in the session's queue until the machine begins with it. The session's page shows it
 * from its first frame on all the same, as one that was sent there (state/outbox.ts): it keeps its place when its record
 * comes, and until then the page says what it waits for.
 */
function showFirst(sessionId: string, text: string): void {
  const { detail, blocks } = openSession(sessionId).store.get();
  const first = detail?.queue[0];
  if (!first || blocks.some((b) => b.kind === "user")) return;
  const { store } = boxOf(sessionId);
  if (store.get().out.some((o) => o.promptId === first.promptId)) return;
  store.set((s) => ({ out: [{ key: first.promptId, text, attachments: new Attachments(), content: first.content, state: "sent", problem: null, promptId: first.promptId, at: first.queuedAt, waits: false, after: null }, ...s.out] }));
}

/** Whether the session's own page shows it: its first message, or its prompt box where it began without one. */
function pageShows(withWords: boolean): boolean {
  const page = document.querySelector('[data-slot="app-main"] [data-slot="session-screen"]');
  if (!page || page.querySelector('[data-slot="skeleton-region"]')) return false;
  return page.querySelector(withWords ? '[data-slot="msg-user"]' : '[data-slot="composer"]') !== null;
}

/** Until that page shows `text`, or its prompt box where there is none. */
function untilPageShows(sessionId: string, text: string | null): Promise<void> {
  return new Promise((done) => {
    const since = performance.now();
    const look = () => {
      const waited = performance.now() - since;
      if (text !== null) showFirst(sessionId, text);
      if ((waited >= FADED_IN_MS && pageShows(text !== null)) || waited > SHOWS_WITHIN_MS) done();
      else requestAnimationFrame(look);
    };
    look();
  });
}

const soon = (ms: number) => new Promise<void>((done) => setTimeout(done, ms));

/** `next`: it takes the place of one whose session starts; `onNext` asks for that. */
export function NewSession({ at, next = false, onNext, onClose }: { at: NewSessionAt; next?: boolean; onNext?: () => void; onClose: () => void }) {
  const [was] = useState(lastDraft);
  const [files] = useState(() => was?.files ?? new Attachments());
  const along = useStore(files.store, (s) => s.list);
  /** What the start that goes on is made of. */
  const sent = useRef<StartDraft | null>(null);
  const [starter] = useState(() => {
    const it = browserStarter(null, {
      leave: (requestId) => void (sent.current && keepFor(requestId, sent.current)),
      // The next form has the words again, unless something else is typed in it already.
      lost: () => void (lastDraft() ?? keepDraft(sent.current)),
    });
    // The session has its first words for a title from the moment it is in the list.
    it.store.subscribe(({ now }) => now.step === "created" && noteFirstWords(now.sessionId, sent.current?.text ?? ""));
    return it;
  });
  const now = useStore(starter.store, (s) => s.now);

  const projects = useProjects();
  const fresh = useStore(app, (s) => s.status !== null && s.sessionsLoaded && !s.stale);
  const [picked, setPicked] = useState<Place | null>(() => (at.spaceId ? { spaceId: at.spaceId, cwd: at.cwd ?? "" } : (was?.place ?? null)));
  // The project he looks at, or used last: settled once the hub has answered, so that no field changes by itself.
  const [usual, setUsual] = useState<Place | null>(null);
  const proposed = usual ?? startPlace(null, currentRoute(), projects, app.get().sessions);
  if (fresh && !usual && proposed) setUsual(proposed);
  const place = picked ?? proposed;
  const [text, setText] = useState(was?.text ?? "");
  const start = useStartWith(place);
  const modes = useStartMode(start, was);
  const { mode, kept } = modes;
  const [firstMode, otherModes] = [kept.mode, kept.otherModes];
  const { confirm } = useUnlock("Start this session", start.machine !== null && startsFor(start.machine));
  const field = useRef<HTMLTextAreaElement>(null);
  const [from, setFrom] = useState<number | null>(null);
  const target = useRef<HTMLDivElement>(null);
  const over = useDropTarget(files, target);

  const something = text.trim() !== "" || along.length > 0;
  useEffect(() => {
    keepDraft(something || picked ? { place: at.spaceId ? null : picked, text, mode: firstMode, otherModes, files } : null);
  }, [something, text, picked, firstMode, otherModes, files, at.spaceId]);
  const waitsAs = "request" in now && now.request ? now.request.requestId : null;
  useEffect(() => {
    if (waitsAs && sent.current) keepFor(waitsAs, sent.current);
  }, [waitsAs]);

  const onStart = () => {
    if (!place || now.step !== "form") return;
    setFrom(field.current?.getBoundingClientRect().top ?? null);
    sent.current = { place, text, ...kept, files };
    noteFirstWords(STARTING, text);
    const body = startRequest({ agent: start.agent, ...place, prompt: text.trim() ? textPrompt(text) : null, mode, deviceId: start.machine && canTake(start.machine) ? start.machine.id : null, modelId: start.modelId });
    void starter.start(body, {
      run: (send) => startIn(start.agent, mode, start.machine, confirm, send),
      prompt: along.length > 0 ? { of: along.map((a) => a.id).join(), make: () => files.finish(text, { spaceId: place.spaceId, dir: place.cwd }) } : undefined,
    });
  };

  /** The session is there with its words: the next form is empty, and its project's next session is as this one. */
  const begun = useRef<() => void>(() => undefined);
  begun.current = () => {
    forgetDraft(files);
    if (sent.current) forgetNext(sent.current.place, projects);
  };
  useEffect(
    () => () => {
      const { step } = starter.store.get().now;
      if (step === "created") return begun.current();
      // What has begun goes on without this page.
      if (step !== "form") keepDraft(null);
      starter.leave();
      starter.store.subscribe((s) => s.now.step === "created" && begun.current());
    },
    [starter],
  );

  // The hub has it: its page opens under this one, and this one goes when that one shows the same.
  const [handing, setHanding] = useState(false);
  const [done, setDone] = useState(false);
  const stays = useRef(false);
  const created = now.step === "created" ? now.sessionId : null;
  useEffect(() => {
    if (!created) return;
    let here = true;
    const page = href(["s", created]);
    setHanding(true);
    // The shell closes New session when the address changes. The way to its own session is no reason to; any other is.
    stays.current = true;
    const stay = app.subscribe((s) => {
      if (stays.current && s.newSession === null && s.auth !== "signed_out" && location.hash === page) app.set({ newSession: at });
    });
    void (async () => {
      await Promise.race([warmSession(created).catch(() => undefined), soon(WARM_WITHIN_MS)]);
      if (!here) return;
      navigate(page, giveEntry());
      await untilPageShows(created, something ? text : null);
      if (here) setDone(true);
    })();
    return () => {
      here = false;
      stay();
    };
    // Once for a session.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [created]);

  const close = () => {
    stays.current = false;
    onClose();
  };

  const step = now.step === "created" ? "waiting" : now.step;
  const [form, setForm] = useState<"here" | "goes" | "gone">("here");
  // In a room that is there a form comes in by itself: the one of the next session, and one that is there again because its
  // start was taken back, or failed (newSession.css).
  const [back, setBack] = useState<"next" | "again" | undefined>(next ? "next" : undefined);
  if (step === "form" && form !== "here") setForm("here");
  if (step !== "form" && form === "here") setForm("goes");
  if (step !== "form" && back !== "again") setBack("again");
  useEffect(() => {
    if (form !== "goes") return;
    const t = setTimeout(() => setForm("gone"), FORM_GOES_MS);
    return () => clearTimeout(t);
  }, [form]);

  const [started, setStarted] = useState<Exclude<Starting, { step: "form" }> | null>(null);
  if (now.step !== "form" && started !== now) setStarted(now);
  useEffect(() => {
    if (step !== "form" || !started) return;
    const t = setTimeout(() => setStarted(null), START_GOES_MS);
    return () => clearTimeout(t);
  }, [step, started]);

  // Another tap on New session. What starts goes on by itself, and the next form is there; an open form is typed in.
  const asked = useRef(at);
  useEffect(() => {
    if (asked.current === at) return;
    asked.current = at;
    if (step === "form") return field.current?.focus();
    if (created) return;
    // Its words have left with the start: the next form is empty.
    keepDraft(null);
    onNext?.();
    // For a tap, and for nothing else.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [at]);

  return (
    <StartRoom onClose={close} handing={handing} done={done} step={now.step} here={next}>
      {(leave) => (
        <div ref={target} className="relative min-h-0 flex-1">
          {form === "gone" ? null : (
            <div data-slot="page-scroll" data-back={form === "here" ? back : undefined} inert={form === "goes"} className={form === "goes" ? "lf-goes absolute inset-0 overflow-hidden" : SCROLLS}>
              {/* The light around the moon goes over the edge of a phone: nothing scrolls sideways for it. */}
              <div className="overflow-x-clip">
                <StartForm
                  place={place}
                  text={text}
                  modes={modes}
                  files={files}
                  problem={now.step === "form" ? now.problem : null}
                  field={field}
                  onPlace={setPicked}
                  onText={setText}
                  onStart={onStart}
                />
              </div>
            </div>
          )}
          {step === "form" && !started ? (
            <>
              <button type="button" aria-label="Close" onClick={leave} className={CLOSE}>
                <X aria-hidden="true" />
              </button>
              <div className={AWAY}>
                <OfflineLine />
              </div>
            </>
          ) : null}
          {started && place ? (
            <StartingView
              now={started}
              going={step === "form"}
              place={place}
              text={text.trim()}
              along={along}
              mode={mode}
              modeName={modeLabel(mode, modes.modes)}
              start={start}
              from={from}
              onLeave={leave}
              onCancel={() => starter.cancel()}
              onStartOn={(id) => starter.startOn(id)}
              onTrust={(listedAt) => starter.trust(listedAt)}
              onRead={() => starter.read()}
            />
          ) : null}
          {over && step === "form" ? (
            <div className="drop">
              <span>Drop it to send it along</span>
            </div>
          ) : null}
        </div>
      )}
    </StartRoom>
  );
}
