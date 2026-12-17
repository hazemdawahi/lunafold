// XML escaping for response bodies.

// XML 1.0 Char: anything else (C0 controls, lone surrogates, U+FFFE/U+FFFF) cannot appear even escaped.
const NON_XML_CHARS = /[\u0000-\u0008\u000B\u000C\u000E-\u001F￾￿]|[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/g;

const ATTR_ESCAPES: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "\t": "&#9;", "\n": "&#10;", "\r": "&#13;" };
const TEXT_ESCAPES: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", "\r": "&#13;" };

export function escapeText(s: string): string {
  return s.replace(NON_XML_CHARS, "�").replace(/[&<>\r]/g, (c) => TEXT_ESCAPES[c]!);
}

export function escapeAttr(s: string): string {
  return s.replace(NON_XML_CHARS, "�").replace(/[&<>"\t\n\r]/g, (c) => ATTR_ESCAPES[c]!);
}
