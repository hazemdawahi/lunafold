// The page around the app: which of the three things comes next, and the laptop's lid. The app in the frame has the same
// address and gives `lunafoldDemo` (demo/world.ts).
const frame = document.querySelector("iframe");
const lid = document.getElementById("lid");
const said = document.querySelector("[role=status]");
const steps = ["answer", "close", "continue", "done"].map((id) => document.getElementById(id));
let demo, closed;

function show(now) {
  const at = steps.findIndex((step) => step.id === now.step);
  const next = closed !== undefined && !steps[at].hasAttribute("aria-current");
  closed = now.closed;
  lid.classList.toggle("closed", closed);
  lid.lastElementChild.textContent = closed ? "Open your laptop" : "Close your laptop";
  steps.forEach((step, i) => {
    step.classList.toggle("past", i < at);
    if (i === at) step.setAttribute("aria-current", "step");
    else step.removeAttribute("aria-current");
  });
  // Said to a screen reader when the next thing comes, not when the page opens.
  if (next) said.textContent = steps[at].textContent.replace(/\s+/g, " ").trim();
}

// The app's page can be there before this script, and it loads again after "Start over".
function plug() {
  const now = frame.contentWindow.lunafoldDemo;
  if (!now || now === demo) return;
  demo = now;
  demo.onChange(show);
  lid.disabled = false;
}
frame.addEventListener("load", plug);
plug();

lid.addEventListener("click", () => demo.lid(!closed));
document.getElementById("again").addEventListener("click", () => demo?.again());
