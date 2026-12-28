import { Fragment, useCallback, useRef } from "react";
import { WifiOff } from "lucide-react";
import { app, askAgain } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { offlineWords, WAIT } from "../../state/words.ts";
import { RemoteSentence } from "../../render/remoteText.tsx";
import { useHubWay, useNow, useSlow } from "../hooks.ts";
import { slideFrom } from "../motion.ts";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// Lines of the page: a sentence of state/words.ts, a wait that takes long, and the hub that cannot be reached.

/** A command: a narrow line breaks between its words, never inside `--on`. */
function Command({ text }: { text: string }) {
  return (
    <code className="font-mono text-[0.92em] font-medium text-foreground">
      {text.split(" ").map((word, i) => (
        <Fragment key={i}>
          {i > 0 ? " " : null}
          <span className="whitespace-nowrap">{word}</span>
        </Fragment>
      ))}
    </code>
  );
}

/** A sentence that may hold a machine's or a file's name (remote text); what stands between backticks is code. */
export function Sentence({ text, className }: { text: string; className?: string }) {
  const parts = text.split(/`([^`]+)`/);
  if (parts.length === 1) return <RemoteSentence text={text} className={className} />;
  return (
    <span className={className}>
      {parts.map((part, i) =>
        i % 2 === 1 ? (
          <Command key={i} text={part} />
        ) : part ? (
          <RemoteSentence key={i} text={part} />
        ) : (
          <Fragment key={i} />
        ),
      )}
    </span>
  );
}

const QUIET = "flex min-w-0 items-center justify-center gap-2 text-center type-quiet text-muted-foreground";
/** 44 px to a finger, without making the line higher. */
const LINK_BUTTON = "relative h-auto shrink-0 rounded-md px-1 py-0.5 type-quiet font-semibold text-brand-text after:absolute after:-inset-x-2 after:-inset-y-2.5";

/** After this long a wait has a way out too. */
const GIVE_UP_AFTER_MS = 10_000;

/**
 * What a wait of more than 2 seconds says. It takes no room before that, and after 10 seconds it offers to ask again.
 * While the hub cannot be reached the line under the top bar says that (OfflineLine), and this one says nothing. `wait`
 * is a line of WAIT (state/words.ts).
 */
export function SlowLine({ active, wait = WAIT.slow, onAgain = askAgain, className }: { active: boolean; wait?: string; onAgain?: () => void; className?: string }) {
  const slow = useSlow(active);
  const long = useSlow(active, GIVE_UP_AFTER_MS);
  const way = useHubWay();
  if (!slow || way === "away" || (way === "slow" && wait === WAIT.slow)) return null;
  return (
    <p role="status" data-slot="slow-line" className={cn(QUIET, "appear", className)}>
      <Sentence text={wait} className="min-w-0" />
      {long ? (
        <Button variant="link" className={LINK_BUTTON} onClick={onAgain}>
          Try again
        </Button>
      ) : null}
    </p>
  );
}

/**
 * The one quiet line while the hub cannot be reached: how old what is on the screen is. It stands under the top bar. While
 * the page still shows its copy of last time and the hub is only slow, the same line says that. On a phone it may come and
 * go often: what a page shows under it slides to its new place, down and up again (the words of a session do so in
 * ChatScroll.tsx). On a screen that opens while the hub is away it is there from the start, and nothing moves.
 */
export function OfflineLine() {
  const way = useHubWay();
  const at = useStore(app, (s) => s.heardAt);
  const rests = useStore(app, (s) => s.rests);
  const now = useNow();
  const fromStart = useRef(way !== "there");
  const makeRoom = useCallback((line: HTMLDivElement | null) => {
    const page = line?.nextElementSibling;
    if (!line || !page?.matches('[data-slot="page-scroll"]')) return;
    const room = line.offsetHeight;
    if (!fromStart.current) slideFrom(page.firstElementChild, -room);
    fromStart.current = false;
    return () => slideFrom(page.firstElementChild, room);
  }, []);
  if (way === "there") return null;
  return (
    <div ref={makeRoom} role="status" data-slot="offline-line" data-way={way} className={cn(QUIET, "relative z-[1] min-h-[34px] shrink-0 px-4 py-1.5 appear")}>
      {way === "slow" ? (
        <span className="min-w-0">{WAIT.slow}</span>
      ) : (
        <>
          {/* Nothing is wrong with the network of somebody whose hub rests until the next free day. */}
          {rests === null ? <WifiOff aria-hidden="true" className="size-4 shrink-0" strokeWidth={1.8} /> : null}
          <span className="min-w-0">{rests ?? offlineWords(at, now)}</span>
          <Button variant="link" className={LINK_BUTTON} onClick={askAgain}>
            Try again
          </Button>
        </>
      )}
    </div>
  );
}
