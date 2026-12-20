# Working on Lunafold: for coding agents

Lunafold keeps a developer's Claude Code folder, conversation and context in sync across their laptop, desktop,
servers and phone, and moves a running session between them. The repository holds one Go program (`lunafold`: the
daemon on a computer, the runner on a server, and the command line), the hub (a Cloudflare Worker in the user's own
account, which serves the web app), the setup program (the npm package `lunafold`) and the server image. The code on
`main` is an early version for Macs (0.1.3, built from source), and `docs/LAUNCH.md` is the plan for the public beta
of early 2027. Until then the package on npm (0.0.1) only holds the name: its command prints a notice and changes
nothing. This file is for an agent that changes the repository. To help a person use Lunafold, read
`docs/guide/for-coding-agents.md` instead.

## Layout

| Path | What is in it |
| --- | --- |
| `app/` | Go module: `cmd/lunafold`, `cmd/fake-acp-agent`, and in `internal/` the packages `sync`, `agentstate`, `agents/claude`, `runtime` and `contract` (wire types, seams, defaults) |
| `router/` | The hub: Worker and Durable Object. WebDAV is in `router/src/webdav/`, the web app in `router/web/` |
| `providers/` | Machine providers: your own server, a local one for tests, and Fly.io, which is being switched off |
| `machine/`, `deploy/` | The server image, `compose.yaml` and the installer `install.sh` |
| `setup/` | The npm package `lunafold`: `init` and `uninstall` |
| `contracts/` | The specification: one Markdown file per topic, `schema/`, `examples/`, `ts/` and `DECISIONS.md` |
| `e2e/` | The end to end harness (`src/`, `test/`) and the chaos suite (`chaos/`) |
| `docs/` | `LAUNCH.md` (the plan), `guide/` (the user docs), `DESIGN.md`, and reports in `build/`, `integration/`, `chaos/` |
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

`README.md` holds the approved wording of the facts. The user docs are `docs/guide/*.md`, one page per file, and
`docs/guide/README.md` is their map. The website shows a guide page at `/docs/<name>` and the same page as Markdown
at `/docs/<name>.md`. The map is `/docs` and `/docs.md`, and the order of its tables and lists is the order of the
pages. After a change in `docs/guide/` or `tools/docs/`, rebuild and check. CI runs the check on every push.

```sh
make docs         # installs marked once (pinned in tools/docs/package-lock.json), then writes the generated files
make docs-check   # writes nothing; fails on a stale file, a broken link or a broken writing rule
python3 -m http.server 18781 --bind 127.0.0.1 --directory site   # to look at the pages on this machine
```

The two targets run `node tools/docs/build.mjs` and `node tools/docs/build.mjs --check`. The check knows the writing
rules that a script can count: the status line's form and length, the title of a planned page, the first sentence,
the length of a sentence, a table cell, a page and a code line, a code block's language and its `# beta` line, the
closing `## Next`, the em dash, the banned words and emoji.

The page shell is `tools/docs/template.html`, with `docs.css`, `docs.js` and `llms-head.md` (the top of `llms.txt`)
beside it. `site/` has no `package.json` and stays a folder of plain static files: the host deploys it as it is. Only
the host knows the clean address `/docs/<name>`: on this machine, open `http://127.0.0.1:18781/docs/<name>.html`.

## Writing rules for docs

- **Reader.** A developer who uses Claude Code, has five minutes and may read English as a second language, and a
  coding agent that reads the Markdown alone. Nothing depends on a picture, and no page shows the web app, which is
  being redesigned.
- **Plain English.** One idea per sentence: about 15 words, never more than 30. Common words, "you", the active voice
  and the present tense. Explain a word in a few words where a page first uses it, such as "a passkey: your face,
  your fingerprint or your screen lock". Say what to do rather than what to avoid, and never use a double negative.
  Headings in sentence case.
- **Names.** A computer is a machine you work at: a Mac, a Linux PC, or a Windows PC through WSL2. A server is a Linux
  machine with Docker that you connected. A machine is either. The hub runs in your own Cloudflare account. A
  workspace is a linked folder with its conversation and context. A project is a git repository, or a folder where a
  session ran, inside a workspace (beta). A session is one conversation with the agent. A handoff is a session moving
  to another machine. The early version is the code on `main` today, and the beta is the release planned for early
  2027. The same thing has the same name on every page. The code's words (router, space, laptop, cloud machine,
  device, lease) appear only inside a command, in what a command prints, or on a button such as Switch to laptop.
- **One task per page.** 40 to 90 lines, 120 at most. The first sentence says what the reader gets, and never talks
  about the page ("This page ..."): the site shows it as the page's summary. Where the reader acts, write numbered
  steps, one action each, with its command in a block. Use a table only to compare things, with cells of 25 words at
  most; longer text becomes a list. The page ends with `## Next` and one or two links. Links between guide pages are
  relative, such as `setup.md`, and point to a page rather than to one of its headings.
- **Leave out** what the reader never acts on: timers, protocols, storage parts, file formats, internal names, test
  methods and reviews. Keep a number when it changes what the reader does, such as the 30 days of file history. A
  detail that few readers need goes under `## Details`, just before `## Next`.
- **Status.** Right under the title, one status line of at most 25 words, in one of two forms:
  `> **Status.** Works today in the early version. The beta adds <a few words>.` or
  `> **Status.** Planned for the beta, early 2027. Today: <the way today>.`
- **Today and the beta.** A planned thing is never written as if it worked. It is marked in these places, and
  everything else on a page works today: a page title, a heading or a row of the map that ends with "(beta)", with
  "Planned for the beta" in a planned page's status line; a heading, a table column or the start of a sentence that
  says "In the beta"; a code block whose first line is a comment `# beta: ...`. `for-coding-agents.md` and
  `tools/docs/llms-head.md` give the same list. On a page that works today, the planned things go into one section,
  `## In the beta`, near the end. On a planned page, today's way goes into one section, `## Today`. Never mix the two
  in one sentence, one table cell or one code block. The steps that only the early version needs are on one page,
  `early-version.md`.
- **Commands.** Every command is complete, in a fenced block with its language. A comment stands on its own line
  above its command. A code line has at most 80 characters; a phone shows about 35, so keep lines short. A code block
  in a planned part starts with a comment line `# beta: ...`. An early-version command never starts with
  `npx lunafold`: setup runs from a checkout as `node setup/dist/cli.js`, because the package on npm only holds the
  name until the beta.
- **Facts.** Never invent a command, a flag, a number or a limit: each comes from the code, the contracts or the plan
  in `docs/LAUNCH.md`. The guide agrees with `README.md` and promises nothing that it does not: it names no agent but
  Claude Code, and describes Windows only as "a Windows PC through WSL2".
- **Always.** Explain in place, link only for more detail, and prefer short over complete. Where syncing is
  described, say that `CLAUDE.md` files and Claude's context are synced too.
- **Never.** An em dash, the words "self-hosted", "GPU server" or "experimental", the names Fly and Fly.io, an emoji,
  or a picture of the web app. Never edit a generated file: change the guide or `tools/docs/`, then run `make docs`.
