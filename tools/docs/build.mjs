#!/usr/bin/env node
// Builds the website's docs from the guide in docs/guide/. Plain Node and one pinned dependency (marked).
//
//   node tools/docs/build.mjs           writes site/docs/, site/docs.md, site/404.html, site/llms.txt and site/llms-full.txt
//   node tools/docs/build.mjs --check   writes nothing and exits 1 when a generated file is stale, a link does not
//                                       resolve, a page has no Markdown copy, or a page breaks a writing rule
//
// The guide describes Lunafold as it is on its launch day, and only early-version.md describes today. Until that day one
// honest line, LAUNCH, stands in the places of LAUNCH_AT and nowhere else, and no label (LABEL) stands anywhere.
//
// The other writing rules the script knows (AGENTS.md has all of them): a first sentence about the reader, not about the
// page; at most MAX_SENTENCE_WORDS words a sentence, MAX_CELL_WORDS a table cell, MAX_PAGE_LINES lines a page and
// MAX_CODE_CHARS characters a code line; a language on every code block; "## Next" with one or two links at the end of
// every page but the map; no em dash, no banned word, no emoji. No page has a minimum length.
// A build with a problem still writes the files, so that the pages can be looked at, and exits 1 as the check does.
//
// Every docs/guide/<name>.md becomes site/docs/<name>.html, which the host serves at /docs/<name> (site/vercel.json
// sets cleanUrls; a plain file server knows only /docs/<name>.html), with the same page as Markdown beside it at
// /docs/<name>.md. docs/guide/README.md is the map: it becomes /docs and /docs.md, and the order of the pages in its
// tables and lists is their order on the site. A list of links with a few words after each becomes rows on the map, and
// cards under "## Next". A table of two columns whose second one holds only commands becomes a box, with a copy button in
// every row. A picture can have another cut of itself beside it: <name>-wide.svg for a wide window, <name>-narrow.webp for
// a phone. The words in quotes after its address stand under it.
//
// site/docs/search.json is what the search looks through. A browser asks for it, and for search.js, only when somebody
// searches. A page with docs.css and docs.js weighs at most MAX_PAGE_BYTES, a picture of the guide MAX_PICTURE_BYTES, and
// every picture needs its words in the brackets, for a reader who can't see it.
//
// The sources to edit are in this folder: template.html (the page shell), docs.css (all colours, sizes and spaces are
// in its first block; the look is the one of site/page.css), docs.js, search.js, llms-head.md (the top of llms.txt) and
// 404.md, the page that the host shows for an address that leads nowhere. Never edit a generated file.
// A browser keeps docs.css and the scripts (site/vercel.json), so their address changes with what is in them.

import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, posix, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const TOOLS = 'tools/docs';
const GUIDE = 'docs/guide';
const SITE = 'https://lunafold-snowy.vercel.app';
const REPO = 'https://github.com/hazemdawahi/lunafold';
const BRANCH = 'main';
const RAW = 'https://raw.githubusercontent.com/hazemdawahi/lunafold/main/'; // the README's pictures, which npm shows too
const README = 'README.md';
const LOST = `${TOOLS}/404.md`; // it becomes site/404.html
// The files of this folder that a browser loads, from site/docs/. Each comes after those whose address it holds.
const SERVED = ['search.js', 'docs.js', 'docs.css'];
// The place of a page that the map does not list: the reading order of the map.
const ORDER = ['how-it-works', 'setup', 'examples', 'early-version', 'sessions', 'jobs', 'machines', 'agents', 'use-another-agent',
  'what-syncs', 'environments', 'file-apps', 'architecture', 'security', 'costs', 'recovery', 'troubleshooting', 'cli', 'for-coding-agents'];
const IMAGE = /\.(png|jpe?g|gif|svg|webp|avif)$/i;
const OTHER_SITE = /^(?:[a-z][a-z0-9+.-]*:|\/\/)/i;
const EM_DASH = new RegExp(`${String.fromCharCode(0x2014)}|&mdash;|&#8212;|&#x2014;`, 'i'); // the character is not typed here
// The words the docs never use, put together here so that this file does not hold them either. The provider that
// the early version's setup still offers is never named: it is on its way out of setup.
const BANNED = new RegExp([['self', 'hosted'].join('[- ]?'), ['GPU', 'servers?'].join('[- ]'), ['experi', 'mental'].join(''),
  `\\b${['F', 'ly'].join('')}\\b`].join('|'), 'i');
