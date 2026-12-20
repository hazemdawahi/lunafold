import { lexer, type Token, type Tokens } from "marked";
import { createContext, useContext, type ReactElement, type ReactNode } from "react";
import { safeLink } from "./links.ts";
import { Escaped } from "./remoteText.tsx";

// Agent markdown → React nodes. Raw HTML is never parsed or injected: HTML tokens render as text, links pass the
// scheme allowlist, images are not loaded (auth.md §9). No innerHTML anywhere.

/**
 * Turns a link target that is no web link (a file the agent names, `docs/plan.md`) into an in-app route, or null. A
 * screen that can open files provides it (state/docLinks.ts); without one such a target stays text. Only `#/…` routes
 * are taken, so a resolver cannot widen the scheme allowlist.
 */
export const LinkResolver = createContext<((target: string) => string | null) | null>(null);

const ENTITIES: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", nbsp: " ", "#39": "'" };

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

function InlineToken({ t }: { t: Token }): ReactElement | null {
  const resolve = useContext(LinkResolver);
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
      return <span className="md-image">[image: {text(im.text || im.href)}]</span>;
    }
    case "html":
      return <span className="md-html">{text((t as Tokens.HTML).text)}</span>;
    case "checkbox":
      return <span aria-hidden="true">{(t as Tokens.Checkbox).checked ? "☑ " : "☐ "}</span>;
    default:
      return "raw" in t && typeof t.raw === "string" ? <>{text(t.raw)}</> : null;
  }
}

function Block({ t }: { t: Token }): ReactElement | null {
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
      return (
        <pre className="md-code" data-lang={c.lang ? c.lang.slice(0, 20) : undefined}>
          <code>
            <Escaped text={c.text} />
          </code>
        </pre>
      );
    }
    case "blockquote":
      return <blockquote>{blocks((t as Tokens.Blockquote).tokens)}</blockquote>;
    case "list": {
      const l = t as Tokens.List;
      const items = l.items.map((it, i) => (
        <li key={i}>
          {it.task ? <span aria-hidden="true">{it.checked ? "☑ " : "☐ "}</span> : null}
          {blocks(it.tokens.filter((x) => x.type !== "checkbox"))}
        </li>
      ));
      return l.ordered ? <ol start={typeof l.start === "number" ? l.start : undefined}>{items}</ol> : <ul>{items}</ul>;
    }
    case "table": {
      const tb = t as Tokens.Table;
      return (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                {tb.header.map((c, i) => (
                  <th key={i} style={c.align ? { textAlign: c.align } : undefined}>
                    {inline(c.tokens, c.text)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {tb.rows.map((row, r) => (
                <tr key={r}>
                  {row.map((c, i) => (
                    <td key={i} style={c.align ? { textAlign: c.align } : undefined}>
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

/** Inputs above this size render as plain text (lexing huge outputs on a phone is slow). */
const MARKDOWN_MAX_CHARS = 200_000;

export function Markdown({ source }: { source: string }) {
  if (source.length > MARKDOWN_MAX_CHARS) {
    return (
      <pre className="md-code">
        <Escaped text={source} />
      </pre>
    );
  }
  let tokens: Token[];
  try {
    tokens = lexer(source, { gfm: true, breaks: false });
  } catch {
    return <p>{text(source)}</p>;
  }
  return <div className="md">{blocks(tokens)}</div>;
}
