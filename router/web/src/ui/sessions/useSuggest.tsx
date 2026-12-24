import { useCallback, useId, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode, type RefObject, type TextareaHTMLAttributes } from "react";
import type { AcpAvailableCommand } from "../../contract.ts";
import type { Place } from "../../state/start.ts";
import { part } from "../shell/part.tsx";
import { putWords, tokenAt } from "./token.ts";

// "@" and "/" in the words of a prompt: the list (Suggest.tsx), and what its field needs for it. Its download begins with
// the first word that opens it. An open session has the list over its box. The field of a new one is high and stands in
// the middle of the page: there the list hangs at the line that is typed, where the eye is (`atLine`).

const Suggest = part(() => import("./Suggest.tsx"), (m) => m.Suggest, () => null);

const NONE: readonly AcpAvailableCommand[] = [];

export interface Suggesting {
  /** The list; null while no word opens one. One at a line belongs right after the field, in the same positioned parent. */
  list: ReactNode;
  /** What the field needs for it. */
  props: Pick<TextareaHTMLAttributes<HTMLTextAreaElement>, "aria-controls" | "aria-activedescendant" | "aria-autocomplete" | "autoComplete" | "onSelect" | "onFocus" | "onBlur">;
  /** The caret after a change of the text. */
  onCaret: (at: number) => void;
  /** True when the key was the list's: the field and the page leave it alone. */
  takes: (e: KeyboardEvent) => boolean;
}

/** The styles of a field that decide where its words stand. */
const WORDS_AT = ["boxSizing", "width", "padding", "border", "fontFamily", "fontSize", "fontWeight", "fontStyle", "letterSpacing", "lineHeight", "tabSize", "textIndent"] as const;

/**
 * The top and the foot of the line with the character `at`, from the top edge of the field; one that is out of sight
 * counts as the nearest that is not. No browser tells: a twin of the field with the same words does.
 */
function lineOf(el: HTMLTextAreaElement, at: number): { top: number; foot: number } {
  const css = getComputedStyle(el);
  const twin = document.createElement("div");
  for (const name of WORDS_AT) twin.style[name] = css[name];
  Object.assign(twin.style, { position: "absolute", visibility: "hidden", whiteSpace: "pre-wrap", overflowWrap: "break-word" });
  const mark = document.createElement("span");
  mark.textContent = el.value.slice(at, at + 1) || ".";
  twin.append(el.value.slice(0, at), mark);
  el.parentElement!.append(twin);
  const [line, high] = [mark.offsetTop - el.scrollTop, mark.offsetHeight];
  twin.remove();
  const top = Math.max(0, Math.min(line, el.clientHeight - high));
  return { top, foot: top + high };
}

const GAP = 6;
/** A list with less room than this under its line goes over it, where there is more. */
const ENOUGH = 200;
const HIGHEST = 340;

/** Where the list hangs: at the line of its word, on the side with room for it, and never past what is in view. */
function placeAt(el: HTMLTextAreaElement, at: number): CSSProperties {
  const { top, foot } = lineOf(el, at);
  const field = el.getBoundingClientRect();
  const view = (el.closest('[data-slot="page-scroll"]') ?? document.documentElement).getBoundingClientRect();
  const under = view.bottom - (field.top + foot) - 2 * GAP;
  const over = field.top + top - view.top - 2 * GAP;
  const up = under < ENOUGH && over > under;
  const room = { "--room": `${Math.round(Math.min(HIGHEST, up ? over : under))}px` } as CSSProperties;
  return up ? { bottom: `calc(100% - ${Math.round(top - GAP)}px)`, ...room } : { top: `${Math.round(foot + GAP)}px`, ...room };
}

export function useSuggest({
  text,
  onText,
  field,
  place,
  commands = NONE,
  atLine = false,
}: {
  text: string;
  onText: (text: string) => void;
  field: RefObject<HTMLTextAreaElement | null>;
  /** The folder whose files "@" names. */
  place: Place | null;
  /** What "/" offers: the commands that the agent has named. */
  commands?: readonly AcpAvailableCommand[];
  atLine?: boolean;
}): Suggesting {
  const id = useId();
  const keys = useRef<((e: KeyboardEvent) => boolean) | null>(null);
  const [caret, setCaret] = useState(0);
  const [active, setActive] = useState<string | null>(null);
  const [focused, setFocused] = useState(false);
  /** The word whose list was put away: it stays away until another word begins. */
  const [away, setAway] = useState<string | null>(null);
  const [at, setAt] = useState<CSSProperties | null>(null);

  const word = focused ? tokenAt(text, caret) : null;
  const name = word && `${word.sign}${word.from}`;
  const token = name !== away ? word : null;
  if (!word && away !== null) setAway(null);

  // After a pick the caret stands behind it, in the same moment: the next key may be on its way already.
  const goTo = useRef<number | null>(null);
  useLayoutEffect(() => {
    if (goTo.current === null) return;
    field.current?.focus();
    field.current?.setSelectionRange(goTo.current, goTo.current);
    goTo.current = null;
  });
  // Measured before the paint, once for a word: the list does not follow the letters.
  const from = token?.from ?? null;
  useLayoutEffect(() => {
    setAt(!atLine || from === null || !field.current ? null : placeAt(field.current, from));
    if (from === null) setActive(null);
  }, [from, field, atLine]);

  const onAway = useCallback(() => setAway(name), [name]);
  const onPick = (words: string, more: boolean) => {
    if (!token) return;
    const next = putWords(text, token, caret, words);
    onText(next.text);
    setCaret(next.caret);
    goTo.current = next.caret;
    if (!more) setActive(null);
  };
  const list = token ? <Suggest token={token} id={id} commands={commands} place={place} keys={keys} onActive={setActive} onPick={onPick} onAway={onAway} /> : null;
  return {
    list: !atLine ? (
      list
    ) : list && at ? (
      <div className="lf-suggest-place" style={at}>
        {list}
      </div>
    ) : null,
    props: {
      "aria-controls": token ? id : undefined,
      "aria-activedescendant": active ?? undefined,
      "aria-autocomplete": "list",
      autoComplete: "off",
      onSelect: (e) => setCaret(e.currentTarget.selectionStart),
      onFocus: () => setFocused(true),
      onBlur: () => setFocused(false),
    },
    onCaret: setCaret,
    takes: (e) => token !== null && (keys.current?.(e) ?? false),
  };
}
