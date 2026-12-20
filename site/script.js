// What the script adds. Without it everything is still on the page: the handoff drawing plays once as the page
// loads, and the copy buttons are hidden.
// 1. A thin line under the header shows how far down the page you are.
// 2. Each command has a button that copies it.
// 3. Blocks come into place as they scroll into view.
// 4. The handoff drawing plays once when it comes into view. One button pauses it, plays it on, or plays it again.
(function () {
  var root = document.documentElement;
  var watch = 'IntersectionObserver' in window;

  function progress() {
    var max = root.scrollHeight - window.innerHeight;
    root.style.setProperty('--p', max > 0 ? Math.min(1, window.scrollY / max).toFixed(4) : '0');
  }
  window.addEventListener('scroll', progress, { passive: true });
  window.addEventListener('resize', progress);
  progress();

  // Each button holds the word "Copy", then a hidden name of its command for screen readers. Where the browser
  // has no clipboard to write to, the buttons are taken away rather than left doing nothing.
  var said = document.getElementById('copied');
  document.querySelectorAll('[data-copy]').forEach(function (button) {
    if (!navigator.clipboard) {
      button.hidden = true;
      return;
    }
    var word = button.firstChild;
    button.addEventListener('click', function () {
      var command = button.getAttribute('data-copy');
      navigator.clipboard.writeText(command).then(function () {
        word.nodeValue = 'Copied';
        if (said) said.textContent = 'Copied: ' + command;
        setTimeout(function () { word.nodeValue = 'Copy'; }, 1600);
      });
    });
  });

  var items = document.querySelectorAll('.reveal');
  if (watch) {
    var seen = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (entry.isIntersecting) {
          entry.target.classList.add('in');
          seen.unobserve(entry.target);
        }
      });
    }, { rootMargin: '0px 0px -8% 0px', threshold: 0.06 });
    items.forEach(function (el) { seen.observe(el); });
  } else {
    items.forEach(function (el) { el.classList.add('in'); });
  }

  // The handoff. Its animations wait at their first frame (styles.css pauses them until data-state is
  // "playing"), run once, and hold their last frame. With motion turned off they never run, and the drawing
  // stands still at its telling moment, so there is nothing to play.
  var handoff = document.querySelector('.handoff');
  var scene = handoff && handoff.querySelector('.scene');
  var button = handoff && handoff.querySelector('.replay');
  var lid = handoff && handoff.querySelector('.lid');
  var still = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  if (!scene || !button || !lid || still) return;

  var words = { ready: 'Play', playing: 'Pause', paused: 'Play', done: 'Replay' };
  var label = button.querySelector('span');
  function set(state) {
    handoff.setAttribute('data-state', state);
    label.textContent = words[state];
  }
  function play() {
    if (handoff.getAttribute('data-state') === 'done') {
      // Drop the finished animations, let the browser see that, then start them again from their first frame.
      handoff.classList.add('reset');
      void handoff.offsetWidth;
      handoff.classList.remove('reset');
    }
    set('playing');
  }

  button.hidden = false;
  set('ready');
  button.addEventListener('click', function () {
    if (handoff.getAttribute('data-state') === 'playing') set('paused');
    else play();
  });
  lid.addEventListener('animationend', function (event) {
    if (event.target === lid) set('done');
  });

  if (watch) {
    var view = new IntersectionObserver(function (entries) {
      if (entries[0].isIntersecting && handoff.getAttribute('data-state') === 'ready') {
        view.disconnect();
        play();
      }
    }, { threshold: 0.5 });
    view.observe(scene);
  } else {
    play();
  }
})();
