# Working on Lunafold: for coding agents

Lunafold keeps one folder the same on all of a person's computers and servers, both ways, with or without Git, and runs
commands on any of them, from the terminal (`lunafold run`) or through MCP. The repository holds one Go program
(`lunafold`: the daemon on a computer, the runner on a server, and the command line), the hub (a Cloudflare Worker in
the user's own account, which serves a small web page), the setup program (the npm package `lunafold`) and the server
image. The code on `main` is an early version for Macs, Linux computers and Windows PCs (0.1.3, built from source). The
owner's plan for the launch in early 2027 is private: it lives only on the owner's computer, never in this repository.
Until then the package on npm (0.0.1) only holds the name: its command prints a notice and changes nothing. This file is
for an agent that changes the repository. To help a person use Lunafold, read `docs/guide/for-coding-agents.md` instead.

The repository also holds code that the launch does not use, such as sessions of its own, conversations and settings of
agents, WebDAV, ports, and starting and stopping servers. That code and its tests stay where they are. No text for users
mentions it as something that Lunafold does ("Writing rules for docs" below).

## Layout

| Path | What is in it |
| --- | --- |
| `app/` | Go module: `cmd/lunafold`, `cmd/fake-acp-agent`, and in `internal/` the packages `sync`, `jobs` (commands that go on without what started them, and starts on another machine), `data` (big files, straight between a computer and a server), `copies` (own copies of a project: an engine and a command, no session uses it), `agentstate`, `agents/claude`, `agents/codex` (not switched on), `envfile`, `runtime`, `proc` and `ownfile` (other programs and Lunafold's own files, on each system) and `contract` (wire types, seams, defaults) |
| `router/` | The hub: Worker and Durable Object. WebDAV is in `router/src/webdav/`, the web app in `router/web/` |
| `providers/` | Machine providers: your own server, a local one for tests, and Fly.io, which is being switched off |
| `machine/`, `deploy/` | The server image, `compose.yaml` and the installer `install.sh` |
| `setup/` | The npm package `lunafold`: it sets up a computer, adds a server and uninstalls |
| `contracts/` | The specification: one Markdown file per topic, `schema/`, `examples/`, `ts/` and `DECISIONS.md` |
| `e2e/` | The end to end harness (`src/`, `test/`), the chaos suite (`chaos/`, and the storm in `stress/`), a hub that lies (`hostile/`), ordinary files without Git (`ordinary/`), the lanes of the nightly run (`lanes/`), one day of a PC and the launch with a Linux server beside it on GitHub's Windows machines (`windows/`), a command while launchd or systemd restarts Lunafold on GitHub's (`service/`), the scripts for real machines (`real/`), `codex/`: the published Codex with a scripted model, every night at GitHub (`.github/workflows/codex.yml`), and `agents/`: Lunafold's tools in the published Claude Code and Codex (`agent-tools.yml`; it starts nothing on a person's computer) |
| `docs/` | `guide/` (the user docs), `DESIGN.md`, and reports in `build/`, `integration/`, `chaos/` |
| `site/` | The website: plain static files, deployed as they are. `index.html` and `page.css` are its page, and `site/docs/` is generated |
| `tools/docs/` | The script that builds the website's docs from `docs/guide/` |
| `tools/agents/` | The programs that make the list of agents and test it in containers (`docs/integration/agents.md`). No agent of the list starts on a person's computer in a test |
| `tools/release/` | `build.mjs` makes a whole release on a Mac and uploads nothing, `check.mjs` looks at any release (`docs/RELEASING.md`) |
| `tools/windows/` | The script that runs the Windows tests on GitHub's machines (`.github/workflows/windows.yml` and `launch-windows.yml`) |

The code says `router` for the hub, `laptop` for a computer, `machine` for a server, `device` for either, and `space`
for a workspace.

## Build and test

You need Go 1.27.5, Node.js 22.19 or later, `openssl`, and Docker with buildx for `make machine`. `make web` downloads
Playwright's Chromium and WebKit. A target runs `npm ci` itself when `node_modules` is missing or older than a lockfile.

```sh
make test       # everything: contracts app router web providers machine setup e2e
make app        # one part; each name in the line above is a target
make chaos      # the end to end stack with faults injected: about 67 minutes, not part of make test
make hostile    # the real programs behind a hub that lies; not part of make test
make ordinary   # ordinary files, without Git and without an agent; not part of make test
make lane-clock # a lane of the nightly run (docs/integration/nightly.md); also lane-full and lane-last-release
make binaries   # lunafold for Linux, for macOS on a Mac, and bin/fake-acp-agent
make demo       # site/demo/: the app to try in a browser, with the tests' hub inside the page
make demo-check # the same in a folder of its own, tried in Chromium and WebKit
cd app && go test -race -count=1 ./internal/sync/   # one Go package
cd router && npm test -- test/files.test.ts         # one test file of a Node package
cd e2e && npm test -- test/router.test.ts
node setup/test/clean/run.mjs                       # the packed setup on clean Linux computers in Docker
```

The two `npm test` lines need installed packages, and `e2e` also needs the built web app: run `make router` or
`make e2e` once first. `make binaries` writes `dist/darwin-<arch>/lunafold`, `machine/dist/linux-<arch>/lunafold` and
`bin/fake-acp-agent`. A plain `go build ./cmd/lunafold` prints the version `0.0.0-dev` and has no menu bar item.

The last line takes about ten minutes, more the first time, and is not part of `make test`. It packs the npm package
from a copy of this folder and sets up nine clean computers, from the first line to a file in the hub, with stand-ins for
Cloudflare and the agent. `--only plain-whole` runs one scene, and `--release <folder>` takes a release that is built
already, such as one of `node tools/release/build.mjs` (docs/RELEASING.md).

What keeps a test away from your own setup:

- **No real `claude`.** Sessions run the fake agent in `app/cmd/fake-acp-agent` (`LUNAFOLD_ACP_AGENT_COMMAND`), and
  the harness puts a stand-in `claude` and a stand-in `npm` first on `PATH` (`e2e/src/stubs.ts`).
- **No real home folder.** Each end to end run gets its own folder `e2e/.state/<id>/` with a `HOME` for the computer,
  another for the server, and its own `CLAUDE_CONFIG_DIR`. With `LUNAFOLD_TEST_HOOKS=1`, `lunafold` keeps secrets in
  `LUNAFOLD_TEST_SECRETS_DIR` and never opens the Keychain (`app/cmd/lunafold/testhooks.go`). Go tests give the
  command line a temporary home, and setup's tests run in a fake file system (`setup/test/helpers/world.ts`).
- **No real account.** The hub runs under `wrangler dev` on this machine with a local machine provider
  (`e2e/src/router.ts`). No test calls Cloudflare, Fly.io or Anthropic.
- **By hand, the same care.** A built `lunafold` that you run yourself uses the owner's `~/.lunafold`, Claude Code
  settings and Keychain. Give it a temporary `HOME`, and set `LUNAFOLD_TEST_HOOKS=1` with `LUNAFOLD_TEST_SECRETS_DIR`.
  Never run `daemon`, `doctor`, `hooks install` or `keychain set` against the owner's home.
- **Fixed ports on 127.0.0.1.** To run two things at once, move one of them with its variable:

| Ports | Used by | Variable |
| --- | --- | --- |
| 18510 | The web app's tests and `make demo-check` | `LF_MOCK_PORT` |
| 18900 to 18929; `make chaos` also 18930 to 18932, 18950 and 18951 | `make e2e`, `make chaos`, the lanes | `LUNAFOLD_E2E_PORT_BASE`, and `LUNAFOLD_E2E_STATE_DIR` for the run folders |
| 18960 to 18963 | The server image's tests | `LUNAFOLD_TEST_ROUTER_PORT`; Docker names come from `LUNAFOLD_TEST_IMAGE` and `LUNAFOLD_TEST_PREFIX` |

## Rules that keep a change safe

1. **The contracts are the source of truth.** A change to a message, a route or a behaviour that two parts share
   changes `contracts/*.md`, its schema and examples, the types in `contracts/ts/src/` and `app/internal/contract/`,
   and the code, together. `make contracts` checks the schemas, the examples and the types against each other.
2. **Record the decision** in `contracts/DECISIONS.md` as the next `D-n`: the rule, why, what it costs, its source.
3. **Protocol v1 only grows.** Add optional fields, message types, error codes and routes. Never rename, remove,
   retype or require one (`contracts/README.md`, section 2).
4. **One home for every number.** A timer, threshold or limit is a name in section 9 of `contracts/config.md`,
   mirrored in `app/internal/contract/defaults.go`.
5. **Tests stay local.** A test never runs the real `claude`, never touches `~/.lunafold` or `~/.claude`, and never
   needs a real account or server. Use the fakes and the harness above.
6. **Dependencies are pinned**: `npm ci` from lockfiles, `go.sum`, pip with hashes, GitHub Actions by commit.
7. **Never deploy or publish.** No `wrangler deploy` without `--dry-run`, and no `vercel deploy`, `npm publish`,
   `fly`, tag or release. Commit and push only when the owner asks. A release follows `docs/RELEASING.md`.
8. **Never edit a generated file.** Change its source and regenerate:

| Generated | From | Regenerate with |
| --- | --- | --- |
| `site/docs/`, `site/docs.md`, `site/404.html`, `site/llms.txt`, `site/llms-full.txt` | `docs/guide/` and `tools/docs/` | `make docs` |
| `contracts/agent-list.json`, its copy in `app/internal/contract/agentlist/`, `app/internal/agents/agentlist/locks/` | `tools/agents/choices.json`, the public registry and what the tests saw | `make agents` |
| `setup/wrangler/` | `router/package.json`, whose wrangler setup installs too | `npm run lock-wrangler` in `setup/` |
| `machine/requirements.txt` | `machine/requirements.in` | `python3 machine/lock-requirements.py > machine/requirements.txt` (needs Docker) |
| `router/web/screenshots/` | `router/web/e2e/screenshots.spec.ts` | `make web` |
| `site/demo/` (not in git; `site/.vercelignore` keeps it off the website until a release) | `router/web/src/`, `router/web/e2e/mock/` and `router/web/demo/` | `make demo` |

## Docs

The user docs are `docs/guide/*.md`, one page per file, and `docs/guide/README.md` is their map. The website shows a
guide page at `/docs/<name>` and the same page as Markdown at `/docs/<name>.md`. The map is `/docs` and `/docs.md`,
and the order of its tables and lists is the order of the pages. After a change in `docs/guide/` or `tools/docs/`,
rebuild and check. CI runs the check on every push.

```sh
make docs         # installs marked once (pinned in tools/docs/package-lock.json), then writes the generated files
make docs-check   # writes nothing; fails on a stale file, a broken link or a broken writing rule
python3 -m http.server 18781 --bind 127.0.0.1 --directory site   # to look at the pages on this machine
```

The two targets run `node tools/docs/build.mjs` and `node tools/docs/build.mjs --check`. The check counts what a script
can: at most 25 words a sentence or a table cell, 60 lines a page and 80 characters a code line, a code block's
language, the launch line and the word "beta" (below), the first sentence, the closing `## Next`, the em dash, the
banned words and emoji. It also wants words for every picture, at most 60 KB for a page with its CSS and script, at most
50 KB for a picture of the guide, and a working target for every link and picture of `README.md`. It sets no minimum
length.

The page shell is `tools/docs/template.html`. Beside it are `docs.css` (all colours, sizes and spaces are in its first
block), `docs.js`, `search.js`, `llms-head.md` (the top of `llms.txt`), and `404.md`, the page for an address that leads
nowhere. The header, the colours and the letters are those of `site/page.css`: change them in both, so that a click on
Docs stays on the same site. The search looks through `site/docs/search.json`, which the script writes. `site/` has no
`package.json` and stays a folder of plain static files: the host deploys it as it is. Only the host knows the clean
address `/docs/<name>`: on this machine, open `http://127.0.0.1:18781/docs/<name>.html`.

**The guide's pictures** are in `docs/guide/img/`. A page may have one real screen of the app where it helps (`.webp`,
at most 50 KB, "Pictures of the app" below), with `<name>-narrow.webp` beside it for a phone. A diagram (`.svg`) has
`<name>-wide.svg` beside it for a wide window. The words in quotes after a picture's address stand under it.

