// Docs pages: the copy buttons, the mark beside "On this page", a page fetched before it is opened, and the door to the
// search, which is in search.js. Without this script every page still reads, links and opens its list of pages: only
// the search and copying need it. build.mjs leaves out the lines that are only a note like this one.
(() => {
  const all = (query, root = document) => [...root.querySelectorAll(query)];

  // ---------------------------------------------------------------- copying
  // Puts a text on the clipboard. It can be a promise: Safari then still counts the click while the text is fetched.
  async function write(text) {
    if (navigator.clipboard?.write && window.ClipboardItem) {
      try {
        const blob = Promise.resolve(text).then((words) => new Blob([words], { type: 'text/plain' }));
        return await navigator.clipboard.write([new ClipboardItem({ 'text/plain': blob })]);
      } catch { /* the plain way below */ }
    }
    return navigator.clipboard.writeText(await text);
  }

  // A button says for a moment that it copied. One with a picture keeps it, and says it in the words beside it.
  function copies(button, text) {
    const words = button.querySelector('span') ?? button;
    const label = words.textContent;
    let timer;
    button.setAttribute('aria-live', 'polite');
    button.addEventListener('click', async () => {
      let done = true;
      try { await write(text()); } catch { done = false; }
      words.textContent = done ? 'Copied' : 'Not copied';
      button.classList.add('docs-said');
      button.classList.toggle('docs-done', done);
      clearTimeout(timer);
      timer = setTimeout(() => { words.textContent = label; button.classList.remove('docs-said', 'docs-done'); }, 1600);
    });
  }

  // A block: its commands, without the notes between them, which a shell would not understand.
  for (const block of all('.docs-code')) {
    copies(block.querySelector('.docs-copy'), () => {
      const code = block.querySelector('code').cloneNode(true);
      for (const note of all('.docs-note', code)) { note.nextSibling?.deleteData?.(0, 1); note.remove(); }
      return code.textContent.replace(/\n$/, '');
    });
  }
  // A command of one line wraps on a phone. A word with a hyphen, such as -- or gpu-box, then goes to the next line whole.
  for (const code of all('.docs-one code')) {
    if (!code.children.length) code.innerHTML = code.innerHTML.replace(/[^\s<>]*-[^\s<>]*/g, '<span>$&</span>');
  }
  // The box with one command for each kind of machine
  for (const button of all('[data-copy]')) copies(button, () => button.dataset.copy);
  // The page: its Markdown copy.
  for (const button of all('[data-copy-url]')) {
    copies(button, () => fetch(button.dataset.copyUrl).then((answer) => (answer.ok ? answer.text() : Promise.reject(answer.status))));
  }

  // ---------------------------------------------------------------- on this page
  const toc = document.querySelector('.docs-toc ul');
  const marks = all('a', toc);
  const heads = marks.map((link) => document.getElementById(decodeURIComponent(link.hash.slice(1))));
  let current;
  let waiting = false;
  function follow() {
    waiting = false;
    const end = window.scrollY > 0 && window.innerHeight + window.scrollY > document.documentElement.scrollHeight - 8;
    const passed = heads.filter((head) => head.getBoundingClientRect().top < window.innerHeight * 0.3).length;
    const link = marks[end ? marks.length - 1 : Math.max(0, passed - 1)];
    if (link === current) return;
    current?.removeAttribute('aria-current');
    link.setAttribute('aria-current', 'true');
    toc.style.setProperty('--mark', `${link.offsetTop + (link.offsetHeight - 20) / 2}px`);
    current = link;
  }
  if (marks.length) {
    follow();
    const later = () => { if (!waiting) { waiting = true; requestAnimationFrame(follow); } };
    window.addEventListener('scroll', later, { passive: true });
    window.addEventListener('resize', later);
  }

  // ---------------------------------------------------------------- the list of pages
  // The page you are on is in view in the list, beside the page and in the sheet of a phone. Beside the page the list is
  // only as high as what the window shows of it, so that a click never leads to a place below the window.
  const pages = document.getElementById('docs-pages');
  const here = pages.querySelector('[aria-current]');
  const wide = window.matchMedia('(min-width: 984px)');
  let high;
  const fit = () => {
    const room = wide.matches ? `${Math.round(window.innerHeight - Math.max(0, pages.getBoundingClientRect().top))}px` : '';
    if (room !== high) pages.style.maxHeight = high = room;
  };
  const show = () => {
    if (!here) return; // the page of an address that leads nowhere is not in the list
    const over = here.offsetTop + here.offsetHeight + 40 - pages.clientHeight;
    if (over > 0) pages.scrollTop = over + pages.clientHeight / 3;
  };
  const fold = () => { try { pages.hidePopover(); } catch { /* it is not open, or this browser knows no popover */ } };
  fit();
  show();
  window.addEventListener('scroll', fit, { passive: true });
  window.addEventListener('resize', fit);
  pages.addEventListener('toggle', show);
  // Tab goes on behind the list of a phone: then the list closes, so that the reader sees where he is.
  pages.addEventListener('focusout', ({ relatedTarget: to }) => { if (to && !pages.contains(to) && !to.matches('.docs-menu')) fold(); });
  wide.addEventListener('change', () => { fold(); fit(); });

  // ---------------------------------------------------------------- the next page, fetched early
  // Where the browser can't make a page ready by the rules in the page's head: when the pointer, a finger or the
  // keyboard comes to a link. (Safari says it knows the rules, and does nothing with this one.)
  if (!('prerendering' in document)) {
    const fetched = new Set([location.pathname]);
    const early = (event) => {
      const link = event.target.closest?.('a[href^="/docs"]');
      if (!link || link.pathname.endsWith('.md') || fetched.has(link.pathname) || navigator.connection?.saveData) return;
      fetched.add(link.pathname);
      fetch(link.pathname, { priority: 'low' }).catch(() => {});
    };
    for (const kind of ['pointerover', 'touchstart', 'focusin']) document.addEventListener(kind, early, { passive: true });
  }

  // ---------------------------------------------------------------- the search
  // The box opens at once, so that a phone brings up its keyboard. search.js and the index come after it, once. Until they
  // are there the box says so, and when they did not come, the next letter asks for them again.
  const find = document.querySelector('.docs-find');
  let box;
  let failed = false;
  const say = (words) => { box.querySelector('.docs-hits').innerHTML = `<p class="docs-none">${words}</p>`; };
  function load() {
    failed = false;
    if (!box.querySelector('.docs-hits a')) say('Loading ...');
    import('/docs/search.js').then((search) => search.start(box)).catch(() => {
      failed = true;
      say('The search did not load. Check your connection, then type on.');
    });
  }
  function open() {
    if (!box) {
      box = document.createElement('dialog');
      box.className = 'docs-search';
      box.setAttribute('aria-label', 'Search the docs');
      box.innerHTML = `<div class="docs-ask">${find.querySelector('svg').outerHTML}<input type="text" role="combobox" placeholder="Search the docs"
        aria-label="Search the docs" aria-controls="docs-hits" aria-expanded="true" aria-autocomplete="list" autocomplete="off" autocapitalize="off"
        spellcheck="false" enterkeyhint="go"><button type="button">Close</button></div><div class="docs-hits" id="docs-hits" role="listbox" aria-label="Results"></div>
        <p class="docs-quiet" role="status"></p><p class="docs-keys"><span><kbd>&uarr; &darr;</kbd>choose</span><span><kbd>Enter</kbd>open</span><span><kbd>Esc</kbd>close</span></p>`;
      box.querySelector('button').addEventListener('click', () => box.close());
      box.addEventListener('click', (event) => { if (event.target === box) box.close(); });
      // On a phone the keyboard goes when a finger moves the results, or it would lie over the last of them.
      box.querySelector('.docs-hits').addEventListener('touchmove', () => box.querySelector('input').blur(), { passive: true });
      box.querySelector('input').addEventListener('input', () => { if (failed) load(); });
      // Safari leaves the focus in the closed box, and the next "/" would be typed into it. The event comes a moment
      // late: by then the box can be open again.
      box.addEventListener('close', () => { if (!box.open && box.contains(document.activeElement)) document.activeElement.blur(); });
      window.addEventListener('pagehide', () => box.close());
      document.body.append(box);
    }
    if (box.open) return;
    fold();
    box.showModal();
    box.querySelector('input').select();
    load();
  }
  for (const button of all('.docs-find, .docs-look')) button.addEventListener('click', open);
  document.addEventListener('keydown', (event) => {
    const typing = event.target.closest?.('input, textarea, select, [contenteditable]');
    const slash = event.key === '/' && !event.metaKey && !event.ctrlKey && !event.altKey && !typing;
    if (!slash && !(event.key?.toLowerCase() === 'k' && (event.metaKey || event.ctrlKey))) return;
    event.preventDefault();
    open();
  });
})();
