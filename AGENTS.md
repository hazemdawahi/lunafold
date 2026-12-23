# Working on Lunafold: for coding agents

Lunafold keeps a developer's Claude Code folder, conversation and context in sync across their laptop, desktop,
servers and phone, and moves a running session between them. The repository holds one Go program (`lunafold`: the
daemon on a computer, the runner on a server, and the command line), the hub (a Cloudflare Worker in the user's own
account, which serves the web app), the setup program (the npm package `lunafold`) and the server image. The code on
`main` is an early version for Macs (0.1.3, built from source), and the owner's plan for the public beta of early
2027 is private: it lives only on the owner's computer, never in this repository. Until then the package on npm (0.0.1) only holds the name: its command prints a notice and changes
nothing. This file is for an agent that changes the repository. To help a person use Lunafold, read
`docs/guide/for-coding-agents.md` instead.

## Layout

| Path | What is in it |
| --- | --- |
| `app/` | Go module: `cmd/lunafold`, `cmd/fake-acp-agent`, and in `internal/` the packages `sync`, `data` (big files, not switched on), `agentstate`, `agents/claude`, `runtime` and `contract` (wire types, seams, defaults) |
| `router/` | The hub: Worker and Durable Object. WebDAV is in `router/src/webdav/`, the web app in `router/web/` |
| `providers/` | Machine providers: your own server, a local one for tests, and Fly.io, which is being switched off |
| `machine/`, `deploy/` | The server image, `compose.yaml` and the installer `install.sh` |
| `setup/` | The npm package `lunafold`: `init` and `uninstall` |
| `contracts/` | The specification: one Markdown file per topic, `schema/`, `examples/`, `ts/` and `DECISIONS.md` |
| `e2e/` | The end to end harness (`src/`, `test/`) and the chaos suite (`chaos/`) |
| `docs/` | `guide/` (the user docs), `DESIGN.md`, and reports in `build/`, `integration/`, `chaos/` |
| `site/` | The website: plain static files, deployed as they are. Its docs are generated |
| `tools/docs/` | The script that builds the website's docs from `docs/guide/` |

The code says `router` for the hub, `laptop` for a computer, `machine` for a server, `device` for either, and `space`
for a workspace.

## Build and test

You need Go 1.27.5, Node.js 22.19 or later, `openssl`, and Docker with buildx for `make machine`. `make web` downloads
Playwright's Chromium and WebKit. A target runs `npm ci` itself when `node_modules` is missing or older than a lockfile.

```sh
make test       # everything: contracts app router web providers machine setup e2e
make app        # one part; each name in the line above is a target
make chaos      # the end to end stack with faults injected: about 17 minutes, not part of make test
make binaries   # lunafold for Linux, for macOS on a Mac, and bin/fake-acp-agent
cd app && go test -race -count=1 ./internal/sync/   # one Go package
cd router && npm test -- test/files.test.ts         # one test file of a Node package
cd e2e && npm test -- test/router.test.ts
```

The two `npm test` lines need installed packages, and `e2e` also needs the built web app: run `make router` or
`make e2e` once first. `make binaries` writes `dist/darwin-<arch>/lunafold`, `machine/dist/linux-<arch>/lunafold` and
`bin/fake-acp-agent`. A plain `go build ./cmd/lunafold` prints the version `0.0.0-dev` and has no menu bar item.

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
| 18510 | The web app's tests | `LF_MOCK_PORT` |
| 18900 to 18929; `make chaos` also 18930 to 18932, 18950 and 18951 | `make e2e`, `make chaos` | `LUNAFOLD_E2E_PORT_BASE`, and `LUNAFOLD_E2E_STATE_DIR` for the run folders |
| 18960 and 18961 | The server image's tests | `LUNAFOLD_TEST_ROUTER_PORT`; Docker names come from `LUNAFOLD_TEST_IMAGE` and `LUNAFOLD_TEST_PREFIX` |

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
| `site/docs/`, `site/docs.md`, `site/llms.txt`, `site/llms-full.txt` | `docs/guide/*.md` and `tools/docs/` | `make docs` |
| `machine/requirements.txt` | `machine/requirements.in` | `python3 machine/lock-requirements.py > machine/requirements.txt` (needs Docker) |
| `router/web/screenshots/` | `router/web/e2e/screenshots.spec.ts` | `make web` |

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

The two targets run `node tools/docs/build.mjs` and `node tools/docs/build.mjs --check`. The check counts what a
script can: at most 25 words a sentence or a table cell, 60 lines a page and 80 characters a code line, a code
block's language, the one line about the beta (below), the first sentence, the closing `## Next`, the em dash, the
banned words and emoji. It sets no minimum length.