const EMOJI = new RegExp(`\\p{Emoji_Presentation}|${String.fromCharCode(0xfe0f)}`, 'u'); // the sign that turns a character into an emoji
const MAX_PAGE_LINES = 60; // most pages need 20 to 45 lines; there is no minimum
const MAX_CODE_CHARS = 80; // a code block shows about 80 characters on a wide screen; a longer line has to be scrolled
const MAX_PAGE_BYTES = 60 * 1024; // a page with docs.css and docs.js, as they are on the disk: no fonts, no pictures
const MAX_PICTURE_BYTES = 50 * 1024; // each picture in docs/guide/img/
// Lengths a reader of English as a second language takes in at once. A piece of inline code counts as one word.
const MAX_SENTENCE_WORDS = 25; // most stay under 15
const MAX_CELL_WORDS = 25;
// The one honest line until the launch day, because until then `npx lunafold` only prints a notice. It stands once in each
// of these files. On the launch day, take it out of them and empty the list: the check then fails wherever it was forgotten.
const LAUNCH = /Launching early 2027/g;
const WEBSITE = 'site/index.html';
const LAUNCH_AT = [README, WEBSITE, `${GUIDE}/README.md`, `${GUIDE}/setup.md`, `${TOOLS}/llms-head.md`];
// No feature carries a label, and that word is gone from everything a visitor can read.
const LABEL = /\bbeta\b|\bcoming soon\b|\bplanned\b/i;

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
// The ground of the page, as docs.css has it: a browser paints it before the stylesheet is there, and its own bar too.
const GROUND = /--bg:\s*(#[0-9a-f]{3,8})/i.exec(read(`${TOOLS}/docs.css`))?.[1] ?? '#000';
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

// Reads what the site needs to know about a page: its title and what it answers.
function describe(page) {
  page.tokens = lexer.lexer(page.source);
  const blocks = page.tokens.filter((token) => token.type !== 'space');
  const at = blocks.findIndex((token) => token.type === 'heading' && token.depth === 1);
  page.title = at < 0 ? page.slug : words(blocks[at].tokens);
  const first = blocks.slice(at + 1).find((token) => token.type === 'paragraph');
  page.summary = first ? sentence(words([first])) : '';
  if (!page.made) {
    if (at < 0) note(page.src, 'no "# Title" line: the file name stands in for the title');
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
  const sequence = [map, ...groups.flatMap((group) => group.pages)];
  return { map, groups, sequence };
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

// The width and height of a picture, so that the page keeps its place before it arrives. Nothing for a kind of file
// that this does not read, such as AVIF.
function sizeOf(path) {
  const file = readFileSync(join(ROOT, path));
  if (/\.svg$/i.test(path)) {
    const tag = /<svg\b[^>]*>/.exec(file.toString('utf8'))?.[0] ?? '';
    const box = /\sviewBox="([^"]+)"/.exec(tag)?.[1].trim().split(/[\s,]+/).map(Number) ?? [];
    const side = (name, i) => Number(/^[\d.]+(?=(?:px)?$)/.exec(new RegExp(`\\s${name}="([^"]+)"`).exec(tag)?.[1] ?? '')?.[0] ?? box[i]);
    const size = [side('width', 2), side('height', 3)].map(Math.round);
    return size.every((n) => n > 0) ? size : null;
  }
  if (file.toString('latin1', 1, 4) === 'PNG') return [file.readUInt32BE(16), file.readUInt32BE(20)];
  if (file.toString('latin1', 0, 3) === 'GIF') return [file.readUInt16LE(6), file.readUInt16LE(8)];
  if (file.toString('latin1', 8, 12) === 'WEBP') {
    const part = file.toString('latin1', 12, 16);
    if (part === 'VP8X') return [file.readUIntLE(24, 3) + 1, file.readUIntLE(27, 3) + 1];
    if (part === 'VP8 ') return [file.readUInt16LE(26) & 0x3fff, file.readUInt16LE(28) & 0x3fff];
    if (part === 'VP8L') return [(file.readUInt32LE(21) & 0x3fff) + 1, ((file.readUInt32LE(21) >> 14) & 0x3fff) + 1];
  }
  if (file[0] === 0xff && file[1] === 0xd8) {
    for (let at = 2; at + 9 < file.length && file[at] === 0xff; at += 2 + file.readUInt16BE(at + 2)) {
      if (file[at + 1] >= 0xc0 && file[at + 1] <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(file[at + 1])) return [file.readUInt16BE(at + 7), file.readUInt16BE(at + 5)];
    }
  }
  return null;
}

// The other cut of a picture, for the other kind of window: <name>-wide.<ext> from 664 px on, <name>-narrow.<ext>
// below that. The Markdown names only the picture itself, so GitHub shows that one.
function otherSizes(to) {
  const from = assets.get(to.slice(1));
  return [['-wide', '(min-width: 664px)'], ['-narrow', '(max-width: 663px)']].flatMap(([end, media]) => {
    const other = from.replace(/(\.\w+)$/, `${end}$1`);
    if (kind(other) !== 'file') return [];
    const url = to.replace(/(\.\w+)$/, `${end}$1`);
    assets.set(url.slice(1), other);
    const size = sizeOf(other);
    return [`<source media="${media}" srcset="${esc(url)}"${size ? ` width="${size[0]}" height="${size[1]}"` : ''}>`];
  }).join('');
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

// A style as a page gets it: without the notes for the people who edit it, and without the spaces that only a person needs,
// but for those inside quotes.
const tight = (css) => css.replace(/\/\*[\s\S]*?\*\//g, '').split(/("[^"]*")/)
  .map((part, i) => (i % 2 ? part : part.replace(/[ \t]*([{};,])[ \t]*/g, '$1').replace(/:[ \t]+/g, ':').replace(/;}/g, '}'))).join('').replace(/^[ \t]+|[ \t]+$/gm, '');

function fill(template, values) {
  return template.replace(/\{\{([a-z_]+)\}\}/g, (all, name) => {
    if (!(name in values)) throw new Error(`${TOOLS}/template.html: nothing to put in {{${name}}}`);
    return values[name];
  });
}

function pageList(map, groups, current) {
  const item = (page) => `      <li><a href="${page.url}"${page === current ? ' aria-current="page"' : ''}>${esc(page.title)}</a></li>`;
  const list = (pages) => ['      <ul>', ...pages.map(item), '      </ul>'];
  if (groups.length < 2) return list([map, ...groups.flatMap((group) => group.pages)]).join('\n');
  const label = (group) => `      <p class="docs-label">${esc(group.name || 'Docs')}</p>`;
  return [...list([map]), ...groups.flatMap((group) => [label(group), ...list(group.pages)])].join('\n');
}

const NEXT = /^next$/i; // the heading at the end of a page, over the links to go on with
const ARROW = '<svg class="docs-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12h14m-6-6 6 6-6 6"/></svg>';
const COPY = '<svg class="docs-icon" viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="2.4"/>' +
  '<path d="M15 9V6.4A2.4 2.4 0 0 0 12.6 4H6.4A2.4 2.4 0 0 0 4 6.4v6.2A2.4 2.4 0 0 0 6.4 15H9"/></svg>';

// Marks the lists that the page shows as rows or cards: on the map and under "## Next", a list in which every item is a
// link and then, after a colon, a few words without another link.
function markCards(page) {
  let heading = '';
  for (const token of page.tokens) {
    if (token.type === 'heading') heading = words(token.tokens);
    if (token.type !== 'list' || token.ordered || !(page.isMap || NEXT.test(heading))) continue;
    const cards = token.items.map(({ tokens }) => {
      const [link, ...rest] = (tokens.length === 1 && tokens[0].tokens) || [];
      const plainRest = rest.length > 0 && /^:\s/.test(rest[0].text ?? '') && ![...walk(rest)].some((t) => t.type === 'link');
      return link?.type === 'link' && plainRest ? { link, rest } : null;
    });
    if (cards.every(Boolean)) token.cards = cards;
  }
}

function renderPage(page, { map, groups, template, versions }) {
  const slug = slugger();
  const headings = [];
  let pictures = 0;
  markCards(page);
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
      list({ cards }) {
        if (!cards) return false; // marked's own list
        const card = ({ link, rest }) => {
          const to = encodeURI(linkFor(link.href, page, 'html')).replace(/%25/g, '%');
          const text = this.parser.parseInline(rest).replace(/^:\s*/, '').replace(/^[a-z]/, (letter) => letter.toUpperCase());
          return `<li><a href="${esc(to)}"><b>${this.parser.parseInline(link.tokens)}</b>${ARROW}<span>${text}</span></a></li>`;
        };
        return `<ul class="${page.isMap ? 'docs-rows' : 'docs-cards'}">\n${cards.map(card).join('\n')}\n</ul>\n`;
      },
      // A picture that stands alone is a figure. The words in quotes after its address, if any, are its caption. The line
      // about the launch is small.
      paragraph({ tokens, text }) {
        if (text.search(LAUNCH) === 0) return `<p class="docs-launch">${this.parser.parseInline(tokens)}</p>\n`;
        if (tokens.length !== 1 || tokens[0].type !== 'image') return false;
        const caption = tokens[0].title ? `<figcaption>${esc(tokens[0].title)}</figcaption>` : '';
        return `<figure class="docs-picture">${this.parser.parseInline(tokens)}${caption}</figure>\n`;
      },
      link({ href, title, tokens }) {
        const to = encodeURI(linkFor(href, page, 'html')).replace(/%25/g, '%');
        return `<a href="${esc(to)}"${title ? ` title="${esc(title)}"` : ''}>${this.parser.parseInline(tokens)}</a>`;
      },
      image({ href, text }) {
        const to = OTHER_SITE.test(href) ? href : linkFor(href, page, 'html');
        if (to.startsWith('/docs/img/')) {
          const size = sizeOf(assets.get(to.slice(1)));
          if (!text) problem(page.src, `the picture ${href} has no words for a reader who can't see it: write them between the brackets`);
          pictures += 1; // the first one can be on the first screen, so it doesn't wait
          const others = otherSizes(to);
          const img = `<img src="${esc(to)}" alt="${esc(text)}"${size ? ` width="${size[0]}" height="${size[1]}"` : ''} decoding="async"${pictures > 1 ? ' loading="lazy"' : ''}>`;
          return others ? `<picture>${others}${img}</picture>` : img;
        }
        problem(page.src, `the picture ${href} is not a picture file of this repository, so the site shows a link in its place`);
        return `<a href="${esc(to)}">${esc(text || href)}</a>`;
      },
      code({ text, lang }) {
        const name = (lang ?? '').trim().split(/\s+/)[0];
        // The notes in a block of commands are the lines that start with #. They are quiet, and Copy leaves them out.
        const note = (line) => (/^(?:sh|bash|zsh)$/.test(name) && /^\s*#/.test(line) ? `<span class="docs-note">${line}</span>` : line);
        // tabindex: a block that scrolls sideways can then be scrolled with the keyboard in every browser.
        const code = `<pre tabindex="0"><code${name ? ` class="language-${esc(name)}"` : ''}>${esc(text).split('\n').map(note).join('\n')}\n</code></pre>`;
        // A command of one line wraps on a phone, so that nobody misses its end. A script of several lines scrolls.
        const block = `<div class="docs-code${/\n/.test(text) ? '' : ' docs-one'}">${code}<button class="docs-copy" type="button">Copy</button></div>\n`;
        // A diagram is not drawn, which would take a library. The page's words carry the meaning.
        return name === 'mermaid' ? `<details class="docs-diagram">\n<summary>Diagram source (Mermaid)</summary>\n${block}</details>\n` : block;
      },
      // A short piece of code stays on one line. A long one may wrap, but never inside a flag such as --recover.
      codespan({ text }) {
        if (text.length <= 28) return `<code>${esc(text)}</code>`;
        return `<code class="docs-wrap">${esc(text).replace(/(^|\s)(-[\w-]+)/g, '$1<span>$2</span>')}</code>`;
      },
      // A narrow screen shows a row as a box instead of a row. In a table of three columns or more, each cell after
      // the first then carries its column's name; in one of two columns, that name would only repeat on every box.
      // After the first column a long piece of code may wrap (docs.css): it then breaks after a slash or an
      // underscore, and not inside a word. A short one stays on one line, so a flag never breaks at its hyphen.
      //
      // A table of two columns whose second one holds only commands is the box with one command for each kind of machine.
      table({ header, rows }) {
        if (header.length === 2 && rows.every(([, { tokens }]) => tokens.length === 1 && tokens[0].type === 'codespan')) {
          const row = ([does, { tokens: [{ text }] }]) => `<li><span>${this.parser.parseInline(does.tokens)}</span><code><b aria-hidden="true">$</b> ${esc(text)}</code>` +
            `<button class="docs-copy" type="button" data-copy="${esc(text)}">${COPY}<span>Copy ${esc(text)}</span></button></li>`;
          return `<ul class="docs-commands">\n${rows.map(row).join('\n')}\n</ul>\n`;
        }
        const soft = (html) => html.replace(/<code[^>]*>.*?<\/code>/gs,
          (code) => code.replace(/<[^>]*>|[/_](?=[^/_<])/g, (part) => (part[0] === '<' ? part : `${part}<wbr>`)));
        const cell = (tag, { tokens, align }, label, wraps) => {
          const inner = this.parser.parseInline(tokens);
          return `<${tag}${align ? ` align="${align}"` : ''}${label ? ` data-label="${esc(label)}"` : ''}>${wraps ? soft(inner) : inner}</${tag}>`;
        };
        const labels = header.length > 2 ? header.map((column) => words(column.tokens)) : [];
        const head = `<tr>${header.map((column) => cell('th', column)).join('')}</tr>`;
        const body = rows.map((row) => `<tr>${row.map((c, i) => cell('td', c, i ? labels[i] : '', i > 0)).join('')}</tr>`);
        return `<div class="docs-table">\n<table>\n<thead>\n${head}\n</thead>\n<tbody>\n${body.join('\n')}\n</tbody>\n</table>\n</div>\n`;
      },
    },
  });
  // The title has a place of its own in the page (template.html).
  const at = page.tokens.findIndex((token) => token.type === 'heading' && token.depth === 1);
  const heading = marked.parser(page.tokens.slice(0, at + 1)).trimEnd();
  const content = marked.parser(page.tokens.slice(at + 1)).trimEnd();
  const toc = headings.filter((heading) => heading.depth === 2 && !NEXT.test(heading.text));
  const lost = page.src === LOST; // the page for an address that leads nowhere has no address of its own
  const address = lost ? ['<meta name="robots" content="noindex">'] : [
    `<meta property="og:url" content="${SITE}${page.url}">`,
    `<link rel="canonical" href="${SITE}${page.url}">`,
    `<link rel="alternate" type="text/markdown" href="${page.md}" title="This page as Markdown">`,
  ];
  return fill(template, {
    source: page.made ? `the pages of ${GUIDE}` : page.src,
    kind: lost ? 'docs-lost' : 'docs-page',
    address: address.map((line) => `  ${line}`).join('\n'),
    tools: lost ? '' : `        <div class="docs-tools">
          <a href="${page.md}">View as Markdown</a>
          <button class="docs-copy" type="button" data-copy-url="${page.md}">Copy page as Markdown</button>
        </div>`,
    head_title: lost ? 'Page not found | Lunafold' : esc(page.isMap ? page.title : `${page.title} | Lunafold docs`),
    title: esc(page.title),
    description: esc(page.summary || `${page.title}: a page of the Lunafold docs.`),
    site: SITE,
    pages: pageList(map, groups, page),
    heading,
    content: lost ? content.replace('<ul>', '<ul class="docs-ways">\n<li><button class="docs-look" type="button">Search the docs</button></li>') : content,
    toc: toc.map((heading) => `        <li><a href="#${heading.id}">${esc(heading.text)}</a></li>`).join('\n'),
    toc_hidden: toc.length < 2 ? ' hidden' : '',
    ground: GROUND,
    css_v: versions.get('docs.css'),
    js_v: versions.get('docs.js'),
  });
}

