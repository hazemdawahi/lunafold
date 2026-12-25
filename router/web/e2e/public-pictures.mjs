// Takes every public picture of the app: the website's, the README's, the guide's, and the one that a link to the site
// shows. All of them are real screens with the sample projects of mock/picture.ts. In router/web:
//   npm run build && node e2e/public-pictures.mjs [--to <folder>] [part of a file's name ...]
// Without names it takes all of them, into this repository. It starts the mock hub itself (LF_MOCK_PORT, 18510).
// Take them again when the look of the app changes, and look at each one before you use it. `make docs` then copies the
// guide's into the website.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { chromium, devices } from "@playwright/test";
import { NS } from "./mock/ids.ts";
import { PICTURE } from "./mock/picture.ts";

const web = resolve(import.meta.dirname, "..");
const names = process.argv.slice(2);
const to = names[0] === "--to" ? resolve(names.splice(0, 2)[1]) : resolve(web, "../..");
const port = process.env.LF_MOCK_PORT ?? "18510";
const base = `http://localhost:${port}`;
/** The website as it is in the repository: its letters and its own terminal are in two of the pictures. */
const site = "http://site.invalid";

/** No public picture says these: a provider's address, or a machine of the tests. */
const NEVER = /\.io\b|build-box/i;

// The screens: the moment of the scene, the way there, and words that must stand on it. When the app says something else
// one day, there is an error here and no wrong picture.

const SCREENS = {
  /** Codex trains the model on gpu-box. */
  session: { moment: "work", go: (p) => p.open(`#/s/${PICTURE.train}`), says: ["gpu-box has 80 GB", "python train.py"] },
  /** The same, two hours later: the training has ended, and the model is there. */
  finished: { moment: "done", go: (p) => p.open(`#/s/${PICTURE.train}`), says: ["The training is done.", "model.pt"] },
  /** The three machines, each with its work. */
  machines: { moment: "work", go: (p) => p.open("#/machines"), says: ["MacBook Air", "RTX 4090", "H100", "Prepare the test data"] },
  /** Claude wants to commit. From Home, as a person comes: a question's code is there by then, and no shape stands first. */
  ask: {
    moment: "ask",
    go: async (p) => {
      await p.open("#/");
      await p.open(`#/s/${PICTURE.page}`);
    },
    says: ["All 24 tests pass.", 'git commit -am "Show the first result"', "on MacBook Air?"],
  },
  /** What it changed, and the tests. */
  changes: {
    moment: "ask",
    go: async (p) => {
      await SCREENS.ask.go(p);
      await p.scrollTo("The first result is missing. Fix it.", p.y);
    },
    says: ["The first result is missing. Fix it.", "It skips the first one.", "All 24 tests pass."],
  },
  /** The demo gets ready on a machine that never had it. */
  ready: { moment: "ready", go: (p) => p.open(`#/s/${PICTURE.ready}`), says: ["demo is ready", "Node 22, packages (npm), Postgres"] },
  pickMachine: {
    moment: "work",
    go: async (p) => {
      await SCREENS.session.go(p);
      await p.press(p.page.getByRole("button", { name: /^Machine: / }));
    },
    says: ["MacBook Air", "RTX 4090", "H100"],
  },
  newSession: {
    moment: "ask",
    go: async (p) => {
      // Home first: from the session that waits there, the page knows which model the last one had.
      await p.open("#/");
      await p.page.evaluate((at) => void (location.hash = at), `#/p/${NS}?root=demo`);
      await p.settle();
      await p.press(p.page.getByRole("button", { name: "New session" }));
      await p.page.getByRole("textbox").last().fill("Build the demo page.");
      // A phone would show its keyboard while the words have the focus.
      if (p.phone) await p.page.evaluate(() => document.activeElement?.blur());
      await p.settle();
    },
    says: ["What would you like to build?", "Opus 5.6", "MacBook Air", "Start"],
  },
  pickAgent: {
    moment: "ask",
    go: async (p) => {
      await SCREENS.newSession.go(p);
      await p.press(p.page.getByRole("button", { name: /^Agent/ }).last());
    },
    says: ["Claude", "Codex", "OpenCode", "Antigravity"],
  },
};

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

/** What moves stands still at a good moment: the gold line in the middle, everything else where it begins or ends. */
function holdStill() {
  for (const a of document.getAnimations()) {
    const { duration, iterations } = a.effect.getComputedTiming();
    if (iterations !== Infinity) a.finish();
    else {
      a.pause();
      a.currentTime = a.animationName === "lf-along" ? duration * 0.46 : 0;
    }
  }
}