## The website's page

`site/index.html` sells one thing, a folder that is the same everywhere, in five sections: the headline with `npx lunafold`
over three machines, "Work on any machine.", "How it works", four questions, and "Start with one folder." Its look is
`site/page.css`. Keep it that short: what a reader asks later stands in the guide, behind a link.

- **Three things are drawn,** all with the same three machines in the same order: MacBook, Desktop, Server. They hold the
  folders demo, website and model. At the top, a file saved on the MacBook is on the other two. In the second section, the one
  demonstration plays. These two are HTML and CSS, so they stay sharp and light, and their words are text. Beside "How it
  works", a small SVG shows the machines below one cloud.
- **The demonstration has a switch:** AI agent, which comes first, or Terminal. Both start the same two jobs and end in the
  same result. The agent's side shows what only an agent does, in about six seconds: two tests fail on the server, `login.tsx`
  is fixed on the MacBook, and all 42 pass. The training runs on the desktop all the while, and then the laptop closes. Amber is
  for the two tests only: it's a step of the work, not an alarm.
- **Only the first two move,** once, when they come into view, and the second again when somebody switches. What the page shows
  without a script, and for a person who asked for less motion, is the end of the story. Nothing else slides or fades in.
  In an animation, `perspective` stands on the machine, never in the `transform` that moves: Safari draws that askew.
