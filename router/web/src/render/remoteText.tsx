import type { ReactNode } from "react";

// Remote strings (auth.md §9): rendered as text with `unicode-bidi: isolate`; bidi controls and zero-width
// characters are shown escaped. A zero-width joiner between two emoji stays (it builds the emoji, it hides nothing).

const HIDDEN = /[‪-‮⁦-⁩​-‏⁠-⁤﻿؜᠎]/u;
const HIDDEN_G = /[‪-‮⁦-⁩​-‏⁠-⁤﻿؜᠎]/gu;
const EMOJI_ZWJ = /(?<=\p{Extended_Pictographic}️?)‍(?=\p{Extended_Pictographic})/u;

export interface Segment {
  text: string;
  /** `U+XXXX` label of an escaped character. */
  escaped: boolean;
}

export function codePointLabel(ch: string): string {
  return `U+${ch.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}`;
}

export function splitRemote(s: string): Segment[] {
  if (!HIDDEN.test(s)) return [{ text: s, escaped: false }];
  const out: Segment[] = [];
  let last = 0;
  for (const m of s.matchAll(HIDDEN_G)) {
    const i = m.index;
    if (m[0] === "‍" && EMOJI_ZWJ.test(s.slice(Math.max(0, i - 3), i + 3))) continue;
    if (i > last) out.push({ text: s.slice(last, i), escaped: false });
    out.push({ text: codePointLabel(m[0]), escaped: true });
    last = i + m[0].length;
  }
  if (last < s.length) out.push({ text: s.slice(last), escaped: false });
  return out;
}

/** Plain-text form with hidden characters spelled out (for titles, aria labels, input values). */
export function escapeRemote(s: string): string {
  return splitRemote(s)
    .map((seg) => (seg.escaped ? `⟨${seg.text}⟩` : seg.text))
    .join("");
}

export function Escaped({ text }: { text: string }): ReactNode {
  return splitRemote(text).map((seg, i) =>
    seg.escaped ? (
      <span key={i} className="esc" title={`Hidden character ${seg.text}`}>
        {seg.text}
      </span>
    ) : (
      seg.text
    ),
  );
}

/** A remote string in an isolated bidi context. */
export function RemoteText({ text, className }: { text: string | null | undefined; className?: string }) {
  return (
    <bdi className={className ? `remote ${className}` : "remote"}>
      <Escaped text={text ?? ""} />
    </bdi>
  );
}

/** Like RemoteText, for a sentence of the page that holds a remote name: it reads left to right whatever the name is. */
export function RemoteSentence({ text, className }: { text: string; className?: string }) {
  return (
    <span dir="ltr" className={className ? `remote ${className}` : "remote"}>
      <Escaped text={text} />
    </span>
  );
}
