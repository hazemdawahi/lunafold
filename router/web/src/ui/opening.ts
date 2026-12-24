// The opening of the app: the calm ground and the moon of index.html, there before any script runs (styles.css has their
// look). It stays while the page waits for the hub (auth/Splash.tsx) and ends when a screen stands. A screen with a moon of
// its own gets it from here: the moon goes from the middle of the window to its place, and the rest of the screen fades in
// around it. Over a screen without one the opening fades. A start that is over before the moon shows just shows the screen.

import { lessMotion, motionMs } from "./motion.ts";

let holds = 0;

/** For the screen that only waits: while it shows, the opening stays. Gives back what lets it go. */
export function holdOpening(): () => void {
  holds++;
  return () => {
    holds--;
    // The screen that takes its place is in the page by then, and nobody has seen it yet.
    queueMicrotask(endOpening);
  };
}

const still = () => document.visibilityState !== "visible" || lessMotion();
const seen = (el: Element | null) => el !== null && Number(getComputedStyle(el).opacity) > 0;

/** The moon of the first screen comes from where the opening's stands, and the light goes on over it to its end. */
function land(moon: Element, place: HTMLElement): void {
  const root = document.documentElement;
  const [from, to] = [moon.getBoundingClientRect(), place.getBoundingClientRect()];
  const x = from.x + from.width / 2 - to.x - to.width / 2;
  const y = from.y + from.height / 2 - to.y - to.height / 2;
  const dark = getComputedStyle(moon.querySelector(".lf-shade")!, "::before").transform;
  const shade = place.appendChild(Object.assign(document.createElement("i"), { className: "lf-shade" }));
  shade.animate([{ transform: dark }, { transform: "translateX(-108%)" }], { pseudoElement: "::before", duration: motionMs("--motion-sheet-in"), easing: "ease-out" });
  // The parts around the moon fade in by themselves: the screen as a whole does not (index.css), or the moon would too.
  place.closest<HTMLElement>('[data-slot="screen"]')?.style.setProperty("animation", "none");
  root.dataset.landing = "";
  const done = () => {
    shade.remove();
    delete root.dataset.landing;
  };
  place.animate([{ transform: `translate(${x}px, ${y}px) scale(${from.width / to.width})` }, { transform: "none" }], { duration: motionMs("--motion-moon"), easing: "cubic-bezier(0.32, 0, 0.16, 1)" }).finished.then(done, done);
}

/** Called once the first screen is in the page, before it is painted. */
export function endOpening(): void {
  const opening = document.getElementById("opening");
  if (!opening || holds > 0 || opening.dataset.leaving !== undefined) return;
  const moon = opening.querySelector(".lf-moon");
  if (!moon || still() || typeof opening.animate !== "function") return opening.remove();
  const place = [...document.querySelectorAll<HTMLElement>('#app [data-slot="moon"]')].find((el) => el.getClientRects().length > 0);
  if (place) {
    if (seen(moon)) land(moon, place);
    // The ground behind the screen is the same: taking this one away changes nothing.
    return opening.remove();
  }
  if (!seen(moon)) return opening.remove();
  opening.dataset.leaving = "";
  setTimeout(() => opening.remove(), motionMs("--motion-enter"));
}
