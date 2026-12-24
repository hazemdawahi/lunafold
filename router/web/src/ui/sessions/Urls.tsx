import { Fragment } from "react";
import { URL_IN_TEXT, urlParts } from "../../render/links.ts";
import { Escaped } from "../../render/remoteText.tsx";

/** What the agent asks, with its addresses as text whose host stands out, and never as links (contracts/auth.md §9). */
export function MessageWithUrls({ text }: { text: string }) {
  const parts: Array<string | { url: string }> = [];
  let last = 0;
  for (const m of text.matchAll(URL_IN_TEXT)) {
    if (m.index > last) parts.push(text.slice(last, m.index));
    parts.push({ url: m[0] });
    last = m.index + m[0].length;
  }
  if (last < text.length) parts.push(text.slice(last));
  return (
    <bdi className="remote" style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
      {parts.map((p, i) => {
        if (typeof p === "string") return <Escaped key={i} text={p} />;
        const u = urlParts(p.url);
        if (!u) return <Escaped key={i} text={p.url} />;
        return (
          <span key={i} className="mono">
            <Escaped text={u.before} />
            <span className="host">
              <Escaped text={u.host} />
            </span>
            <BreaksAfterSlashes text={u.after} />
          </span>
        );
      })}
    </bdi>
  );
}

/** A URL's path, with a place to break the line after each "/": a narrow card breaks it there, not inside a word. */
function BreaksAfterSlashes({ text }: { text: string }) {
  return text.split(/(?<=\/)/).map((part, i) => (
    <Fragment key={i}>
      {i > 0 ? <wbr /> : null}
      <Escaped text={part} />
    </Fragment>
  ));
}