The page shell is `tools/docs/template.html`, with `docs.css`, `docs.js` and `llms-head.md` (the top of `llms.txt`)
beside it. `site/` has no `package.json` and stays a folder of plain static files: the host deploys it as it is. Only
the host knows the clean address `/docs/<name>`: on this machine, open `http://127.0.0.1:18781/docs/<name>.html`.

## Writing rules for docs

They hold for `README.md`, the website and the guide. Write like a developer showing a friend what they built:
short, concrete, a little warm. Read it out loud. The reader uses Claude Code, reads on a phone, has two minutes and
may read English as a second language. A coding agent reads the Markdown alone.

1. **Sound like a person.** "You", contractions, everyday verbs. Most sentences stay under 15 words, none over 25.
2. **Action first.** The step or the command comes first. One short line after it says what happens.
3. **Say it once.** In the guide, each fact lives on one page. `README.md` and the site give one line and a link.
4. **No noun piles.** Name the group ("your Claude Code setup") and three examples at most.
5. **Define only what the reader acts on,** once. No gloss for SSH, Docker or the hub on every page. Say Face ID, or
   "your face, fingerprint or screen lock", where the reader does it: only `setup.md` explains the word passkey.
6. **Show, don't narrate.** No words for what a picture, the animation or the app already shows: add a picture or cut.
7. **Skip the tour.** Never list tabs, buttons or screens. Say what the reader can do.
8. **Say the beta once per place,** as below, and never on a title or a heading.
9. **Early version on one page.** The build, `node setup/dist/cli.js`, the modes and today's gaps live in
   `early-version.md`.
10. **Cut what the reader can't act on:** test setups, "being checked", the code's words (router, space, cloud
    machine, device, lease). A detail few readers need goes under `## Details`, just before `## Next`.
11. **No padding.** Nothing the reader knows, no recap, no filler heading. A page ends when its task ends.
12. **Concrete and current.** Real examples (`~/dev`, build-box), the latest plan (no Auto, no Pause), and a number
    only when it changes what you do.

- **Names.** A computer is a machine you work at. A server is a Linux machine with Docker that you connected. A
  machine is either. The hub runs in your own Cloudflare account. A workspace is the one folder you link, and a project
  is a git repository, or a folder where a session ran, inside it. A session is one conversation with the agent, and
  a tap such as "Move to build-box" moves it. A Windows PC works natively or through WSL2 (item 28 of the plan): say "a
  Windows PC", and name WSL2 only where a step differs. Claude Code is the only agent named. One thing, one name,
  everywhere.
- **Facts** come only from the code, `contracts/` and the owner's plan: never invent a command, a flag, a number or
  a limit. The guide, `README.md` and the site agree. Where syncing comes up, say once that `CLAUDE.md` files and
  Claude's conversations sync too: to a reader, "context" is the context window.
- **A guide page** is one task in 20 to 45 lines, 60 at most. Its first sentence says what the reader gets, never
  "This page ...": the site shows it as the summary. Steps are numbered, one action each. Headings are in sentence
  case. A table only compares, 25 words a cell at most. Every page but the map ends with `## Next` and one or two
  relative links, such as `setup.md`.
- **Commands** are complete, in a fenced block with its language. A rare one may stand in its sentence instead.
  Unrelated commands, above all one that deletes or signs out, never share a block: one Copy button would run them all.
  A comment goes on its own line above its command, without an apostrophe, which zsh reads as the start of a quote. A
  code line has at most 80 characters, and a phone shows about 35.
- **Never** an em dash, an emoji, "self-hosted", "GPU server", "experimental", Fly or Fly.io, or a picture of the web
  app. Never edit a generated file: change `docs/guide/` or `tools/docs/`, then run `make docs`.

**The beta.** `README.md`, the website and the guide describe the public beta of the owner's plan, and only
`early-version.md` describes today. Each place says so once. No "(beta)", status line, `# beta:` comment or badge
repeats it.

- **`README.md`:** one line at the top. **The website:** its top line, and the note under the install command.
- **A guide page:** one line under its title, which `tools/docs/build.mjs` adds to the page and to its Markdown copy
  (`BETA_LINE`). The page itself never says "beta".
- **`early-version.md`** goes without that line. What is true only today goes there: the modes, their commands, the
  gaps.
- **`tools/docs/llms-head.md`** says it once, at the top of `llms.txt`. `for-coding-agents.md` tells coding agents which
  is which with the word "planned".
