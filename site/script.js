// Three small things: sections animate in when they scroll into view, a thin line under the header shows how
// far down the page you are, and the picture beside the five steps changes with the step you are reading.
// Without this script everything is simply visible.
(function () {
  var root = document.documentElement;

  function progress() {
    var max = root.scrollHeight - window.innerHeight;
    root.style.setProperty('--p', max > 0 ? (window.scrollY / max).toFixed(4) : '0');
  }
  window.addEventListener('scroll', progress, { passive: true });
  window.addEventListener('resize', progress);
  progress();

  // The setup box: pick a machine, see its one command, copy it.
  var tabs = document.querySelectorAll('.qs-tab');
  var panels = document.querySelectorAll('.qs-panel');
  tabs.forEach(function (tab) {
    tab.addEventListener('click', function () {
      tabs.forEach(function (t) { t.classList.toggle('on', t === tab); });
      panels.forEach(function (p) { p.hidden = p.getAttribute('data-panel') !== tab.getAttribute('data-tab'); });
    });
  });
  var copy = document.querySelector('.qs-copy');
  if (copy && navigator.clipboard) {
    copy.addEventListener('click', function () {
      var open = document.querySelector('.qs-panel:not([hidden]) code');
      if (!open) return;
      navigator.clipboard.writeText(open.textContent).then(function () {
        copy.textContent = 'copied';
        setTimeout(function () { copy.textContent = 'copy'; }, 1400);
      });
    });
  }

  var items = document.querySelectorAll('.reveal');
  var steps = document.querySelectorAll('.story-steps > li');
  var stage = document.querySelector('.stage');

  // On a phone there is no room to pin the picture, so each pane moves under the step it belongs to.
  var small = window.matchMedia('(max-width: 760px)').matches;
  if (stage && small) {
    stage.querySelectorAll('.pane').forEach(function (pane) {
      var step = document.querySelector('.story-steps > li[data-step="' + pane.getAttribute('data-pane') + '"]');
      if (step) step.appendChild(pane);
    });
  }

  if (!('IntersectionObserver' in window)) {
    items.forEach(function (el) { el.classList.add('in'); });
    steps.forEach(function (el) { el.classList.add('on'); });
    return;
  }

  var seen = new IntersectionObserver(function (entries) {
    entries.forEach(function (entry) {
      if (entry.isIntersecting) {
        entry.target.classList.add('in');
        seen.unobserve(entry.target);
      }
    });
  }, { rootMargin: '0px 0px -8% 0px', threshold: 0.1 });
  items.forEach(function (el) { seen.observe(el); });

  // On a wide screen the step that crosses the middle of the screen becomes the current one.
  if (stage && steps.length && !small) {
    var current = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (!entry.isIntersecting) return;
        steps.forEach(function (el) { el.classList.toggle('on', el === entry.target); });
        stage.setAttribute('data-step', entry.target.getAttribute('data-step'));
      });
    }, { rootMargin: '-46% 0px -46% 0px', threshold: 0 });
    steps.forEach(function (el) { current.observe(el); });
  }
})();