/** A screen of the app, or the part of it from `top` on that is `tall` pixels high. A part of a pixel is no pixel. */
async function screen(browser, { of, size: [width, height], top = 0, tall = height - top, y, density }, format) {
  const { moment, go, says } = SCREENS[of];
  const phone = width < 768;
  const { defaultBrowserType: _, ...pixel } = devices["Pixel 7"];
  const context = await browser.newContext({ ...(phone ? pixel : {}), viewport: { width, height }, deviceScaleFactor: density, colorScheme: "dark", locale: "en-US", serviceWorkers: "block" });
  try {
    const mock = async (path, data = {}) => {
      const answer = await context.request.post(`${base}/__mock/${path}`, { data });
      if (!answer.ok()) throw new Error(`${path}: ${answer.status()} ${await answer.text()}`);
      return answer.json();
    };
    await mock("reset");
    await mock("picture", { moment });
    const cookie = await mock("login");
    await context.addCookies([{ name: cookie.name, value: cookie.value, url: base, httpOnly: true, sameSite: "Strict" }]);
    const page = await context.newPage();
    const settle = async () => {
      await page.evaluate(() => document.fonts.ready);
      await sleep(1200);
    };
    await go({
      page,
      phone,
      y,
      settle,
      open: async (at) => {
        await page.goto(`${base}/${at}`);
        await settle();
      },
      press: async (what) => {
        if (phone) await what.first().tap();
        else {
          await what.first().click();
          // Nothing lights up under a pointer that nobody sees.
          await page.mouse.move(width - 2, height - 2);
        }
        await settle();
      },
      /** Scrolls until these words begin at `y`. */
      scrollTo: async (words, y) => {
        await page.getByText(words).last().evaluate((at, y) => {
          let box = at.parentElement;
          while (box && !(box.scrollHeight > box.clientHeight + 20 && /auto|scroll/.test(getComputedStyle(box).overflowY))) box = box.parentElement;
          const range = document.createRange();
          range.selectNodeContents(at);
          if (box) box.scrollTop += range.getBoundingClientRect().top - y;
        }, y - 10);
        await settle();
      },
    });
    for (const words of says) await page.getByText(words).last().waitFor({ timeout: 5000 });
    const never = NEVER.exec(await page.evaluate(() => document.body.innerText));
    if (never) throw new Error(`it says "${never[0]}"`);
    await page.evaluate(holdStill);
    return await page.screenshot({ ...format, clip: { x: 0, y: top, width, height: tall } });
  } finally {
    await context.close();
  }
}

/** A page of our own with the website's files behind it, as a picture. `open` is a path of the site, or the page itself. */
async function drawn(browser, { size: [width, height], density, open, css = "", of }, format) {
  const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: density });
  try {
    await page.route(`${site}/**`, (route) => {
      const { pathname } = new URL(route.request().url());
      if (pathname === "/-") return route.fulfill({ contentType: "text/html", body: open });
      const path = join(to, "site", pathname === "/" ? "index.html" : pathname);
      return existsSync(path) ? route.fulfill({ path }) : route.abort();
    });
    await page.goto(`${site}${open.startsWith("/") ? open : "/-"}`);
    if (css) await page.addStyleTag({ content: css });
    await page.evaluate(() => document.fonts.ready);
    await sleep(300);
    return await page.locator(of).screenshot({ ...format, omitBackground: true });
  } finally {
    await page.close();
  }
}

// The app on a computer with a phone in front of it, as on the website's first screen. Each of the two is shot at the
// very size it has in the picture: nothing is made smaller, so the words are sharp.

const inline = (bytes) => `data:image/png;base64,${bytes.toString("base64")}`;
const FRAMES = `
  * { box-sizing: border-box; margin: 0; }
  body { background: transparent; }
  main { position: relative; overflow: hidden; background: #0a0814; color: #f1eefa; }
  img { display: block; width: 100%; }
  .window, .phone { position: absolute; }
  .window { overflow: hidden; border: 1px solid rgb(236 230 255 / 0.2); border-radius: 14px; box-shadow: 0 30px 80px rgb(0 0 0 / 0.55); }
  .window i { display: block; height: 26px; background: radial-gradient(circle at 17px 13px, #51447a 4.4px, transparent 5px), radial-gradient(circle at 33px 13px, #51447a 4.4px, transparent 5px), radial-gradient(circle at 49px 13px, #51447a 4.4px, transparent 5px), #181229; }
  .phone { padding: 6px; border: 1px solid rgb(236 230 255 / 0.34); border-radius: 32px; background: #07050f; box-shadow: 0 24px 70px rgb(0 0 0 / 0.7); }
  .phone img { border-radius: 25px; }`;