- **The page and `README.md` are short, and they invite.** They say what Lunafold does and how to start, and don't explain what
  Cloudflare is. Limits, risks and who can read what have their place in the guide, true and complete, one click away:
  `security.md`, `costs.md`, `recovery.md` and `what-syncs.md`. Write a new one there. Never say more than is true either: the
  words about encryption always name `.env` values, never "your files".
- **Its look:** dark ground, violet for what you press and what moves between machines, green for done, large letters and
  much free space. One letter for all text, one for code. The docs have the same ground, header, letters and colours
  (`tools/docs/docs.css`): change them in both.
- **It is easy to read:** on a phone, text is 16 px or more, code in the docs at least 14. Contrast is 4.5 to 1 or more. Nothing
  scrolls sideways from 320 px on.
- **It stays light:** at most 700 KB for the first visit on a phone. A picture is WebP in two widths or more, with its width
  and height in the page.
- **To look at it,** serve `site/` as above and open `http://127.0.0.1:18781/`: at 390 and 1440 px, in Chromium and in
  WebKit, without a script, and with less motion.
- **Its words and `README.md` go together:** the same headline, the same sentence under it, the same machines, folders and two
  jobs, and the same facts about security and storage. A change to one changes the other, and the guide where it says it too.
  Neither shows anything that the launch does not do. A fact that leaves one of them stays in the guide.
