/* Generated from tools/docs/docs.js by tools/docs/build.mjs. Edit that file, then rebuild. */
// Docs pages: the copy buttons, and the list of pages that folds away on a narrow screen.
// Without this script every page still reads and links. Only copying needs it.
(function () {
  // Puts text on the clipboard. `text` is a string or a promise of one.
  function write(text) {
    var ready = Promise.resolve(text);
    function plain() {
      return ready.then(function (t) {
        if (navigator.clipboard && navigator.clipboard.writeText) return navigator.clipboard.writeText(t);
        var area = document.createElement('textarea');
        area.value = t;
        document.body.appendChild(area);
        area.select();
        document.execCommand('copy');
        area.remove();
      });
    }
    if (!(navigator.clipboard && navigator.clipboard.write && window.ClipboardItem)) return plain();
    try {
      // Given as a promise, so that Safari still counts the click when the text is fetched first.
      var blob = ready.then(function (t) { return new Blob([t], { type: 'text/plain' }); });
      return navigator.clipboard.write([new ClipboardItem({ 'text/plain': blob })]).catch(plain);
    } catch (e) {
      return plain();
    }
  }

  function onCopy(button, text) {
    var label = button.textContent;
    button.addEventListener('click', function () {
      write(text()).then(
        function () { button.textContent = 'copied'; },
        function () { button.textContent = 'copy failed'; }
      ).then(function () {
        setTimeout(function () { button.textContent = label; }, 1400);
      });
    });
  }

  // A code block: copy its text.
  document.querySelectorAll('.docs-code').forEach(function (block) {
    var button = block.querySelector('.docs-copy');
    var code = block.querySelector('pre');
    if (button && code) onCopy(button, function () { return code.textContent.replace(/\n$/, ''); });
  });

  // The page: copy its Markdown version.
  document.querySelectorAll('[data-copy-url]').forEach(function (button) {
    onCopy(button, function () {
      return fetch(button.getAttribute('data-copy-url')).then(function (res) {
        if (!res.ok) throw new Error(String(res.status));
        return res.text();
      });
    });
  });

  // The list of pages is open beside the page on a wide screen and folded under the header on a narrow one.
  var pages = document.getElementById('docs-pages');
  if (!pages || !window.matchMedia) return;
  // The same width as in docs.css and template.html: below it the text column would be too narrow for a table.
  var narrow = window.matchMedia('(max-width: 983px)');
  narrow.addEventListener('change', function () { pages.open = !narrow.matches; });
  document.addEventListener('click', function (event) {
    if (narrow.matches && pages.open && !pages.contains(event.target)) pages.open = false;
  });
  document.addEventListener('keydown', function (event) {
    if (event.key !== 'Escape' || !narrow.matches || !pages.open) return;
    // The focus goes back to the bar, so that it is not left inside the folded list.
    var inside = pages.contains(document.activeElement);
    pages.open = false;
    if (inside) pages.querySelector('summary').focus();
  });
})();
