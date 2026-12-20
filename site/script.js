// Four small things: sections come into place when they scroll into view, a thin line under the header shows
// how far down the page you are, each command in the setup table can be copied, and the picture beside the
// five steps changes with the step you are reading. Without this script everything is simply visible.
(function () {
  var root = document.documentElement;

  function progress() {
    var max = root.scrollHeight - window.innerHeight;
    root.style.setProperty('--p', max > 0 ? (window.scrollY / max).toFixed(4) : '0');
  }
  window.addEventListener('scroll', progress, { passive: true });
  window.addEventListener('resize', progress);
  progress();

  // The setup table: the button after each command copies that command. Where the browser has no clipboard
  // to write to, the buttons are taken away rather than left doing nothing.
  document.querySelectorAll('.qs-copy').forEach(function (button) {
    if (!navigator.clipboard) {
      button.hidden = true;
      return;
    }
    button.addEventListener('click', function () {
      var command = button.parentNode.querySelector('code');
      navigator.clipboard.writeText(command.textContent).then(function () {
        button.textContent = 'copied';
        setTimeout(function () { button.textContent = 'copy'; }, 1400);
      });
    });
  });

  var items = document.querySelectorAll('.reveal');
  var steps = document.querySelectorAll('.story-steps > li');
  var stage = document.querySelector('.stage');
  var panes = stage ? stage.querySelectorAll('.pane') : [];
  var watch = 'IntersectionObserver' in window;

  if (watch) {
    var seen = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (entry.isIntersecting) {
          entry.target.classList.add('in');
          seen.unobserve(entry.target);
        }
      });
    }, { rootMargin: '0px 0px -8% 0px', threshold: 0.1 });
    items.forEach(function (el) { seen.observe(el); });
  } else {
    items.forEach(function (el) { el.classList.add('in'); });
    steps.forEach(function (el) { el.classList.add('on'); });
  }

  // On a phone, upright or turned sideways, there is no room to pin the picture, so each pane moves under the
  // step it belongs to. On a wider screen the panes are in the pinned plate, and the step that crosses the
  // middle of the screen becomes the current one. A phone can turn at any moment, so this runs again then.
  // styles.css uses the same query.
  var phone = window.matchMedia('(max-width: 760px), (max-height: 500px)');
  var current = null;

  function arrange() {
    if (!stage) return;
    panes.forEach(function (pane) {
      var step = document.querySelector('.story-steps > li[data-step="' + pane.getAttribute('data-pane') + '"]');
      var home = phone.matches && step ? step : stage;
      if (pane.parentNode !== home) home.appendChild(pane);
    });
    if (!watch || !steps.length) return;
    if (phone.matches) {
      if (current) current.disconnect();
      current = null;
    } else if (!current) {
      // The steps in the middle band of the screen, in the order they came in. The last one to come in is the
      // current step; when it leaves, the one still there takes over.
      var middle = [];
      current = new IntersectionObserver(function (entries) {
        entries.forEach(function (entry) {
          var at = middle.indexOf(entry.target);
          if (entry.isIntersecting && at < 0) middle.push(entry.target);
          if (!entry.isIntersecting && at >= 0) middle.splice(at, 1);
        });
        var step = middle[middle.length - 1];
        if (!step) return;
        steps.forEach(function (el) { el.classList.toggle('on', el === step); });
        stage.setAttribute('data-step', step.getAttribute('data-step'));
      }, { rootMargin: '-46% 0px -46% 0px', threshold: 0 });
      steps.forEach(function (el) { current.observe(el); });
    }
  }
  arrange();
  if (phone.addEventListener) phone.addEventListener('change', arrange);
  else if (phone.addListener) phone.addListener(arrange);   // Safari before 14
})();
