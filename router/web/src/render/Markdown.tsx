import { lexer, type Token, type Tokens } from "marked";
import { createContext, memo, useContext, useMemo, useRef, useState, type ReactElement, type ReactNode, type RefObject } from "react";
import { Check } from "lucide-react";
import { CodeBlock, codeScrolls } from "./CodeBlock.tsx";
import { safeLink } from "./links.ts";
import { mend } from "./live.ts";
import { Escaped } from "./remoteText.tsx";
import { scrolls } from "./scrolls.ts";
import "./markdown.css";

// Agent markdown → React nodes. Raw HTML is never parsed or injected: HTML tokens render as text, links pass the
// scheme allowlist, and no picture of another place is loaded (auth.md §9). No innerHTML anywhere.
//
// Each block of a text (a paragraph, a list, a piece of code) is drawn again only when its own words change: while a
// reply is written that is the last one.

const tableScrolls = scrolls("Table");

/**
 * Turns a link target that is no web link (a file the agent names, `docs/plan.md`) into an in-app route, or null. A
 * screen that can open files provides it (state/docLinks.ts); without one such a target stays text. Only `#/…` routes
 * are taken, so a resolver cannot widen the scheme allowlist.
 */
export const LinkResolver = createContext<((target: string) => string | null) | null>(null);

/**
 * Turns the target of a picture into the address of that file on the hub, or null. Only the hub's own addresses (`/v1/…`)
 * are taken: a picture of the web would tell its server who reads.
 */
export const PictureResolver = createContext<((target: string) => string | null) | null>(null);

const ENTITIES: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", nbsp: " ", "#39": "'" };

export function decodeEntities(s: string): string {
  if (!s.includes("&")) return s;
  return s.replace(/&(#x[0-9a-f]{1,6}|#[0-9]{1,7}|[a-z]+|#39);/gi, (whole, name: string) => {
    if (name[0] === "#") {
      const cp = name[1] === "x" || name[1] === "X" ? parseInt(name.slice(2), 16) : parseInt(name.slice(1), 10);
      return cp > 0 && cp <= 0x10ffff && !(cp >= 0xd800 && cp <= 0xdfff) ? String.fromCodePoint(cp) : whole;
    }
    return ENTITIES[name.toLowerCase()] ?? whole;
  });
}

function text(s: string): ReactNode {
  return <Escaped text={decodeEntities(s)} />;
}

function inline(tokens: Token[] | undefined, fallback = ""): ReactNode {
  if (!tokens || tokens.length === 0) return text(fallback);
  return tokens.map((t, i) => <InlineToken key={i} t={t} />);
}

/** A picture of the session's own files; its name where it cannot be shown. */
function WorkspacePicture({ src, alt }: { src: string; alt: string }) {
  const [failed, setFailed] = useState(false);
  if (failed) return <span className="md-image">[image: {text(alt)}]</span>;
  return <img className="md-picture" src={src} alt={decodeEntities(alt)} loading="lazy" decoding="async" onError={() => setFailed(true)} />;
}

function InlineToken({ t }: { t: Token }): ReactElement | null {
  const resolve = useContext(LinkResolver);
  const picture = useContext(PictureResolver);
  switch (t.type) {
    case "text": {
      const tt = t as Tokens.Text;
      return <>{tt.tokens && tt.tokens.length ? inline(tt.tokens) : text(tt.text)}</>;
    }
    case "escape":
      return <>{text((t as Tokens.Escape).text)}</>;
    case "strong":
      return <strong>{inline((t as Tokens.Strong).tokens)}</strong>;
    case "em":
      return <em>{inline((t as Tokens.Em).tokens)}</em>;
    case "del":
      return <del>{inline((t as Tokens.Del).tokens)}</del>;
    case "codespan":
      return (
        <code>
          <Escaped text={(t as Tokens.Codespan).text} />
        </code>
      );
    case "br":
      return <br />;
    case "link": {
      const l = t as Tokens.Link;
      const inApp = safeLink(l.href) ? null : (resolve?.(l.href) ?? null);
      const safe = inApp?.startsWith("#/") ? { href: inApp, external: false } : safeLink(l.href);
      const body = l.autolink ? text(l.text) : inline(l.tokens, l.text);
      if (!safe) return <span className="md-badlink">{body}</span>;
      return safe.external ? (
        <a href={safe.href} target="_blank" rel="noopener noreferrer">
          {body}
        </a>
      ) : (
        <a href={safe.href}>{body}</a>
      );
    }
    case "image": {
      const im = t as Tokens.Image;
      const src = safeLink(im.href) ? null : (picture?.(im.href) ?? null);
      if (src?.startsWith("/v1/")) return <WorkspacePicture key={src} src={src} alt={im.text || im.href} />;
      return <span className="md-image">[image: {text(im.text || im.href)}]</span>;
    }
    case "html":
      return <span className="md-html">{text((t as Tokens.HTML).text)}</span>;
    case "checkbox":
      return null; // its item has the box in the place of the bullet (Tick)
    default:
      return "raw" in t && typeof t.raw === "string" ? <>{text(t.raw)}</> : null;
  }
}

/** The box of a task, ticked or not. */
function Tick({ done }: { done: boolean }) {
  return (
    <span role="img" aria-label={done ? "Done:" : "To do:"} className="md-tick">
      {done ? <Check aria-hidden="true" strokeWidth={3.2} /> : null}
    </span>
  );
}

