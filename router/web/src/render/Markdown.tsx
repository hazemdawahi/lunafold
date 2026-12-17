import { lexer, type Token, type Tokens } from "marked";
import type { ComponentChildren, VNode } from "preact";
import { safeLink } from "./links.ts";
import { Escaped } from "./remoteText.tsx";

// Agent markdown → Preact nodes. Raw HTML is never parsed or injected: HTML tokens render as text, links pass the
// scheme allowlist, images are not loaded (auth.md §9). No innerHTML anywhere.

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

function text(s: string): ComponentChildren {
  return <Escaped text={decodeEntities(s)} />;
}

function inline(tokens: Token[] | undefined, fallback = ""): ComponentChildren {
  if (!tokens || tokens.length === 0) return text(fallback);
  return tokens.map((t, i) => <InlineToken key={i} t={t} />);
}

function InlineToken({ t }: { t: Token }): VNode | null {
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
      const safe = safeLink(l.href);
      const body = l.autolink ? text(l.text) : inline(l.tokens, l.text);
      if (!safe) return <span class="md-badlink">{body}</span>;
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
      return <span class="md-image">[image: {text(im.text || im.href)}]</span>;
    }
    case "html":
      return <span class="md-html">{text((t as Tokens.HTML).text)}</span>;
    case "checkbox":
      return <span aria-hidden="true">{(t as Tokens.Checkbox).checked ? "☑ " : "☐ "}</span>;
    default:
      return "raw" in t && typeof t.raw === "string" ? <>{text(t.raw)}</> : null;
  }
}

function Block({ t }: { t: Token }): VNode | null {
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
        <pre class="md-code" data-lang={c.lang ? c.lang.slice(0, 20) : undefined}>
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
        <div class="table-wrap">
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
      return <p class="md-html">{text((t as Tokens.HTML).text)}</p>;
    case "text": {
      const tt = t as Tokens.Text;
      return <p>{tt.tokens ? inline(tt.tokens) : text(tt.text)}</p>;
    }
    default:
      return "raw" in t && typeof t.raw === "string" ? <p>{text(t.raw)}</p> : null;
  }
}

function blocks(tokens: Token[]): ComponentChildren {
  return tokens.map((t, i) => <Block key={i} t={t} />);
}

/** Inputs above this size render as plain text (lexing huge outputs on a phone is slow). */
const MARKDOWN_MAX_CHARS = 200_000;

export function Markdown({ source }: { source: string }) {
  if (source.length > MARKDOWN_MAX_CHARS) {
    return (
      <pre class="md-code">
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
  return <div class="md">{blocks(tokens)}</div>;
}
