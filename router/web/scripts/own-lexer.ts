// Of the library that reads Markdown (marked) the page uses `lexer` alone, and draws what it reads with React
// (src/render/Markdown.tsx). At its end the library makes an instance that writes HTML, for which a bundler keeps all of
// it. The page's build leaves out that end, and so everything that only the instance needs.
import type { Plugin } from "vite";

/** `code` (marked/lib/marked.esm.js) without its own instance, and with one export: `lexer`. */
export function lexerAlone(code: string): string {
  const names = /export\{([^}]*)\}/.exec(code)?.[1]?.split(",").map((x) => x.split(" as ")) ?? [];
  const local = (name: string) => names.find((x) => x[1] === name)?.[0] ?? "?";
  const end = code.indexOf(`=new ${local("Marked")};`);
  const at = code.lastIndexOf("var ", end);
  if (end < 0 || at < 0 || !code.includes(`=${local("Lexer")}.lex;`, end)) throw new Error("marked has a new form: scripts/own-lexer.ts does not know its end any more");
  return `${code.slice(0, at)}export const lexer=${local("Lexer")}.lex;`;
}

export const onlyOwnLexer: Plugin = {
  name: "only-own-lexer",
  apply: "build",
  enforce: "pre",
  transform: (code, id) => (id.endsWith("/marked/lib/marked.esm.js") ? { code: lexerAlone(code), map: null } : null),
};
