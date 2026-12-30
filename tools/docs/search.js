// The search of the docs. docs.js loads this file, and this file the index that build.mjs wrote (search.json), only when
// somebody searches. Everything happens on the reader's own device: no word of a search leaves it.

// Words that mean the same to a reader. A search for one of them finds the others too, a little lower in the list.
const SAME = ['price cost costs pay bill money', 'remove uninstall delete', 'login signin sign-in passkey password', 'gpu nvidia amd cuda graphics',
  'windows wsl wsl2 pc', 'mac macos macbook xcode', 'server vps cloud docker', 'phone iphone android mobile', 'error problem fail fix broken bug',
  'job jobs background training render build', 'secret secrets token key', 'environment env variable variables vars dotenv values .env',
  'move switch swap change transfer handoff', 'install installation setup start begin', 'lost gone recover restore backup history',
  'conversation chat context', 'database db postgres mysql redis', 'ring notification alert push', 'subscription plan', 'laptop computer desktop machine',
  'another new second', 'add join connect', 'editor vscode cursor ide folder', 'restart reboot crash',
].map((line) => line.split(' '));

// Other names of a page. They count as its title does, so that a word that stands in many texts finds its page first.
const ALSO = {
  '/docs/setup': 'install installation get started begin', '/docs/computers': 'another new second computer laptop desktop add join',
  '/docs/servers': 'server vps cloud docker gpu add connect', '/docs/jobs': 'run command remote job background training results',
  '/docs/env-files': 'environment env variables vars dotenv .env values secrets', '/docs/for-coding-agents': 'mcp claude codex agent tools',
  '/docs/recovery': 'backup history versions restore undo conflict', '/docs/remove-a-machine': 'revoke lost stolen hacked',
  '/docs/cli': 'command commands terminal cli', '/docs/costs': 'price free cost card limit size', '/docs/what-syncs': 'sync private ignore folder',
};

const START = '(?<![\\p{L}\\p{N}])'; // where a word starts, in a pattern
const safe = (word) => word.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const make = (tag, name, text) => Object.assign(document.createElement(tag), name ? { className: name } : {}, text ? { textContent: text } : {});

// How well a text holds a word: as a whole word, at the start of a word, or inside one. It looks at the letters on both
// sides itself: a pattern for each word and text would be too slow to make at every letter you type.
const LETTER = /[\p{L}\p{N}]/u;
function strength(text, word) {
  let best = 0;
  for (let at = text.indexOf(word); at >= 0 && best < 1; at = text.indexOf(word, at + 1)) {
    const starts = !at || !LETTER.test(text[at - 1]);
    const ends = !LETTER.test(text[at + word.length] ?? ' ');
    best = Math.max(best, starts ? (ends ? 1 : 0.8) : word.length > 2 ? 0.3 : 0);
  }
  return best;
}

// The word of the docs that is nearest to a word with a slip of the finger in it: one or two letters away.
function nearest(word, vocabulary) {
  let best = word;
  let least = word.length < 4 ? 0 : word.length < 7 ? 2 : 3;
  for (const other of vocabulary) {
    if (Math.abs(other.length - word.length) >= least) continue;
    let row = [...other].map((_, i) => i + 1);
    for (let i = 0; i < word.length; i += 1) {
      let corner = i;
      let left = i + 1;
      row = row.map((up, j) => {
        left = Math.min(up + 1, left + 1, corner + (word[i] === other[j] ? 0 : 1));
        corner = up;
        return left;
      });
    }
    if (row.at(-1) < least) { least = row.at(-1); best = other; }
  }
  return best;
}

let docs;
async function load() {
  const answer = await fetch('/docs/search.json');
  if (!answer.ok) throw new Error(String(answer.status));
  docs = (await answer.json()).map((page) => {
    const names = `${page.title} ${ALSO[page.url] ?? ''}`.toLowerCase();
    return { ...page, names, all: `${names} ${page.parts.flat().join(' ')}`.toLowerCase() };
  });
  docs.vocabulary = new Set(docs.flatMap((page) => page.all.match(/[\p{L}\p{N}]{4,}/gu) ?? []));
}

// The best parts of the pages for the words of a search. A page counts when it holds every word, in any of its parts.
export function search(query) {
  const phrase = query.trim().toLowerCase();
  const wanted = (phrase.match(/[\p{L}\p{N}][\p{L}\p{N}._/~-]*/gu) ?? []).map((typed) => {
    const word = typed.replace(/[._/~-]+$/, '');
    const near = docs.some((page) => page.all.includes(word)) ? word : nearest(word, docs.vocabulary);
    return [near, ...new Set(SAME.filter((group) => group.includes(near)).flat().filter((other) => other !== near))];
  });
  const hits = docs.filter((page) => wanted.every((group) => group.some((word) => strength(page.all, word)))).flatMap((page) => {
    return page.parts.map(([id, heading, text]) => {
      const head = heading.toLowerCase() || page.names;
      const body = text.toLowerCase();
      let score = body.includes(phrase) || head.includes(phrase) ? 3 : 0;
      let missing = 0;
      for (const group of wanted) {
        const best = Math.max(...group.map((word, i) => (i ? 0.25 : 1) * (12 * strength(head, word) + 5 * strength(page.names, word) +
          4 * strength(body, word) + Math.min(3, body.split(word).length - 1) * 0.5)));
        if (best > 0) score += best; else missing += 1;
      }
      return { page, id, heading, text, score: score / (1 + 2 * missing) };
    }).filter((hit) => hit.score > 1).sort((a, b) => b.score - a.score).slice(0, 3);
  });
  return { hits: hits.sort((a, b) => b.score - a.score).slice(0, 12), wanted };
}