// The page as Markdown, with addresses that work anywhere.
function markdownCopy(page) {
  return `${rewriteLinks(page.source, (href) => linkFor(href, page, 'md')).trimEnd()}\n`;
}

// ---------------------------------------------------------------------------------------------- The search

// The words of a block as a reader sees them. A dot stands between the rows of a table and the items of a list, unless
// they are sentences.
function textOf(token) {
  const lines = token.type === 'table' ? token.rows.map((row) => row.map((cell) => words(cell.tokens)).join(': '))
    : token.type === 'list' ? token.items.map((item) => words(item.tokens)) : [words([token])];
  return lines.reduce((text, line) => `${text}${/[.!?:]["')]?$/.test(text) ? ' ' : ' \u00b7 '}${line}`);
}

// The same tokens without their pictures: the words of a picture are for a reader who can't see it, and nobody finds them on
// the page.
const withoutPictures = (tokens) => tokens.filter((token) => token.type !== 'image').map((token) => ({ ...token,
  ...(token.tokens && { tokens: withoutPictures(token.tokens) }), ...(token.items && { items: withoutPictures(token.items) }) }));

// What the search looks through: each page with its parts, and each part with its heading's id, its heading and its
// words. docs.js fetches the file once, when somebody searches.
function searchIndex({ sequence }) {
  return sequence.map((page) => {
    const slug = slugger();
    const parts = [['', '', []]];
    for (const token of withoutPictures(page.tokens)) {
      if (token.type === 'heading') {
        const text = words(token.tokens);
        const id = slug(text);
        if (token.depth > 1) parts.push([id, text, []]);
      } else if (token.type !== 'space') {
        parts.at(-1)[2].push(textOf(token));
      }
    }
    // The map's lists and the links under "## Next" only name the other pages.
    const own = page.isMap ? parts.slice(0, 1) : parts.filter(([, text]) => !NEXT.test(text));
    return { title: page.title, url: page.url, parts: own.map(([id, text, blocks]) => [id, text, blocks.filter(Boolean).join(' ')]) };
  });
}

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
  const owned = (rel) => rel === 'docs.md' || rel === '404.html' || rel.startsWith('docs/') || rel.startsWith('llms');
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
      const [path, hash] = splitHash(onSite.replace(/\?v=\w+(?=#|$)/, ''));
      const shown = path.startsWith('/docs') ? path.replace(/\.md$/, '') : path;
      const file = served(path);
      const guide = /^\/docs\/([^/.]+)$/.exec(shown);
      if (!file) report(from, guide ? `${shown}: there is no ${GUIDE}/${guide[1]}.md` : `${shown}: the site has no such file`);
      else if (hash && !ids(file).has(decode(hash))) report(from, `${shown}#${hash}: the page has no such heading`);
      return;
    }
    const inRepo = [`${REPO}/blob/${BRANCH}/`, `${REPO}/tree/${BRANCH}/`, RAW].find((prefix) => url.startsWith(prefix));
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
  const sourceOf = new Map([['docs.md', map.src], ['404.html', LOST]]);
  for (const page of sequence) for (const ext of ['.html', '.md']) sourceOf.set(page.file + ext, page.src);
  for (const [rel, body] of out) {
    if (typeof body !== 'string') continue;
    const from = sourceOf.get(rel) ?? `site/${rel}`;
    if (rel.endsWith('.html')) {
      for (const m of body.matchAll(/\s(?:href|src|srcset|data-copy-url)="([^"]*)"/g)) {
        if (!shell.has(m[1])) checkLink(from, rel, m[1].replace(/&amp;/g, '&'));
      }
      const fetched = [...body.matchAll(/<(?:script|img|iframe|source|video|audio|embed)\b[^>]*\s(?:src|srcset)="([^"]*)"/g)].map((m) => m[1]);
      for (const tag of body.matchAll(/<link\b[^>]*>/g)) {
        if (/\srel="(?:stylesheet|preload|modulepreload|prefetch|preconnect|dns-prefetch|icon|manifest)"/.test(tag[0])) fetched.push(/\shref="([^"]*)"/.exec(tag[0])?.[1] ?? '');
      }
      for (const url of fetched) if (OTHER_SITE.test(url)) problem(from, `the page would fetch ${url} from another site`);
      if (from !== LOST && !out.has(rel.replace(/\.html$/, '.md'))) problem(from, `site/${rel} has no Markdown copy beside it`);
    } else if (rel.endsWith('.md') || rel.endsWith('.txt')) {
      for (const m of body.matchAll(/https?:\/\/[^\s<>()[\]"'`]+/g)) checkLink(from, rel, m[0].replace(/[.,;:!?]+$/, ''));
      if (rel.endsWith('.md')) for (const m of body.matchAll(/\]\((#[^)\s]+)\)/g)) checkLink(from, rel, m[1]);
    } else if (/url\(\s*['"]?(?:https?:)?\/\/|@import/.test(body)) {
      problem(`site/${rel}`, 'the file would fetch something from another site');
    }
  }
  // The search leads to a heading of a page, too.
  for (const { url, parts } of JSON.parse(out.get('docs/search.json'))) {
    for (const [id] of parts) checkLink('site/docs/search.json', 'docs/search.json', id ? `${url}#${id}` : url);
  }
  // The README's links lead to pages and files that are there, and so do its pictures.
  const readme = read(README);
  for (const m of readme.matchAll(/https?:\/\/[^\s<>()[\]"'`]+/g)) checkLink(README, README, m[0].replace(/[.,;:!?]+$/, ''));
  for (const [, path] of readme.matchAll(/\]\((?!https?:|#)([^)\s]+)\)/g)) if (!kind(path)) report(README, `${path}: the repository has no such file`);

  for (const [what, from] of broken) problem([...from].sort().join(', '), `link to ${what}`);

  // The guide's pictures are light too, and each one stands on a page.
  const used = new Set(assets.values());
  for (const name of kind(`${GUIDE}/img`) === 'dir' ? readdirSync(join(ROOT, GUIDE, 'img')).filter((file) => IMAGE.test(file)) : []) {
    const path = `${GUIDE}/img/${name}`;
    const { size } = statSync(join(ROOT, path));
    if (!used.has(path)) problem(path, 'no page shows this picture: delete it, or show it');
    if (size > MAX_PICTURE_BYTES) problem(path, `the picture weighs ${Math.ceil(size / 1024)} KB, at most ${MAX_PICTURE_BYTES / 1024}`);
  }

  // A page stays light: what a phone loads for it, before fonts and pictures.
  const shared = ['docs/docs.css', 'docs/docs.js'].reduce((sum, name) => sum + Buffer.byteLength(out.get(name)), 0);
  for (const page of sequence) {
    const bytes = shared + Buffer.byteLength(out.get(`${page.file}.html`));
    if (bytes > MAX_PAGE_BYTES) problem(page.src, `the page weighs ${Math.ceil(bytes / 1024)} KB with docs.css and docs.js, at most ${MAX_PAGE_BYTES / 1024}`);
  }

  const sources = [[README, readme], [WEBSITE, read(WEBSITE)], [LOST, read(LOST)], ...sequence.filter((page) => !page.made).map((page) => [page.src, page.source])];
  const written = [...sources]; // for a reader; the rest are the tools' own files
  for (const name of ['template.html', ...SERVED, 'llms-head.md']) sources.push([`${TOOLS}/${name}`, read(`${TOOLS}/${name}`)]);
  let dashes = 0;
  for (const [path, text] of sources) {
    text.split('\n').forEach((line, i) => {
      if (!EM_DASH.test(line)) return;
      dashes += 1;
      problem(`${path}:${i + 1}`, 'an em dash: write a comma, a colon or two sentences instead');
    });
  }
  if (!dashes) for (const [rel, body] of out) if (typeof body === 'string' && EM_DASH.test(body)) problem(`site/${rel}`, 'an em dash');

  // The line about the launch stands once in each of its places and nowhere else, and no label comes back.
  for (const [path, text] of sources) {
    const wanted = LAUNCH_AT.includes(path) ? 1 : 0;
    const count = text.match(LAUNCH)?.length ?? 0;
    if (count !== wanted) problem(path, `the line "${LAUNCH.source}" stands here ${count} times, and it should ${wanted} times (LAUNCH_AT in ${TOOLS}/build.mjs)`);
    text.split('\n').forEach((line, i) => {
      const label = LABEL.exec(line)?.[0];
      if (label) problem(`${path}:${i + 1}`, `"${label}": describe Lunafold as it is on its launch day. What holds only today goes to ${GUIDE}/early-version.md`);
    });
  }

  for (const [path, text] of written) {
    text.split('\n').forEach((line, i) => {
      const word = BANNED.exec(line)?.[0];
      if (word) problem(`${path}:${i + 1}`, `"${word}": the docs never use this word`);
      if (EMOJI.test(line)) problem(`${path}:${i + 1}`, 'an emoji');
    });
  }

  // The other writing rules, for the pages of the guide.
  for (const page of sequence.filter((p) => !p.made)) {
    const lines = page.source.trimEnd().split('\n');
    if (lines.length > MAX_PAGE_LINES) problem(page.src, `${lines.length} lines, at most ${MAX_PAGE_LINES}: cut what the reader can't act on`);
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

// The writing rules of a page that a script can count: the first sentence, the length of each sentence and table cell,
// each code block's language, and the "## Next" at the end.
function checkShape(page) {
  const blocks = page.tokens.filter((token) => token.type !== 'space');
  if (/^this (?:page|guide|section)\b/i.test(page.summary)) {
    problem(page.src, `the first sentence is about the page (${shown(page.summary)}): say what the reader gets instead`);
  }

  for (const block of blocks) {
    for (const token of walk([block])) {
      if (token.type === 'code') {
        const where = page.src + lineOf(page, token.text);
        if (!(token.lang ?? '').trim()) problem(where, `a code block without its language: name it after the three backticks, such as sh (${shown(token.text)})`);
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

  if (page.isMap) return; // the map is a list of links already
  const ends = blocks.map((token, i) => [token, i]).filter(([token]) => token.type === 'heading' && token.depth === 2).pop();
  if (!ends || !/^next$/i.test(words(ends[0].tokens))) {
    problem(page.src, 'the page does not end with "## Next": end it with that heading and one or two links');
  } else {
    const links = [...walk(blocks.slice(ends[1] + 1))].filter((token) => token.type === 'link').length;
    if (links < 1 || links > 2) problem(page.src, `"## Next" has ${links} links: give one or two`);
  }
}

// ---------------------------------------------------------------------------------------------- Build or check

const site = { ...arrange(loadPages()), template: read(`${TOOLS}/template.html`), versions: new Map() };
const out = new Map(); // each generated file: its path under site/, and what it holds
const copies = new Map(site.sequence.map((page) => [page, markdownCopy(page)]));

// The files that a browser keeps. Each one's version is a short sum of its content, and it stands in the address of the
// files that load it: a new release is then never shown with an old style or script.
const serve = (name, body) => {
  site.versions.set(name, createHash('sha256').update(body).digest('hex').slice(0, 10));
  out.set(`docs/${name}`, body);
};
serve('search.json', `${JSON.stringify(searchIndex(site))}\n`);
// The served copies go without the notes for the people who edit them: in a script, that is every line of its own.
for (const name of SERVED) {
  const text = read(`${TOOLS}/${name}`);
  const bare = name.endsWith('.css') ? tight(text) : text.replace(/^[ \t]*\/\/.*$/gm, '');
  const linked = bare.replace(/\/docs\/(search\.json|search\.js)(?=')/g, (path, file) => `${path}?v=${site.versions.get(file)}`);
  serve(name, `/* Generated from ${TOOLS}/${name} by ${TOOLS}/build.mjs. Edit that file, then rebuild. */\n${linked.replace(/^[ \t]+/gm, '').replace(/\n{2,}/g, '\n').trim()}\n`);
}
for (const page of site.sequence) {
  out.set(`${page.file}.html`, renderPage(page, site));
  out.set(`${page.file}.md`, copies.get(page));
}
out.set('docs.md', copies.get(site.map));
out.set('404.html', renderPage(describe({ src: LOST, slug: '404', source: read(LOST) }), site));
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
  console.log(`docs check passed: ${pages} pages, ${out.size} files up to date, every link resolves, every page has its Markdown copy, ` +
    'and no page breaks a writing rule');
}
if (!check) console.log(`docs built: ${pages} pages, ${out.size} files (${changed.length} written, ${leftover.length} removed, ${out.size - changed.length} unchanged)`);
