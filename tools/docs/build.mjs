#!/usr/bin/env node
// Builds the website's docs from the guide in docs/guide/. Plain Node and one pinned dependency (marked).
//
//   node tools/docs/build.mjs           writes site/docs/, site/docs.md, site/llms.txt and site/llms-full.txt
//   node tools/docs/build.mjs --check   writes nothing and exits 1 when a generated file is stale, a link does not
//                                       resolve, a page has no Markdown copy, or a page breaks a writing rule
//
// The writing rules the script knows (AGENTS.md has all of them): a short status line right under the title, in one
// of two forms; "(beta)" at the end of a planned page's title; a first sentence about the reader, not about the
// page; at most MAX_SENTENCE_WORDS words a sentence, MAX_CELL_WORDS a table cell, MAX_PAGE_LINES lines a page and
// MAX_CODE_CHARS characters a code line; a language on every code block, and "# beta" on the first line of a code
// block in a planned part; "## Next" with one or two links at the end; no em dash, no banned word, no emoji.
// A build with a problem still writes the files, so that the pages can be looked at, and exits 1 as the check does.
//
// Every docs/guide/<name>.md becomes site/docs/<name>.html, which the host serves at /docs/<name> (site/vercel.json
// sets cleanUrls; a plain file server knows only /docs/<name>.html), with the same page as Markdown beside it at
// /docs/<name>.md. docs/guide/README.md is the map: it becomes /docs and /docs.md, and the order of the pages in its
// tables and lists is their order on the site.
// The sources to edit are in this folder: template.html (the page shell), docs.css, docs.js and llms-head.md (the
// top of llms.txt). Never edit a generated file.

import { mkdirSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, posix, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const TOOLS = 'tools/docs';
const GUIDE = 'docs/guide';
const SITE = 'https://lunafold-snowy.vercel.app';
const REPO = 'https://github.com/hazemdawahi/lunafold';
const BRANCH = 'main';
// The place of a page that the map does not list: the reading order of the map.
const ORDER = ['how-it-works', 'early-version', 'setup', 'machines', 'computers', 'handoff', 'access', 'modes',
  'projects', 'manage-servers', 'what-syncs', 'hosting', 'security', 'reliability', 'troubleshooting', 'remove', 'faq',
  'cli', 'file-apps', 'for-coding-agents', 'development'];
const IMAGE = /\.(png|jpe?g|gif|svg|webp|avif)$/i;
const OTHER_SITE = /^(?:[a-z][a-z0-9+.-]*:|\/\/)/i;
const EM_DASH = new RegExp(`${String.fromCharCode(0x2014)}|&mdash;|&#8212;|&#x2014;`, 'i'); // the character is not typed here
// The words the docs never use, put together here so that this file does not hold them either. The provider that
// the early version's setup still offers is never named: the plan takes it out of setup and the docs.
const BANNED = new RegExp([['self', 'hosted'].join('[- ]?'), ['GPU', 'servers?'].join('[- ]'), ['experi', 'mental'].join(''),
  `\\b${['F', 'ly'].join('')}\\b`].join('|'), 'i');
const EMOJI = new RegExp(`\\p{Emoji_Presentation}|${String.fromCharCode(0xfe0f)}`, 'u'); // the sign that turns a character into an emoji
const MAX_PAGE_LINES = 120;
const MAX_CODE_CHARS = 80; // a code block shows about 84 characters on a wide screen; a longer line is cut
// Lengths a reader of English as a second language takes in at once. A piece of inline code counts as one word.
const MAX_STATUS_WORDS = 25; // after "Status."
const MAX_SENTENCE_WORDS = 30;
const MAX_CELL_WORDS = 25;
// The two forms of a status line, as the check suggests them.
const STATUS_FORMS = '"> **Status.** Works today in the early version. The beta adds <a few words>." or ' +
  '"> **Status.** Planned for the beta, early 2027. Today: <the way today>."';
const STATUS_START = /^(?:works today|planned for the beta)\b/i;
// A heading of a planned part of a page: "In the beta", or a heading that ends with "(beta)".
const BETA_HEADING = /^in the beta\b|\(beta\)$/i;

const args = process.argv.slice(2);
const check = args.includes('--check');
if (args.some((arg) => arg !== '--check')) {
  console.error('usage: node tools/docs/build.mjs [--check]');
  process.exit(2);
}

let Marked;
try {
  ({ Marked } = await import('marked'));
} catch {
  console.error(`${TOOLS}: marked is not installed. Run: npm ci --prefix ${TOOLS}`);
  process.exit(2);
}

const problems = new Set(); // --check fails on these
const notes = new Set(); // worth knowing, never a failure
const problem = (where, what) => problems.add(`${where}: ${what}`);
const note = (where, what) => notes.add(`${where}: ${what}`);

const read = (path) => readFileSync(join(ROOT, path), 'utf8').replace(/\r\n/g, '\n');
const kind = (path) => {
  try {
    const stat = statSync(join(ROOT, path));
    return stat.isFile() ? 'file' : stat.isDirectory() ? 'dir' : '';
  } catch {
    return '';
  }
};
const esc = (text) => text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const splitHash = (url) => (url.includes('#') ? [url.slice(0, url.indexOf('#')), url.slice(url.indexOf('#') + 1)] : [url, '']);
const decode = (text) => {
  try {
    return decodeURIComponent(text);
  } catch {
    return text;
  }
};

// ---------------------------------------------------------------------------------------------- Markdown

const lexer = new Marked({ gfm: true });

// Every token of a parsed Markdown text, in the order of the text.
function* walk(tokens) {
  for (const token of tokens ?? []) {
    yield token;
    yield* walk(token.tokens);
    yield* walk(token.items);
    if (token.type === 'table') yield* walk([...token.header, ...token.rows.flat()]);
  }
}

// The words of some tokens, without their Markdown. With oneWord, the words of a piece of inline code are joined, so
// that it counts as one word and a full stop inside it ends no sentence.
const JOIN = String.fromCharCode(0x2060); // a word joiner: not a space
function plain(tokens, oneWord = false) {
  let text = '';
  for (const token of tokens ?? []) {
    if (token.type === 'html') continue;
    if (token.type === 'br') text += ' ';
    else if (oneWord && token.type === 'codespan') text += token.text.replace(/\s+/g, JOIN);
    else if (token.tokens) text += plain(token.tokens, oneWord);
    else if (token.items) text += plain(token.items, oneWord);
    else text += token.text ?? '';
    if (['paragraph', 'heading', 'list_item'].includes(token.type)) text += ' ';
  }
  return text;
}
const ENTITIES = { '&amp;': '&', '&lt;': '<', '&gt;': '>', '&quot;': '"', '&#39;': "'" };
const tidy = (text) => text.replace(/&(?:amp|lt|gt|quot|#39);/g, (entity) => ENTITIES[entity]).replace(/\s+/g, ' ').trim();
const words = (tokens) => tidy(plain(tokens));
// The same words, ready to count: each piece of inline code is one word.
const countable = (tokens) => tidy(plain(tokens, true));
const wordCount = (text) => (text ? text.split(' ').length : 0);
const shown = (text, count = 8) => `"${text.replaceAll(JOIN, ' ').split(' ').slice(0, count).join(' ')} ..."`;
const SENTENCE_END = /(?<=[.?!]["')]?)\s+(?=["'`(]?[A-Z0-9])/;

// Heading ids as GitHub makes them, so that a link to a heading works there and here.
function slugger() {
  const seen = new Map();
  return (text) => {
    const base = text.toLowerCase().replace(/[^\p{L}\p{M}\p{N}\p{Pc}\- ]/gu, '').replace(/ /g, '-');
    const count = seen.get(base) ?? 0;
    seen.set(base, count + 1);
    return count ? `${base}-${count}` : base;
  };
}
const headingIdsOf = new Map();
function headingIds(path, text) {
  if (!headingIdsOf.has(path)) {
    const slug = slugger();
    const headings = [...walk(lexer.lexer(text))].filter((token) => token.type === 'heading');
    headingIdsOf.set(path, new Set(headings.map((token) => slug(words(token.tokens)))));
  }
  return headingIdsOf.get(path);
}

// The first sentence of a text. A page's first sentence says what the reader gets: the site uses it as the page's
// description and as its line in llms.txt.
const sentence = (text) => /^.*?[.?!](?=\s+["'`(]?[A-Z]|$)/.exec(text)?.[0] ?? text;

// ---------------------------------------------------------------------------------------------- The pages

// Reads what the site needs to know about a page: its title, whether it has a status line, what it answers.
function describe(page) {
  page.tokens = lexer.lexer(page.source);
  const blocks = page.tokens.filter((token) => token.type !== 'space');
  const at = blocks.findIndex((token) => token.type === 'heading' && token.depth === 1);
  page.title = at < 0 ? page.slug : words(blocks[at].tokens);
  const rest = blocks.slice(at + 1);
  const status = ['blockquote', 'paragraph'].includes(rest[0]?.type) && /^status\b/i.test(words([rest[0]]));
  const first = rest.slice(status ? 1 : 0).find((token) => token.type === 'paragraph');
  page.summary = first ? sentence(words([first])) : '';
  // What the status line says after "Status.", and how many words that is.
  page.status = status ? words([rest[0]]).replace(/^status\b\.?\s*/i, '') : '';
  page.statusWords = status ? wordCount(countable([rest[0]])) - 1 : 0;
  page.planned = /^planned for the beta\b/i.test(page.status);
  if (!page.made) {
    if (at < 0) note(page.src, 'no "# Title" line: the file name stands in for the title');
    if (!status) problem(page.src, `no status line right under the title: write ${STATUS_FORMS}`);
  }
  page.url = page.isMap ? '/docs' : `/docs/${page.slug}`;
  page.md = `${page.url}.md`;
  page.file = `docs/${page.slug}`;
  return page;
}

function loadPages() {
  const pages = [];
  for (const name of readdirSync(join(ROOT, GUIDE)).sort()) {
    if (!name.endsWith('.md')) continue;
    const src = `${GUIDE}/${name}`;
    const isMap = name === 'README.md';
    const slug = isMap ? 'index' : name.slice(0, -3);
    if (!isMap && (slug === 'index' || !/^[a-z0-9][a-z0-9-]*$/.test(slug))) {
      problem(src, 'a page is named with lowercase letters, digits and hyphens, and not "index": rename the file');
      continue;
    }
    pages.push(describe({ src, isMap, slug, source: read(src) }));
  }
  return pages;
}

// The map decides the order: a page comes where a table or a list of the map first links it, under that part's
// heading. Without a map, a plain list of the pages stands in for it.
function arrange(pages) {
  const rank = (page) => (ORDER.includes(page.slug) ? ORDER.indexOf(page.slug) : ORDER.length);
  const rest = pages.filter((page) => !page.isMap).sort((a, b) => rank(a) - rank(b) || (a.slug < b.slug ? -1 : 1));
  let map = pages.find((page) => page.isMap);
  if (!map) {
    note(`${GUIDE}/README.md`, 'the map is missing: /docs is a plain list of the pages');
    const lines = rest.map((page) => `- [${page.title}](${page.slug}.md)${page.summary ? `: ${page.summary}` : ''}`);
    const source = `# Lunafold docs\n\nEvery page of the Lunafold docs.\n\n${lines.join('\n')}\n`;
    map = describe({ src: `${GUIDE}/README.md`, made: true, isMap: true, slug: 'index', source });
  }
  const bySlug = new Map(rest.map((page) => [page.slug, page]));
  const groups = [];
  const placed = new Set();
  let heading = '';
  for (const token of map.tokens) {
    if (token.type === 'heading' && token.depth === 2) heading = words(token.tokens);
    if ((token.type !== 'table' && token.type !== 'list') || /^next$/i.test(heading)) continue;
    for (const link of walk([token])) {
      const page = link.type === 'link' && bySlug.get(/^(?:\.\/)?([^/#]+)\.md(?:#.*)?$/.exec(link.href)?.[1]);
      if (!page || placed.has(page)) continue;
      placed.add(page);
      let group = groups.find((g) => g.name === heading);
      if (!group) groups.push((group = { name: heading, pages: [] }));
      group.pages.push(page);
    }
  }
  const left = rest.filter((page) => !placed.has(page));
  for (const page of left) note(page.src, `no table or list of the map (${GUIDE}/README.md) links this page: it comes last`);
  if (left.length) groups.push({ name: 'More', pages: left });
  return { map, groups, sequence: [map, ...groups.flatMap((group) => group.pages)] };
}

// ---------------------------------------------------------------------------------------------- Links

const assets = new Map(); // docs/img/<name> under site/, and the picture in the repository that goes there
const address = (slug, format) =>
  format === 'html' ? (slug === 'index' ? '/docs' : `/docs/${slug}`) : `${SITE}${slug === 'index' ? '/docs' : `/docs/${slug}`}.md`;

// Where a link of a guide page leads on the site (format "html") or in the Markdown copies (format "md"). A link to
// another guide page becomes that page's address, a link to another file of the repository becomes its address on
// GitHub, and a picture is copied to the site.
function linkFor(href, page, format) {
  if (OTHER_SITE.test(href) || href.startsWith('#')) return href;
  if (href.startsWith('/')) return format === 'html' ? href : SITE + href;
  const [path, hash] = splitHash(href);
  const tail = hash ? `#${hash}` : '';
  const target = posix.normalize(posix.join(GUIDE, path)).replace(/\/+$/, '');
  if (target.startsWith('..')) {
    problem(page.src, `the link ${href} leaves the repository`);
    return REPO;
  }
  if (target === GUIDE) return address('index', format) + tail;
  if (posix.dirname(target) === GUIDE && target.endsWith('.md')) {
    const name = posix.basename(target, '.md');
    return address(name === 'README' ? 'index' : name, format) + tail;
  }
  if (IMAGE.test(target) && kind(target) === 'file') {
    const to = `docs/img/${posix.basename(target)}`;
    if (assets.has(to) && assets.get(to) !== target) problem(page.src, `two pictures are named ${posix.basename(target)}: rename one`);
    assets.set(to, target);
    return (format === 'html' ? '' : SITE) + `/${to}`;
  }
  return `${REPO}/${kind(target) === 'dir' ? 'tree' : 'blob'}/${BRANCH}/${target}${tail}`;
}

// Rewrites the targets of the links of a Markdown text ([text](target), ![alt](target) and [name]: target), and
// leaves code alone.
function rewriteLinks(source, rewrite) {
  let fence = '';
  return source.split('\n').map((line) => {
    const mark = /^\s*(`{3,}|~{3,})/.exec(line)?.[1];
    if (fence) {
      if (mark && mark[0] === fence[0] && mark.length >= fence.length && line.trim() === mark) fence = '';
      return line;
    }
    if (mark) {
      fence = mark;
      return line;
    }
    const definition = /^( {0,3}\[[^\]]+\]:\s*)(\S+)(.*)$/.exec(line);
    if (definition) return definition[1] + rewrite(definition[2]) + definition[3];
    return line.split(/(`+[^`]*`+)/).map((part, i) => (i % 2 ? part : part.replace(/(\]\()([^)\s]+)/g, (all, open, target) => open + rewrite(target)))).join('');
  }).join('\n');
}

// ---------------------------------------------------------------------------------------------- One page

function fill(template, values) {
  return template.replace(/\{\{([a-z_]+)\}\}/g, (all, name) => {
    if (!(name in values)) throw new Error(`${TOOLS}/template.html: nothing to put in {{${name}}}`);
    return values[name];
  });
}

function pageList(map, groups, current) {
  const item = (page) => `            <li><a href="${page.url}"${page === current ? ' aria-current="page"' : ''}>${esc(page.title)}</a></li>`;
  const list = (pages) => ['          <ul>', ...pages.map(item), '          </ul>'];
  if (groups.length < 2) return list([map, ...groups.flatMap((group) => group.pages)]).join('\n');
  const label = (group) => `          <p class="docs-label">${esc(group.name || 'Docs')}</p>`;
  return [...list([map]), ...groups.flatMap((group) => [label(group), ...list(group.pages)])].join('\n');
}

function renderPage(page, { map, groups, sequence, template }) {
  const slug = slugger();
  const headings = [];
  const marked = new Marked({
    gfm: true,
    renderer: {
      heading({ tokens, depth }) {
        const text = words(tokens);
        const id = slug(text);
        const inner = this.parser.parseInline(tokens);
        if (depth === 1) return `<h1 id="${id}">${inner}</h1>\n`;
        headings.push({ depth, id, text });
        return `<h${depth} id="${id}">${inner} <a class="docs-anchor" href="#${id}" aria-label="Link to this heading">#</a></h${depth}>\n`;
      },
      link({ href, title, tokens }) {
        const to = encodeURI(linkFor(href, page, 'html')).replace(/%25/g, '%');
        return `<a href="${esc(to)}"${title ? ` title="${esc(title)}"` : ''}>${this.parser.parseInline(tokens)}</a>`;
      },
      image({ href, text }) {
        const to = OTHER_SITE.test(href) ? href : linkFor(href, page, 'html');
        if (to.startsWith('/docs/img/')) return `<img src="${esc(to)}" alt="${esc(text)}" loading="lazy">`;
        problem(page.src, `the picture ${href} is not a picture file of this repository, so the site shows a link in its place`);
        return `<a href="${esc(to)}">${esc(text || href)}</a>`;
      },
      code({ text, lang }) {
        const name = (lang ?? '').trim().split(/\s+/)[0];
        const bar = `<div class="docs-code-bar"><span>${esc(name)}</span><button class="docs-copy" type="button">copy</button></div>`;
        // tabindex: a block that scrolls sideways can then be scrolled with the keyboard in every browser.
        const code = `<pre tabindex="0"><code${name ? ` class="language-${esc(name)}"` : ''}>${esc(text)}\n</code></pre>`;
        const block = `<div class="docs-code">\n${bar}\n${code}\n</div>\n`;
        // A diagram is not drawn, which would take a library. The page's words carry the meaning.
        return name === 'mermaid' ? `<details class="docs-diagram">\n<summary>Diagram source (Mermaid)</summary>\n${block}</details>\n` : block;
      },
      // A short piece of code stays on one line. A long one may wrap.
      codespan({ text }) {
        return `<code${text.length > 28 ? ' class="docs-wrap"' : ''}>${esc(text)}</code>`;
      },
      // Each cell carries its column's name, so that a narrow screen can show a row as a box instead of a row.
      // After the first column a long piece of code may wrap (docs.css): it then breaks after a slash or an
      // underscore, and not inside a word. A short one stays on one line, so a flag never breaks at its hyphen.
      table({ header, rows }) {
        const soft = (html) => html.replace(/(<code[^>]*>)([^<]*)(<\/code>)/g,
          (all, open, inner, close) => open + inner.replace(/([/_])(?=[^/_])/g, '$1<wbr>') + close);
        const cell = (tag, { tokens, align }, label) => {
          const inner = this.parser.parseInline(tokens);
          return `<${tag}${align ? ` align="${align}"` : ''}${label ? ` data-label="${esc(label)}"` : ''}>${label ? soft(inner) : inner}</${tag}>`;
        };
        const labels = header.map((column) => words(column.tokens));
        const head = `<tr>${header.map((column) => cell('th', column)).join('')}</tr>`;
        const body = rows.map((row) => `<tr>${row.map((c, i) => cell('td', c, i ? labels[i] : '')).join('')}</tr>`);
        return `<div class="docs-table">\n<table>\n<thead>\n${head}\n</thead>\n<tbody>\n${body.join('\n')}\n</tbody>\n</table>\n</div>\n`;
      },
    },
  });
  const content = marked.parser(page.tokens).trimEnd();
  const at = sequence.indexOf(page);
  const pager = [['prev', 'previous', sequence[at - 1]], ['next', 'next', sequence[at + 1]]]
    .filter(([, , other]) => other)
    .map(([rel, label, other]) => `          <a href="${other.url}" rel="${rel}"><span class="docs-label">${label}</span> ${esc(other.title)}</a>`);
  const toc = headings.filter((heading) => heading.depth === 2);
  return fill(template, {
    source: page.made ? `the pages of ${GUIDE}` : page.src,
    head_title: esc(page.isMap ? page.title : `${page.title} | Lunafold docs`),
    title: esc(page.title),
    description: esc(page.summary || `${page.title}: a page of the Lunafold docs.`),
    site: SITE,
    url: page.url,
    markdown_url: page.md,
    pages: pageList(map, groups, page),
    content,
    pager: pager.join('\n'),
    toc: toc.map((heading) => `          <li><a href="#${heading.id}">${esc(heading.text)}</a></li>`).join('\n'),
    toc_hidden: toc.length < 2 ? ' hidden' : '',
  });
}

const markdownCopy = (page) => `${rewriteLinks(page.source, (href) => linkFor(href, page, 'md')).trimEnd()}\n`;

// ---------------------------------------------------------------------------------------------- llms.txt

function llmsTxt({ map, groups }) {
  const line = (page) => `- [${page.title.replace(/[[\]]/g, '\\$&')}](${SITE}${page.md})${page.summary ? `: ${page.summary}` : ''}`;
  const sections = groups.length < 2
    ? [['Docs', [map, ...groups.flatMap((group) => group.pages)]]]
    : [['Docs', [map]], ...groups.map((group) => [group.name || 'More docs', group.pages])];
  const lists = sections.map(([name, pages]) => `## ${name}\n\n${pages.map(line).join('\n')}\n`);
  const full = `## All pages in one file\n\n- [llms-full.txt](${SITE}/llms-full.txt): every page above in one file, each under its title and its address\n`;
  return [read(`${TOOLS}/llms-head.md`).trim() + '\n', ...lists, full].join('\n');
}

function llmsFull({ sequence }, copies) {
  const intro = `Every page of the Lunafold docs follows, one after another. Each page starts with its title and its address. The list of the pages, one line each, is ${SITE}/llms.txt\n`;
  // The page for coding agents comes first: llms.txt says to start with it, and a reader that cuts a long file
  // off still gets it.
  const first = sequence.filter((page) => page.slug === 'for-coding-agents');
  const pages = [...first, ...sequence.filter((page) => !first.includes(page))].map((page) => {
    const body = copies.get(page).replace(/^\s*# .*\n+/, '');
    return `# ${page.title}\n\nAddress: ${SITE}${page.md}\n\n${body}`;
  });
  return `${read(`${TOOLS}/llms-head.md`).trim()}\n\n${intro}\n---\n\n${pages.join('\n---\n\n')}`;
}

// ---------------------------------------------------------------------------------------------- Checks

// Checks the files of a build: every link resolves, every page has its Markdown copy, nothing is fetched from
// another site, and no page holds an em dash.
function verify(out, { map, sequence, template }) {
  const owned = (rel) => rel === 'docs.md' || rel.startsWith('docs/') || rel.startsWith('llms');
  // The file the host serves for a path of the site. With clean URLs, /docs/setup is docs/setup.html.
  const served = (path) => {
    const rel = decode(path).replace(/^\/+|\/+$/g, '');
    const candidates = rel ? [rel, `${rel}.html`, `${rel}/index.html`] : ['index.html'];
    return candidates.find((c) => out.has(c) || (!owned(c) && kind(`site/${c}`) === 'file'));
  };
  const idsOf = new Map();
  const ids = (rel) => {
    if (!idsOf.has(rel)) {
      const body = out.has(rel) ? String(out.get(rel)) : read(`site/${rel}`);
      if (rel.endsWith('.html')) idsOf.set(rel, new Set([...body.matchAll(/\sid="([^"]+)"/g)].map((m) => m[1])));
      else idsOf.set(rel, rel.endsWith('.md') ? headingIds(`site/${rel}`, body) : new Set());
    }
    return idsOf.get(rel);
  };
  const broken = new Map(); // what is wrong with a link, and the files that hold that link
  const report = (from, what) => {
    // llms-full.txt repeats every page, so it adds nothing to a link that a page already reported.
    if (from !== 'site/llms-full.txt' || !broken.has(what)) broken.set(what, (broken.get(what) ?? new Set()).add(from));
  };
  const checkLink = (from, rel, url) => {
    if (url.startsWith('#')) {
      if (!ids(rel).has(decode(url.slice(1)))) report(from, `${url}: the page has no such heading`);
      return;
    }
    const onSite = url === SITE || url.startsWith(`${SITE}/`) ? url.slice(SITE.length) || '/' : url.startsWith('/') && !url.startsWith('//') ? url : null;
    if (onSite !== null) {
      const [path, hash] = splitHash(onSite);
      const shown = path.startsWith('/docs') ? path.replace(/\.md$/, '') : path;
      const file = served(path);
      const guide = /^\/docs\/([^/.]+)$/.exec(shown);
      if (!file) report(from, guide ? `${shown}: there is no ${GUIDE}/${guide[1]}.md` : `${shown}: the site has no such file`);
      else if (hash && !ids(file).has(decode(hash))) report(from, `${shown}#${hash}: the page has no such heading`);
      return;
    }
    const inRepo = [`${REPO}/blob/${BRANCH}/`, `${REPO}/tree/${BRANCH}/`].find((prefix) => url.startsWith(prefix));
    if (inRepo) {
      const [path, hash] = splitHash(url.slice(inRepo.length)).map(decode);
      if (!kind(path)) report(from, `${path}: the repository has no such file`);
      else if (hash && path.endsWith('.md') && !headingIds(path, read(path)).has(hash)) report(from, `${path}#${hash}: the file has no such heading`);
      return;
    }
    if (!OTHER_SITE.test(url)) report(from, `${url}: the address is relative to the page, so it breaks on the site (write a Markdown link to the file)`);
  };

  // A link of the page shell is checked once, for the template, and not again for every page.
  const shell = new Set([...template.matchAll(/\s(?:href|src)="([^"{]*)"/g)].map((m) => m[1]));
  for (const url of shell) checkLink(`${TOOLS}/template.html`, `${map.file}.html`, url);
  const sourceOf = new Map([['docs.md', map.src]]);
  for (const page of sequence) for (const ext of ['.html', '.md']) sourceOf.set(page.file + ext, page.src);
  for (const [rel, body] of out) {
    if (typeof body !== 'string') continue;
    const from = sourceOf.get(rel) ?? `site/${rel}`;
    if (rel.endsWith('.html')) {
      for (const m of body.matchAll(/\s(?:href|src|data-copy-url)="([^"]*)"/g)) {
        if (!shell.has(m[1])) checkLink(from, rel, m[1].replace(/&amp;/g, '&'));
      }
      const fetched = [...body.matchAll(/<(?:script|img|iframe|source|video|audio|embed)\b[^>]*\ssrc="([^"]*)"/g)].map((m) => m[1]);
      for (const tag of body.matchAll(/<link\b[^>]*>/g)) {
        if (/\srel="(?:stylesheet|preload|modulepreload|prefetch|preconnect|dns-prefetch|icon|manifest)"/.test(tag[0])) fetched.push(/\shref="([^"]*)"/.exec(tag[0])?.[1] ?? '');
      }
      for (const url of fetched) if (OTHER_SITE.test(url)) problem(from, `the page would fetch ${url} from another site`);
      if (!out.has(rel.replace(/\.html$/, '.md'))) problem(from, `site/${rel} has no Markdown copy beside it`);
    } else if (rel.endsWith('.md') || rel.endsWith('.txt')) {
      for (const m of body.matchAll(/https?:\/\/[^\s<>()[\]"'`]+/g)) checkLink(from, rel, m[0].replace(/[.,;:!?]+$/, ''));
      if (rel.endsWith('.md')) for (const m of body.matchAll(/\]\((#[^)\s]+)\)/g)) checkLink(from, rel, m[1]);
    } else if (/url\(\s*['"]?(?:https?:)?\/\/|@import/.test(body)) {
      problem(`site/${rel}`, 'the file would fetch something from another site');
    }
  }
  for (const [what, from] of broken) problem([...from].sort().join(', '), `link to ${what}`);

  const sources = sequence.filter((page) => !page.made).map((page) => [page.src, page.source]);
  for (const name of ['template.html', 'docs.css', 'docs.js', 'llms-head.md']) sources.push([`${TOOLS}/${name}`, read(`${TOOLS}/${name}`)]);
  let dashes = 0;
  for (const [path, text] of sources) {
    text.split('\n').forEach((line, i) => {
      if (!EM_DASH.test(line)) return;
      dashes += 1;
      problem(`${path}:${i + 1}`, 'an em dash: write a comma, a colon or two sentences instead');
    });
  }
  if (!dashes) for (const [rel, body] of out) if (typeof body === 'string' && EM_DASH.test(body)) problem(`site/${rel}`, 'an em dash');

  // The other writing rules, for the pages of the guide.
  for (const page of sequence.filter((p) => !p.made)) {
    const lines = page.source.trimEnd().split('\n');
    if (lines.length > MAX_PAGE_LINES) problem(page.src, `${lines.length} lines: a page has at most ${MAX_PAGE_LINES}`);
    lines.forEach((line, i) => {
      const word = BANNED.exec(line)?.[0];
      if (word) problem(`${page.src}:${i + 1}`, `"${word}": the docs never use this word`);
      if (EMOJI.test(line)) problem(`${page.src}:${i + 1}`, 'an emoji');
    });
    // A block of words, such as a prompt to paste, wraps on the page (docs.css), so its lines may be long.
    for (const token of walk(page.tokens)) {
      if (token.type !== 'code' || (token.lang ?? '').trim() === 'text') continue;
      for (const line of token.text.split('\n')) {
        if (line.length <= MAX_CODE_CHARS) continue;
        problem(page.src, `a code line of ${line.length} characters, at most ${MAX_CODE_CHARS} fit: put a comment on its own line above ` +
          `the command, or break the command with a backslash (${line.slice(0, 48)}...)`);
      }
    }
    checkShape(page);
  }
}

// The line of a page where a piece of its text starts, as ":<line>", or nothing when the piece is not found as it is.
function lineOf(page, text) {
  const first = (text ?? '').trim().split('\n')[0];
  const at = first ? page.source.indexOf(first) : -1;
  return at < 0 ? '' : `:${page.source.slice(0, at).split('\n').length}`;
}

// The writing rules of a page that a script can count: the status line, the title of a planned page, the first
// sentence, the length of each sentence and table cell, each code block's language and its "# beta" line in a planned
// part, and the "## Next" at the end. A planned part is a whole page whose status line says "Planned for the beta",
// except its section "## Today", or a section headed "In the beta" or ending with "(beta)".
function checkShape(page) {
  const blocks = page.tokens.filter((token) => token.type !== 'space');
  if (page.status && !STATUS_START.test(page.status)) {
    problem(page.src, `the status line starts with neither "Works today" nor "Planned for the beta": write ${STATUS_FORMS}`);
  }
  if (page.statusWords > MAX_STATUS_WORDS) {
    problem(page.src, `a status line of ${page.statusWords} words, at most ${MAX_STATUS_WORDS}: say whether it works today, and what the beta adds`);
  }
  const betaTitle = /\(beta\)$/i.test(page.title);
  if (page.planned && !betaTitle) problem(page.src, 'the status line says "Planned for the beta": end the title with "(beta)"');
  if (betaTitle && !page.planned) problem(page.src, 'the title ends with "(beta)": start the status line with "Planned for the beta"');
  if (/^this (?:page|guide|section)\b/i.test(page.summary)) {
    problem(page.src, `the first sentence is about the page (${shown(page.summary)}): say what the reader gets instead`);
  }

  let sectionPlanned = page.planned; // the section the walk is in, under its "##" heading
  let partPlanned = page.planned; // the same, under a "###" heading too
  for (const block of blocks) {
    if (block.type === 'heading') {
      const text = words(block.tokens);
      if (block.depth === 2) partPlanned = sectionPlanned = page.planned ? !/^today\b/i.test(text) : BETA_HEADING.test(text);
      else if (block.depth > 2) partPlanned = sectionPlanned || BETA_HEADING.test(text);
      continue;
    }
    for (const token of walk([block])) {
      if (token.type === 'code') {
        const lang = (token.lang ?? '').trim().split(/\s+/)[0];
        const where = page.src + lineOf(page, token.text);
        if (!lang) problem(where, `a code block without its language: name it after the three backticks, such as sh (${shown(token.text)})`);
        if (partPlanned && !['text', 'mermaid'].includes(lang) && !/^\s*(?:#|\/\/)\s*beta\b/i.test(token.text)) {
          problem(where, `a code block in a planned part: start it with a comment line "# beta: <what it does>" (${shown(token.text)})`);
        }
      } else if (token.type === 'table') {
        for (const cell of [...token.header, ...token.rows.flat()]) {
          const count = wordCount(countable(cell.tokens));
          if (count > MAX_CELL_WORDS) {
            problem(page.src + lineOf(page, cell.text), `a table cell of ${count} words, at most ${MAX_CELL_WORDS}: shorten it, or ` +
              `write a list instead of the table (${shown(countable(cell.tokens))})`);
          }
        }
      } else if (token.type === 'paragraph' || token.type === 'list_item') {
        // A list item's own words; a paragraph inside it comes on its own.
        const units = token.type === 'paragraph' ? [token] : token.tokens.filter((t) => t.type === 'text');
        for (const unit of units) {
          for (const part of countable([unit]).split(SENTENCE_END)) {
            const count = wordCount(part);
            if (count > MAX_SENTENCE_WORDS) {
              problem(page.src + lineOf(page, unit.raw), `a sentence of ${count} words, at most ${MAX_SENTENCE_WORDS}: ` +
                `make two sentences of it (${shown(part)})`);
            }
          }
        }
      }
    }
  }

  const ends = blocks.map((token, i) => [token, i]).filter(([token]) => token.type === 'heading' && token.depth === 2).pop();
  if (!ends || !/^next$/i.test(words(ends[0].tokens))) {
    problem(page.src, 'the page does not end with "## Next": end it with that heading and one or two links');
  } else {
    const links = [...walk(blocks.slice(ends[1] + 1))].filter((token) => token.type === 'link').length;
    if (links < 1 || links > 2) problem(page.src, `"## Next" has ${links} links: give one or two`);
  }
}

// ---------------------------------------------------------------------------------------------- Build or check

const site = { ...arrange(loadPages()), template: read(`${TOOLS}/template.html`) };
const out = new Map(); // each generated file: its path under site/, and what it holds
const copies = new Map(site.sequence.map((page) => [page, markdownCopy(page)]));
for (const page of site.sequence) {
  out.set(`${page.file}.html`, renderPage(page, site));
  out.set(`${page.file}.md`, copies.get(page));
}
out.set('docs.md', copies.get(site.map));
for (const name of ['docs.css', 'docs.js']) {
  out.set(`docs/${name}`, `/* Generated from ${TOOLS}/${name} by ${TOOLS}/build.mjs. Edit that file, then rebuild. */\n${read(`${TOOLS}/${name}`)}`);
}
for (const [to, from] of assets) out.set(to, readFileSync(join(ROOT, from)));
out.set('llms.txt', llmsTxt(site));
out.set('llms-full.txt', llmsFull(site, copies));
verify(out, site);

const onDisk = (rel) => {
  try {
    return readFileSync(join(ROOT, 'site', rel));
  } catch {
    return null;
  }
};
const filesUnder = (rel) => {
  if (kind(`site/${rel}`) !== 'dir') return [];
  return readdirSync(join(ROOT, 'site', rel), { withFileTypes: true }).flatMap((entry) =>
    entry.isDirectory() ? filesUnder(`${rel}/${entry.name}`) : [`${rel}/${entry.name}`]);
};
const changed = [...out].filter(([rel, body]) => !onDisk(rel)?.equals(Buffer.from(body))).map(([rel]) => rel);
const leftover = filesUnder('docs').filter((rel) => !out.has(rel)); // site/docs/ holds generated files only

if (check) {
  for (const rel of changed) problem(`site/${rel}`, onDisk(rel) ? 'stale: it differs from a fresh build' : 'missing');
  for (const rel of leftover) problem(`site/${rel}`, 'stale: no page of the guide makes this file');
} else {
  for (const rel of changed) {
    mkdirSync(dirname(join(ROOT, 'site', rel)), { recursive: true });
    writeFileSync(join(ROOT, 'site', rel), out.get(rel));
    console.log(`wrote    site/${rel}`);
  }
  for (const rel of leftover) {
    rmSync(join(ROOT, 'site', rel));
    console.log(`removed  site/${rel}`);
  }
}

const pages = site.sequence.length;
for (const line of notes) console.log(`note: ${line}`);
if (problems.size) {
  for (const line of problems) console.error(`problem: ${line}`);
  console.error(check
    ? `docs check failed: ${problems.size} problem(s) in ${pages} pages. Fix the sources, then run: node ${TOOLS}/build.mjs`
    : `docs built with ${problems.size} problem(s): node ${TOOLS}/build.mjs --check fails until they are fixed`);
  process.exitCode = 1;
} else if (check) {
  console.log(`docs check passed: ${pages} pages, ${out.size} files up to date, every link resolves, every page has its Markdown copy ` +
    'and its status line, and no page breaks a writing rule');
}
if (!check) console.log(`docs built: ${pages} pages, ${out.size} files (${changed.length} written, ${leftover.length} removed, ${out.size - changed.length} unchanged)`);
