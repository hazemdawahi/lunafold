// Three small things: sections animate in when they scroll into view, a thin line under the header shows how
// far down the page you are, and the "same context on every device" picture follows the step you are reading.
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

  var items = document.querySelectorAll('.reveal');
  var steps = document.querySelectorAll('.story-steps li');
  var hub = document.querySelector('.hub');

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

  // The step that crosses a thin band of the screen becomes the current one. On phones the picture sticks to
  // the top, so the band sits lower.
  if (hub && steps.length) {
    var small = window.matchMedia('(max-width: 760px)').matches;
    var band = small ? '-62% 0px -28% 0px' : '-46% 0px -46% 0px';
    var current = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (!entry.isIntersecting) return;
        steps.forEach(function (el) { el.classList.toggle('on', el === entry.target); });
        hub.setAttribute('data-step', entry.target.getAttribute('data-step'));
      });
    }, { rootMargin: band, threshold: 0 });
    steps.forEach(function (el) { current.observe(el); });
  }
})();