- **`README.md` has six parts:** the headline, the demonstration, the quick start, work on other machines, security and storage,
  and the links. The work comes first by asking the agent, with real requests that show what it can do alone, and then typed,
  short. No list of features and no comparison.
- **The launch line** is the second paragraph with the class `small` under the command.

## Pictures of the app

They can stand on the website's page (`site/img/`), in `README.md` (`docs/brand/readme/`) and in the guide. The older ones
showed sessions and are gone. Until there are real ones of the small page and of `lunafold run`, there is none.
`public-pictures.mjs` still takes the older scenes: change its list and its scene first.

- **A picture of the app is a real screen** with the sample projects. The app's own script takes all of them, from the
  built web app and the scene in `router/web/e2e/mock/picture.ts`. Never draw one, and never change one by hand. The three
  machines are no picture of the app: they show folders, and a result in a few words.
- **The demonstration in `README.md`** is the website's story as an animated SVG, in two files that are their own
  source: `demo.svg`, and `demo-narrow.svg` for a phone. GitHub and npm show it like a picture, so it has no script and
  no font of its own. Its CSS runs on one clock of 19 seconds: a step that moves in one file moves in the other. The
  address with `#still` shows its first picture without motion, the saved file on all three machines, for a person who asked for
  that, and the words of the picture in `README.md` tell the whole story. When the page's machines change, change them here too. Then look at both files
  in Chromium and in WebKit, moving and still, and at `README.md` at 1000 and 390 px.
- **`site/og.png`,** which a messenger shows beside a link to the site, is the page's own headline and machines. Take it
  again when they change: `node e2e/og-picture.mjs` in `router/web`, not with `public-pictures.mjs`. Then look at it at the
  size of a message.
- **When the app's look changes, take them again,** and look at each one. `make docs` then copies the guide's:

  ```sh
  make web-build
  cd router/web
  # all of them, in about two minutes
  node e2e/public-pictures.mjs
  # only those with this word in their name
  node e2e/public-pictures.mjs machines
  ```

- **One story everywhere:** on the page and in `README.md`, the machines are MacBook, Desktop and Server. The tests run on
  the server and the training on the desktop, while the laptop is closed. The guide's examples may say gpu-box and My PC,
  where a name has to look like a name that somebody gave.
- **Exact names:** agents and graphics cards are written as their makers write them.
- **No number that nobody measured,** such as how fast a project gets ready. "42 tests passed" is part of the drawn story.

## Writing rules for docs

They hold for `README.md`, the website and the guide. Write short, natural English, like a developer showing a friend what
they built. Read it out loud. The reader may use no Git and no AI, reads on a phone, has two
minutes and may read English as a second language. A coding agent reads the Markdown alone.

1. **Sound like a person.** "You", contractions, everyday verbs. Most sentences stay under 15 words, none over 25. Use the words
   that people know: "What syncs", "The remote machine must be running.", "Approve the new device", "Storage limits".
