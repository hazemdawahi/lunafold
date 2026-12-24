import { useState } from "react";
import { ChevronRight } from "lucide-react";
import { CopyButton } from "../../render/CodeBlock.tsx";
import { Coloured, languageOfPath, useColours } from "../../render/colours.tsx";
import { Markdown } from "../../render/Markdown.tsx";
import { Escaped, RemoteText } from "../../render/remoteText.tsx";
import { scrolls } from "../../render/scrolls.ts";
import type { Step } from "../../state/steps.ts";
import { ContentView, Fields, LINES, PlainText, RawJson, Shortened, useDisplay, usePathWords } from "./content.tsx";
import { DiffView, FileName } from "./Diff.tsx";
import { StepLine } from "./Steps.tsx";

// An opened step: the file or the command it was about, what it changed, what came back, and every other field of its
// input by its name. Nothing the agent sent is left out (contracts/DECISIONS.md D-413).

const [commandScrolls, outputScrolls, linesScroll] = [scrolls("Command"), scrolls("Output"), scrolls("Lines of the file")];

/**
 * A command and what came back, in one frame as a terminal has them. The command wraps, so that all of it is read. Of a
 * long answer the end shows, as that is where a command says how it went.
 */
function Command({ command, output, exit }: { command: string; output: string; exit: number | null }) {
  const [all, setAll] = useState(false);
  const colours = useColours(command, "bash");
  const lines = output.split("\n");
  // One or two lines more are shown at once: the button would take their place.
  const folded = !all && lines.length > LINES + 2;
  return (
    <div data-slot="command" className="step-text">
      <div className="command-line">
        <pre ref={commandScrolls}>
          <Coloured text={command} colours={colours} />
        </pre>
        <CopyButton text={command} label="Copy the command" />
      </div>
      {output ? (
        <div className="command-output">
          {folded ? (
            <button type="button" data-grows className="more-button" onClick={() => setAll(true)}>
              Show all {lines.length} lines
            </button>
          ) : null}
          <pre ref={outputScrolls}>
            <Escaped text={folded ? lines.slice(-LINES).join("\n") : output} />
          </pre>
          <CopyButton text={output} label="Copy the output" />
        </div>
      ) : null}
      {exit !== null ? <p className="command-exit">Exit code {exit}</p> : null}
    </div>
  );
}

/** What was read of a file: its lines, each with its number, in their colours. */
function FilePart({ path, words, read }: { path: string; words: string; read: NonNullable<Step["read"]> }) {
  const show = useDisplay();
  const [all, setAll] = useState(false);
  const text = show(read.text);
  const colours = useColours(text, languageOfPath(path));
  const lines = text.split("\n");
  const folded = !all && lines.length > LINES + 2;
  const digits = String(read.from + lines.length - 1).length;
  let at = 0;
  return (
    <figure data-slot="file-part" className="diff">
      <figcaption className="diff-name">
        <FileName path={path} words={words} />
        <CopyButton text={text} label="Copy these lines" />
      </figcaption>
      <div ref={linesScroll} className="diff-rows" data-all={all || undefined} style={{ "--numbers": `${Math.max(3, digits + 1)}ch` } as React.CSSProperties}>
        {(folded ? lines.slice(0, LINES) : lines).map((line, i) => {
          const from = at;
          at += line.length + 1;
          return (
            <div key={i} className="diff-row">
              <i aria-hidden="true">{read.from + i}</i>
              <code>
                <Coloured text={line} colours={colours} from={from} />
              </code>
            </div>
          );
        })}
      </div>
      {folded ? (
        <button type="button" data-grows className="more-button mb-2 ml-3" onClick={() => setAll(true)}>
          Show all {lines.length} lines
        </button>
      ) : null}
    </figure>
  );
}

function OneStep({ s }: { s: Step }) {
  const show = useDisplay();
  const words = usePathWords();
  // A change names its own file, and so does what was read of one.
  const named = new Set(s.read ? s.files : s.diffs.map((d) => d.path));
  const files = s.files.filter((f) => !named.has(f));
  const command = s.command?.trim() ?? null;
  // What the agent says of a command stands over it: a title that is not the command itself, and its description.
  const about = command === null ? undefined : s.rest.find((f) => f.name === "description");
  const title = command !== null && ![command, command.split("\n")[0]].includes(s.title.trim()) ? s.title : null;
  const rest = s.rest.filter((f) => f !== about);
  return (
    <div className="steps-body">
      {[...new Set([title, about?.value])].map((text) =>
        text ? (
          <p key={text} className="step-about">
            <RemoteText text={show(text)} />
          </p>
        ) : null,
      )}
      {files.length > 0 ? (
        <p className="step-files">
          {files.map((f) => (
            <FileName key={f} path={f} words={words(f)} />
          ))}
        </p>
      ) : null}
      {command !== null ? <Command command={show(command)} output={show(s.output)} exit={s.exit} /> : null}
      {s.read ? <FilePart path={s.files[0]!} words={words(s.files[0]!)} read={s.read} /> : null}
      {s.plan !== null ? (
        <div className="said lf-prose">
          <Markdown source={show(s.plan)} />
        </div>
      ) : null}
      {s.diffs.map((d, i) => (
        <DiffView key={`${d.path}:${i}`} piece={d} words={words(d.path)} />
      ))}
      {command === null && s.output ? <PlainText text={s.output} quiet label="Copy the output" /> : null}
      {s.others.map((b, i) => (
        <ContentView key={i} block={b} />
      ))}
      <Fields list={rest} />
      {s.whole !== undefined && s.whole !== null ? <RawJson value={s.whole} /> : null}
      {s.truncated ? <Shortened>Long output was shortened.</Shortened> : null}
    </div>
  );
}

function Nested({ s, working }: { s: Step; working: boolean }) {
  const [opened, setOpened] = useState(false);
  return (
    <details data-slot="step" className="steps" onToggle={(e) => (e.stopPropagation(), e.currentTarget.open && setOpened(true))}>
      <summary>
        <StepLine steps={[s]} working={working} />
        <ChevronRight aria-hidden="true" className="chevron" />
      </summary>
      {opened ? <OneStep s={s} /> : null}
    </details>
  );
}

export function StepDetails({ steps, working }: { steps: readonly Step[]; working: boolean }) {
  if (steps.length === 1) return <OneStep s={steps[0]!} />;
  return (
    <div className="steps-body several">
      {steps.map((s) => (
        <Nested key={s.id} s={s} working={working} />
      ))}
    </div>
  );
}
