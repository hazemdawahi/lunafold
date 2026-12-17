// XML request bodies (webdav.md §3): size cap, no DTDs, strict namespace-aware parsing with saxes into a small tree,
// and a serializer that turns element content into self-contained inner XML for dead properties and lock owners.
import { SaxesParser } from "saxes";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { DavError } from "./errors.ts";
import { escapeAttr, escapeText } from "./escape.ts";

export const DAV_NS = "DAV:";
const XML_NS = "http://www.w3.org/XML/1998/namespace";
const XMLNS_NS = "http://www.w3.org/2000/xmlns/";
const MAX_DEPTH = DEFAULTS.webdavXmlDepthMax;

export interface XmlAttribute {
  name: string;
  prefix: string;
  local: string;
  uri: string;
  value: string;
}
export interface XmlElement {
  kind: "element";
  uri: string;
  local: string;
  prefix: string;
  /** Namespace bindings declared on this element (prefix → URI; "" = default namespace). */
  declared: Record<string, string>;
  attributes: XmlAttribute[];
  children: XmlNode[];
}
export interface XmlText {
  kind: "text";
  text: string;
}
export type XmlNode = XmlElement | XmlText;

const malformed = (why: string) => new DavError(400, `The XML request body is not acceptable: ${why}.`);

/** Reads a request body up to `maxBytes` (`413` above it). */
export async function readBody(request: Request, maxBytes: number): Promise<Uint8Array> {
  const declared = request.headers.get("Content-Length");
  if (declared !== null && Number(declared) > maxBytes) throw tooLarge(maxBytes);
  if (request.body === null) return new Uint8Array(0);
  const reader = request.body.getReader();
  const parts: Uint8Array[] = [];
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    if (size > maxBytes) {
      await reader.cancel().catch(() => undefined);
      throw tooLarge(maxBytes);
    }
    parts.push(value);
  }
  const out = new Uint8Array(size);
  let offset = 0;
  for (const part of parts) {
    out.set(part, offset);
    offset += part.byteLength;
  }
  return out;
}

const tooLarge = (max: number) => new DavError(413, `XML request bodies are limited to ${max} bytes.`);

/** Parses a whole XML document; `400` for anything malformed, a DTD, an unknown encoding or too deep nesting. */
export function parseXml(bytes: Uint8Array): XmlElement {
  let text: string;
  try {
    text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(bytes);
  } catch {
    throw malformed("not UTF-8");
  }
  const parser = new SaxesParser({ xmlns: true, position: false });
  const root: XmlElement = { kind: "element", uri: "", local: "#document", prefix: "", declared: {}, attributes: [], children: [] };
  const stack: XmlElement[] = [root];
  const append = (node: XmlNode) => {
    const parent = stack[stack.length - 1]!;
    const last = parent.children[parent.children.length - 1];
    if (node.kind === "text" && last?.kind === "text") last.text += node.text;
    else parent.children.push(node);
  };
  parser.on("error", (err) => {
    throw malformed(err.message);
  });
  parser.on("doctype", () => {
    throw malformed("DOCTYPE and ENTITY declarations are not allowed");
  });
  parser.on("xmldecl", (decl) => {
    const enc = decl.encoding?.toLowerCase();
    if (enc !== undefined && enc !== "utf-8" && enc !== "utf8" && enc !== "us-ascii") throw malformed(`encoding ${decl.encoding}`);
  });
  parser.on("opentag", (tag) => {
    if (stack.length > MAX_DEPTH) throw malformed("nested too deeply");
    const attributes: XmlAttribute[] = [];
    for (const a of Object.values(tag.attributes)) {
      if (a.uri === XMLNS_NS) continue;
      attributes.push({ name: a.name, prefix: a.prefix, local: a.local, uri: a.uri, value: a.value });
    }
    const el: XmlElement = { kind: "element", uri: tag.uri, local: tag.local, prefix: tag.prefix, declared: { ...tag.ns }, attributes, children: [] };
    append(el);
    stack.push(el);
  });
  parser.on("closetag", () => {
    stack.pop();
  });
  parser.on("text", (t) => {
    if (stack.length > 1) append({ kind: "text", text: t });
  });
  parser.on("cdata", (t) => {
    if (stack.length > 1) append({ kind: "text", text: t });
  });
  try {
    parser.write(text).close();
  } catch (err) {
    if (err instanceof DavError) throw err;
    throw malformed(err instanceof Error ? err.message : "parse error");
  }
  const top = root.children.find((c): c is XmlElement => c.kind === "element");
  if (!top) throw malformed("no root element");
  return top;
}

export const is = (el: XmlElement, uri: string, local: string) => el.uri === uri && el.local === local;

export const childElements = (el: XmlElement): XmlElement[] => el.children.filter((c): c is XmlElement => c.kind === "element");

export function textContent(el: XmlElement): string {
  return el.children.map((c) => (c.kind === "text" ? c.text : textContent(c))).join("");
}

// -- output ---------------------------------------------------------------------------------------------------

/**
 * Serializes element content as inner XML that stands on its own: every element declares the namespace bindings it
 * uses that are not already declared inside the value, so it keeps its meaning wherever it is embedded (the
 * embedding element must not declare a default namespace).
 */
export function serializeInner(children: readonly XmlNode[]): string {
  const out: string[] = [];
  const scope = new Map<string, string>([["", ""], ["xml", XML_NS]]);
  for (const child of children) writeNode(child, scope, out);
  return out.join("");
}

function writeNode(node: XmlNode, scope: Map<string, string>, out: string[]): void {
  if (node.kind === "text") {
    out.push(escapeText(node.text));
    return;
  }
  const inner = new Map(scope);
  const declarations: [string, string][] = [];
  const need = (prefix: string, uri: string) => {
    if (prefix === "xml" || prefix === "xmlns" || inner.get(prefix) === uri) return;
    inner.set(prefix, uri);
    declarations.push([prefix, uri]);
  };
  for (const [prefix, uri] of Object.entries(node.declared)) need(prefix, uri);
  need(node.prefix, node.uri);
  for (const a of node.attributes) if (a.prefix !== "") need(a.prefix, a.uri);
  const qname = node.prefix === "" ? node.local : `${node.prefix}:${node.local}`;
  out.push("<", qname);
  for (const [prefix, uri] of declarations) out.push(prefix === "" ? ` xmlns="${escapeAttr(uri)}"` : ` xmlns:${prefix}="${escapeAttr(uri)}"`);
  for (const a of node.attributes) out.push(` ${a.name}="${escapeAttr(a.value)}"`);
  if (node.children.length === 0) {
    out.push("/>");
    return;
  }
  out.push(">");
  for (const child of node.children) writeNode(child, inner, out);
  out.push("</", qname, ">");
}