/** `width` is the one it has in the picture, without its frame. */
const shown = ({ width, ...it }, density) => ({ ...it, density: (width / it.size[0]) * density });
const at = ({ x, y, width }, frame) => `left: ${x}px; top: ${y}px; width: ${width + 2 * frame}px`;
const windowOf = (w, bytes) => `<div class="window" style="${at(w, 1)}"><i></i><img src="${inline(bytes)}" alt=""></div>`;
const phoneOf = (p, bytes) => `<div class="phone" style="${at(p, 7)}"><img src="${inline(bytes)}" alt=""></div>`;

const README = {
  /** Agent, Machine and Model stand free, and so do the first words. */
  wide: { size: [838, 564], window: { of: "session", size: [1024, 640], x: 20, y: 20, width: 740 }, phone: { of: "machines", size: [340, 600], x: 604, y: 176, width: 200 } },
  /** For a phone: the three machines at work, large enough to read. The first command follows soon. */
  narrow: { size: [358, 306], phone: { of: "machines", size: [340, 600], x: 22, y: 20, width: 300 } },
};
const LINK = { size: [1200, 630], window: { of: "session", size: [1090, 684], x: 56, y: 224, width: 846 }, phone: { of: "machines", size: [390, 800], x: 890, y: 252, width: 240 } };
/** The logo, as the website has it. */
function logo() {
  const svg = /<svg viewBox="0 0 425 70"[\s\S]*?<\/svg>/.exec(readFileSync(join(to, "site/index.html"), "utf8"));
  if (!svg) throw new Error("site/index.html has no logo");
  return svg[0];
}

async function framed(browser, { size, window, phone }, density, { css = "", html = "" }, format) {
  const w = window && (await screen(browser, shown(window, density), { type: "png" }));
  const p = await screen(browser, shown(phone, density), { type: "png" });
  const open = `<!doctype html><meta charset="utf-8"><style>${FRAMES} main { width: ${size[0]}px; height: ${size[1]}px; } ${css}</style><main>${html}${w ? windowOf(window, w) : ""}${phoneOf(phone, p)}</main>`;
  return drawn(browser, { size, density, open, of: "main" }, format);
}

// The pictures. `sharp` is for a picture that is seen at half its size, on a screen with twice the pixels.

const webp = (quality) => ({ type: "webp", quality });
const take = (file, it, format = webp(88)) => [file, (browser) => screen(browser, it, format)];
/** The same in two sizes: `<file>.webp` with twice the pixels, `<file>-small.webp` for a screen with plain ones. */
const both = (file, it) => [take(`${file}.webp`, { ...it, density: 2 }), take(`${file}-small.webp`, { ...it, density: 1 }, webp(92))];

/**
 * Each feature: its screen on the website, on a computer and on a phone, and in the README, which shows the phone's on a
 * phone, too. No cut goes through a box, and two pictures that stand beside each other have the same height: ask and
 * changes, machine and agent, ready and machines, and job beside the terminal.
 */
const FEATURES = {
  ask: { site: { of: "ask", size: [588, 1100], top: 520, tall: 404 }, phone: { of: "ask", size: [390, 844], top: 289, tall: 394 }, readme: { of: "ask", size: [440, 760], top: 189, tall: 400 } },
  changes: { site: { of: "changes", size: [588, 820], y: 152, top: 48, tall: 404 }, phone: { of: "changes", size: [390, 844], y: 148, top: 54, tall: 394 }, readme: { of: "changes", size: [440, 760], y: 152, top: 52, tall: 400 } },
  machine: { site: { of: "pickMachine", size: [588, 392] }, phone: { of: "pickMachine", size: [390, 400] }, readme: { of: "pickMachine", size: [440, 400] } },
  agent: { site: { of: "pickAgent", size: [588, 392] }, phone: { of: "pickAgent", size: [390, 400] }, readme: { of: "pickAgent", size: [440, 400] } },
  ready: { site: { of: "ready", size: [588, 510], top: 118 }, phone: { of: "ready", size: [390, 533], top: 133 }, readme: { of: "ready", size: [440, 533], top: 133 } },
  machines: { site: { of: "machines", size: [588, 392] }, phone: { of: "machines", size: [390, 400] }, readme: { of: "machines", size: [440, 400] } },
  job: { site: { of: "finished", size: [588, 510], top: 118 }, phone: { of: "finished", size: [390, 560], top: 124 }, readme: { of: "finished", size: [440, 533], top: 133 } },
};