// The words to mark in a text: what was typed, and for a word that is not there, those that mean the same.
const found = (text, wanted) => wanted.flatMap(([word, ...same]) => (strength(text.toLowerCase(), word) ? [word] : same));

// A text with the words of the search marked in it
function marked(element, text, wanted) {
  const words = found(text, wanted);
  let from = 0;
  if (words.length) {
    const any = [...words].sort((a, b) => b.length - a.length).map(safe).join('|');
    for (const match of text.matchAll(new RegExp(`${START}(?:${any})`, 'giu'))) {
      element.append(text.slice(from, match.index), make('mark', '', match[0]));
      from = match.index + match[0].length;
    }
  }
  element.append(text.slice(from));
  return element;
}

// A piece of a long text around the first word that was found
function piece(text, wanted) {
  if (text.length < 150) return text;
  const at = text.toLowerCase().search(new RegExp(`${START}(?:${found(text, wanted).map(safe).join('|')})`, 'u'));
  const from = at < 60 ? 0 : text.indexOf(' ', at - 45) + 1;
  const to = from + 140 < text.length ? text.lastIndexOf(' ', from + 140) : text.length;
  return (from ? '... ' : '') + text.slice(from, to) + (to < text.length ? ' ...' : '');
}

let ready; // the promise of the index
let wired = false;
export function start(box) {
  const [input, list, status] = ['input', '.docs-hits', '[role="status"]'].map((query) => box.querySelector(query));
  const options = () => [...list.querySelectorAll('[role="option"]')];
  let chosen = 0;

  function choose(to, scroll) {
    const hits = options();
    input.removeAttribute('aria-activedescendant');
    if (!hits.length) return;
    chosen = (to + hits.length) % hits.length;
    hits.forEach((hit, i) => hit.setAttribute('aria-selected', String(i === chosen)));
    input.setAttribute('aria-activedescendant', hits[chosen].id);
    if (scroll) hits[chosen].scrollIntoView({ block: 'nearest' });
  }

  function option({ page, id, heading, text }, i, wanted) {
    const hit = make('a');
    Object.assign(hit, { id: `docs-hit-${i}`, href: page.url + (id ? `#${id}` : ''), tabIndex: -1 });
    hit.setAttribute('role', 'option');
    const name = make('b');
    name.append(marked(make('span'), heading || page.title, wanted));
    if (heading) name.append(make('small', '', page.title));
    hit.append(name);
    if (text) hit.append(marked(make('span'), piece(text, wanted), wanted));
    return hit;
  }

  // Nothing found is no dead end: three ways on
  function nothing(asked) {
    const none = make('p', 'docs-none', `Nothing found for "${asked}". Try one other word, or go on here: `);
    const ways = [['/docs', 'All pages'], ['/docs/troubleshooting', 'Fix a problem'], ['https://github.com/hazemdawahi/lunafold/issues', 'Ask on GitHub']];
    ways.forEach(([href, name], i) => none.append(i ? ', ' : '', Object.assign(make('a', '', name), { href })));
    none.append('.');
    return none;
  }

  function draw() {
    if (!docs) return;
    // Before the first letter: every page, in the order of the map
    const asked = /[\p{L}\p{N}]/u.test(input.value);
    const { hits, wanted } = asked ? search(input.value) : { hits: docs.map((page) => ({ page, id: '', heading: '', text: '' })), wanted: [] };
    list.replaceChildren(...hits.map((hit, i) => option(hit, i, wanted)));
    if (!hits.length) list.append(nothing(input.value.trim()));
    status.textContent = asked ? `${hits.length} results` : '';
    list.scrollTop = 0;
    choose(0);
  }

  if (!wired) {
    wired = true;
    input.addEventListener('input', draw);
    input.addEventListener('keydown', (event) => {
      const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
      const hit = options()[chosen];
      if (event.isComposing || !hit || (!step && event.key !== 'Enter')) return;
      event.preventDefault();
      if (step) choose(chosen + step, true);
      else if (event.metaKey || event.ctrlKey) window.open(hit.href);
      else hit.click();
    });
    list.addEventListener('pointermove', (event) => {
      const to = options().indexOf(event.target.closest('[role="option"]'));
      if (to >= 0 && to !== chosen) choose(to);
    });
    // A result on the page you are on: the page is there already, so the box only closes.
    list.addEventListener('click', (event) => { if (event.target.closest('a')?.pathname === location.pathname) box.close(); });
  }
  ready ??= load().catch((error) => { ready = undefined; throw error; });
  return ready.then(draw);
}