/** What a column of a table needs: its longest value, without the addresses of links. */
function columnSize(cells: ReadonlyArray<Tokens.TableCell | undefined>): "short" | "words" | "long" {
  const most = Math.max(...cells.map((c) => (c?.text ?? "").replace(/\]\([^)]*\)/g, "").length));
  return most <= 16 ? "short" : most <= 48 ? "words" : "long";
}

function Block({ t, live = false }: { t: Token; live?: boolean }): ReactElement | null {
  switch (t.type) {
    case "space":
    case "def":
      return null;
    case "paragraph":
      return <p>{inline((t as Tokens.Paragraph).tokens, (t as Tokens.Paragraph).text)}</p>;
    case "heading": {
      const h = t as Tokens.Heading;
      const Tag = (`h${Math.min(6, Math.max(3, h.depth + 2))}`) as "h3" | "h4" | "h5" | "h6";
      return <Tag>{inline(h.tokens, h.text)}</Tag>;
    }
    case "code": {
      const c = t as Tokens.Code;
      return <CodeBlock text={c.text} lang={c.lang} live={live} />;
    }
    case "blockquote":
      return <blockquote>{blocks((t as Tokens.Blockquote).tokens)}</blockquote>;
    case "list": {
      const l = t as Tokens.List;
      const items = l.items.map((it, i) => (
        <li key={i} data-task={it.task ? (it.checked ? "done" : "open") : undefined}>
          {it.task ? <Tick done={it.checked === true} /> : null}
          {blocks(it.tokens.filter((x) => x.type !== "checkbox"))}
        </li>
      ));
      return l.ordered ? <ol start={typeof l.start === "number" ? l.start : undefined}>{items}</ol> : <ul>{items}</ul>;
    }
    case "table": {
      const tb = t as Tokens.Table;
      const sizes = tb.header.map((h, i) => columnSize([h, ...tb.rows.map((row) => row[i])]));
      return (
        <div ref={tableScrolls} className="table-wrap">
          <table>
            <thead>
              <tr>
                {tb.header.map((c, i) => (
                  <th key={i} data-size={sizes[i]} style={c.align ? { textAlign: c.align } : undefined}>
                    {inline(c.tokens, c.text)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {tb.rows.map((row, r) => (
                <tr key={r}>
                  {row.map((c, i) => (
                    <td key={i} data-size={sizes[i]} style={c.align ? { textAlign: c.align } : undefined}>
                      {inline(c.tokens, c.text)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
    }
    case "hr":
      return <hr />;
    case "html":
      return <p className="md-html">{text((t as Tokens.HTML).text)}</p>;
    case "text": {
      const tt = t as Tokens.Text;
      return <p>{tt.tokens ? inline(tt.tokens) : text(tt.text)}</p>;
    }
    default:
      return "raw" in t && typeof t.raw === "string" ? <p>{text(t.raw)}</p> : null;
  }
}

function blocks(tokens: Token[]): ReactNode {
  return tokens.map((t, i) => <Block key={i} t={t} />);
}

/** A block at the top of a text: the same words are the same block. */
const TopBlock = memo(Block, (a, b) => a.live === b.live && (a.t === b.t || (a.t.type === b.t.type && a.t.raw === b.t.raw)));

/** Inputs above this size render as plain text (lexing huge outputs on a phone is slow). */
const MARKDOWN_MAX_CHARS = 200_000;

const lex = (source: string): Token[] => lexer(source, { gfm: true, breaks: false });

/** The blocks of a growing text that can change no more, and where the rest begins. */
interface Read {
  source: string;
  at: number;
  blocks: Token[];
}

/** Only the end of a growing text is read again: words that come can change its last blocks, not the ones before. */
function lexLive(whole: string, memory: RefObject<Read | null>): Token[] {
  const source = whole.replace(/\r\n?/g, "\n");
  const was = memory.current;
  const start = was && source.startsWith(was.source.slice(0, was.at)) ? was : { source, at: 0, blocks: [] };
  const rest = source.slice(start.at);
  const tokens = lex(rest);
  const done = tokens.slice(0, -2);
  const read = done.reduce((n, t) => n + t.raw.length, 0);
  const now: Read = rest.startsWith(done.map((t) => t.raw).join("")) ? { source, at: start.at + read, blocks: [...start.blocks, ...done] } : { source, at: start.at, blocks: start.blocks };
  memory.current = now;
  const end = source.slice(now.at);
  const closed = mend(end);
  return [...now.blocks, ...(closed === end && now.at > start.at ? tokens.slice(-2) : lex(closed))];
}

/** `live`: the text is still being written, so its end is closed where it stands open (live.ts). */
export const Markdown = memo(function Markdown({ source, live = false }: { source: string; live?: boolean }) {
  const memory = useRef<Read | null>(null);
  const tokens = useMemo(() => {
    if (source.length > MARKDOWN_MAX_CHARS) return null;
    try {
      return live ? lexLive(source, memory) : lex(source);
    } catch {
      return undefined;
    }
  }, [source, live]);
  if (tokens === undefined) return <p>{text(source)}</p>;
  if (tokens === null) {
    return (
      <pre ref={codeScrolls} className="md-code">
        <Escaped text={source} />
      </pre>
    );
  }
  return (
    <div className="md">
      {tokens.map((t, i) => (
        <TopBlock key={i} t={t} live={live && i === tokens.length - 1} />
      ))}
    </div>
  );
});