/** One screen for a page of the guide, where it helps: under 50 KB each. On a phone it is another cut of the same. */
const GUIDE = {
  "how-it-works": { wide: { of: "session", size: [1024, 600] }, narrow: { of: "session", size: [440, 540] } },
  setup: { wide: { of: "newSession", size: [600, 700], tall: 500 }, narrow: { of: "newSession", size: [390, 700], tall: 500 } },
  sessions: { wide: { of: "pickMachine", size: [600, 392] }, narrow: { of: "pickMachine", size: [390, 400] } },
  jobs: { wide: { of: "session", size: [600, 510], top: 118 }, narrow: { of: "session", size: [390, 560], top: 124 } },
  machines: { wide: { of: "machines", size: [600, 700], tall: 318 }, narrow: { of: "machines", size: [390, 700], tall: 318 } },
  agents: { wide: { of: "pickAgent", size: [600, 392] }, narrow: { of: "pickAgent", size: [390, 400] } },
  environments: { wide: { of: "ready", size: [600, 510], top: 118 }, narrow: { of: "ready", size: [390, 533], top: 133 } },
};

/** The website's own terminal, at the size of a card of the README. In the small one a line breaks where it must. */
const terminal = (width, height, font, css = "") => ({ size: [900, 900], density: width > 400 ? 2 : 1.5, open: "/", of: ".term", css: `.term { position: fixed; z-index: 9; inset: 0 auto auto 0; width: ${width}px !important; height: ${height}px !important; aspect-ratio: auto; border: 0 !important; font-size: ${font}px !important; } ${css}` });

const PICTURES = [
  ...both("site/img/session", { of: "session", size: [1090, 684] }),
  ["site/img/phone.webp", (b) => screen(b, { of: "machines", size: [390, 800], density: 2 }, webp(88))],
  ["site/img/phone-small.webp", (b) => screen(b, shown({ of: "machines", size: [390, 800], width: 266 }, 2), webp(88))],
  ...Object.entries(FEATURES).flatMap(([name, { site, phone, readme }]) => [
    ...both(`site/img/${name}`, site),
    take(`site/img/${name}-phone.webp`, { ...phone, density: 2 }),
    take(`docs/brand/readme/${name}.webp`, { ...readme, density: 2 }),
    take(`docs/brand/readme/${name}-narrow.webp`, shown({ ...phone, width: 320 }, 1.5)),
  ]),
  ...Object.entries(GUIDE).flatMap(([name, { wide, narrow }]) => [
    take(`docs/guide/img/${name}.webp`, shown({ ...wide, width: 734 }, 2), webp(80)),
    take(`docs/guide/img/${name}-narrow.webp`, { ...narrow, density: 2 }, webp(80)),
  ]),
  ["docs/brand/readme/add.webp", (b) => drawn(b, terminal(440, 400, 13), webp(90))],
  ["docs/brand/readme/add-narrow.webp", (b) => drawn(b, terminal(320, 358, 12.4, ".term br { display: none; }"), webp(90))],
  ["docs/brand/readme/app.webp", (b) => framed(b, README.wide, 2, { css: "main { border-radius: 16px; }" }, webp(90))],
  ["docs/brand/readme/app-narrow.webp", (b) => framed(b, README.narrow, 3, { css: "main { border-radius: 16px; }" }, webp(88))],
  ["site/og.png", (b) => framed(b, LINK, 1, {
    css: `@font-face { font-family: "Instrument Serif"; src: url(/fonts/InstrumentSerif-Regular.woff2); } h1 { position: absolute; left: 54px; top: 98px; font: 400 82px/1.1 "Instrument Serif"; letter-spacing: -0.015em; white-space: nowrap; } main > svg { position: absolute; left: 56px; top: 42px; height: 34px; }`,
    html: `${logo()}<h1>One workspace. Any agent. Any machine.</h1>`,
  }, { type: "png" })],
];

const answers = () => fetch(`${base}/__mock/health`).then((r) => r.ok, () => false);
if (await answers()) throw new Error(`port ${port} is in use: LF_MOCK_PORT moves this one`);
const wanted = PICTURES.filter(([file]) => names.length === 0 || names.some((n) => file.includes(n)));
if (wanted.length === 0) throw new Error(`no picture has "${names.join('" or "')}" in its name`);
const hub = spawn(process.execPath, [join(web, "e2e/mock/server.ts")], { env: { ...process.env, LF_MOCK_PORT: port }, stdio: ["ignore", "ignore", "inherit"] });
process.on("exit", () => hub.kill());
let browser;
try {
  for (let i = 0; !(await answers()); i++) {
    if (i > 50 || hub.exitCode !== null) throw new Error("the mock hub did not start");
    await sleep(200);
  }
  browser = await chromium.launch();
  for (const [file, shoot] of wanted) {
    const bytes = await shoot(browser).catch((e) => {
      throw new Error(`${file}: ${e.message}`);
    });
    mkdirSync(dirname(join(to, file)), { recursive: true });
    writeFileSync(join(to, file), bytes);
    console.log(`${file}  ${Math.round(bytes.length / 1024)} KB`);
  }
} finally {
  await browser?.close();
}
process.exit();