2. **Action first.** The step or the command comes first. One short line after it says what happens.
3. **Say it once.** In the guide, each fact lives on one page. `README.md` and the site give one line and a link.
4. **No noun piles.** Name the group ("files that hold keys") and three examples at most.
5. **Define only what the reader acts on,** once. No gloss for SSH, Docker or the hub on every page.
6. **Show, don't narrate.** No words for what a picture or the app already shows: add a picture or cut.
7. **Skip the tour.** Never list tabs, buttons or screens. Say what the reader can do.
8. **No label on a feature:** no "beta", "planned", "coming soon" or "preview". "Until the launch" below has the one
   honest line and its places.
9. **Early version on one page.** The build, `node setup/dist/cli.js` and today's gaps live in `early-version.md`.
10. **Cut what the reader can't act on:** test setups, "being checked", the code's words (router, space, cloud
    machine, device, lease). A detail few readers need goes under `## Details`, just before `## Next`.
11. **No padding.** Nothing the reader knows, no recap, no filler heading, no answer to what nobody asked. A page ends when its
    task ends.
12. **Concrete and current.** Real examples (`~/dev`, gpu-box), and a number only when it changes what
    you do.

- **Names.** A computer is a machine you work at. A server is a Linux machine with Docker that you connected. A machine
  is either. The hub runs in your own Cloudflare account. The folder is the one that you link: say "your folder". A project
  is a folder inside it, with or without Git. A private project stays on one computer. A job is a command that runs on a
  machine, and its results are the files that it made. A Windows PC works natively: Lunafold doesn't set up Linux inside
  Windows, and only `setup.md` and `your-agent.md` say so. One thing, one name, everywhere.
- **The order:** the folder first, then commands on any machine, then agents as an option. Lunafold also works for people
  without AI and without Git: say it once, near the top.
- **Agents.** Lunafold starts none and syncs nothing of theirs. Write "your agent", and Claude Code or Codex only as
  examples. Never show a maker's logo, and never write "approved by".
- **Servers.** Every connected server holds the whole folder, except private projects, after a clear yes. Commands run in
  Lunafold's own container: packages for its user, long jobs, and a graphics card that already works on the server. Never
  promise Docker, a driver, a database or a system service there.
- **Loss, security and money** are said plainly and calmly, each on its page of the guide, and the website and `README.md` link
  there. Nothing is hidden or made softer there: a removed or hacked machine keeps the files and `.env` values it got, some files
  exist only on one machine, both versions stay after a conflict, what one file may weigh and how much fits, who can read the
  files in the Cloudflare account, and that Lunafold is no backup beyond its 30 days. Never promise a protection that no test
  shows.
- **Facts** come only from the code, `contracts/` and the owner's plan: never invent a command, a flag, a number or
  a limit. The guide, `README.md` and the site agree.
- **A guide page** is one task in 20 to 45 lines, 60 at most. Its first sentence says what the reader gets, never
  "This page ...": the site shows it as the summary. Steps are numbered, one action each. Headings are in sentence
  case. A table only compares, 25 words a cell at most. Every page but the map ends with `## Next` and one or two
  relative links, such as `setup.md`.
- **Commands** are complete, in a fenced block with its language. A rare one may stand in its sentence instead.
  Unrelated commands, above all one that deletes or signs out, never share a block: one Copy button would run them all.
  A comment goes on its own line above its command, without an apostrophe, which zsh reads as the start of a quote. A
  code line has at most 80 characters, and a phone shows about 35.
- **Never** an em dash, an emoji, "self-hosted", "GPU server", "experimental", Fly or Fly.io, or a drawing of the app: a
  real screen shows what it does ("Pictures of the app" above). Never edit a generated file: change `docs/guide/` or
  `tools/docs/`, then run `make docs`.

**Until the launch.** `README.md`, the website and the guide describe Lunafold as it is on its launch day, in the
present tense, and promise nothing that the plan doesn't hold for that day. Only `early-version.md` describes today: the
build, its commands, the gaps. The word "beta" stands nowhere that a visitor can read.

- **One honest line** stays until that day, because until then `npx lunafold` only prints a notice: "Launching early
  2027.", with the link to `early-version.md`. It stands once per place, small: in `README.md`, on the website, on the
  map and in `setup.md` right under the first commands, and once at the top of `tools/docs/llms-head.md`. On the launch
  day it is taken out there, the list `LAUNCH_AT` in `tools/docs/build.mjs` is emptied, and nothing else changes.
- **One command comes first** on the website, and once more at its end: `npx lunafold`. The two stand together in the quick
  start of `README.md` and at the top of the map, always in this order: `npx lunafold` for each computer, the first one and every
  other one, and `npx lunafold add user@server` for a server. `user@server` is an example. `setup.md`, `computers.md` and
  `servers.md` have the one that they are about. On the map they are a table with a command alone in each second cell: the
  site shows it as one box, with a copy button in every row.
