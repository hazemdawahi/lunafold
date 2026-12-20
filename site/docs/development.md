# Development

> **Status.** Early version (0.1.3 for Macs, built from source): the build and test commands on this page run on `main` today, and setup has a mode that runs from a checkout. Beta: a test of `lunafold add` over SSH in Docker on every change, and release tests on Linux and Windows computers.

This page answers how to build and test Lunafold from source, how to run the early version from a checkout, where
each part lives in the repository, and which rules a change must follow.

## Build and test

You need Go 1.27.5, Node.js 22.19 or later, `openssl`, and Docker for the tests of the server image. On a Mac or on
Linux, run:

```sh
git clone https://github.com/hazemdawahi/lunafold.git
cd lunafold
make test
```

`make test` builds and tests every part. `make test` installs each part's npm packages when they are missing, and
the web app's tests download Playwright's Chromium and WebKit. Each part also has a target of its own:

| Command | What it builds and tests |
| --- | --- |
| `make contracts` | The Go and TypeScript types, the JSON Schemas and their examples |
| `make app` | The `lunafold` program: format check, `go vet` for macOS and Linux, tests with the race detector, build |
| `make router` | The hub: type check and tests |
| `make web` | The web app: type check, unit tests, build, then browser tests |
| `make providers` | The machine providers |
| `make machine` | The server image and the installer `deploy/install.sh`, in Docker |
| `make setup` | The setup program behind `npx lunafold init` |
| `make e2e` | End to end: the real `lunafold` daemon and runner, the hub in a local Cloudflare runtime, a fake agent |
| `make chaos` | The end to end stack with faults injected: sleep, network loss, killed processes. About 17 minutes. Not part of `make test` |
| `make binaries`, `make image` | `lunafold` for Linux, and for macOS when run on a Mac, plus the fake agent. The server image `lunafold-machine:dev` with the Linux binary inside |

Tests listen on 127.0.0.1 only, on fixed ports from 18510 to 18961: `AGENTS.md` lists the ports and the variables
that move them. Tests never touch a real account or your own Claude Code. They use fakes, temporary home
directories, and the fake agent in `app/cmd/fake-acp-agent` in place of `claude`. The tests cover one Mac and one
server. They do not cover a second computer, real sleep, or the real Claude Code. Release tests on a real Linux
laptop and a real Windows PC are planned (beta).

CI is `.github/workflows/ci.yml`. CI runs every `make test` target, `make chaos` and `make docs-check` on each push
and pull request, runs the `app` tests on both Linux and macOS, and uses no secrets. A test of the whole
`lunafold add` path over SSH, on a local Linux machine in Docker, is planned (beta).

## Run the early version from a checkout

The early version is the code of tag v0.1.3. The package on npm only holds the name, so `npx lunafold` does not
download it. You run setup from your checkout instead, on a Mac, in setup's dev mode. A build from source does not
carry the number 0.1.3: `lunafold version` prints `0.0.0-dev`, and setup prints the `version` in `setup/package.json`.

```sh
# 1. the web app
make web-build
# 2. the hub's bundle; --dry-run uploads nothing
cd router && npm ci && ./node_modules/.bin/wrangler deploy --dry-run \
  --outdir dist --define 'LUNAFOLD_ROUTER_VERSION:"<version>"' && cd ..
# 3. the setup program, with the hub, the web app and the installer in it
cd setup && npm ci --ignore-scripts && npm run build \
  && npm run package-assets && cd ..
# 4. setup, in dev mode; it creates real things in your Cloudflare account
node setup/dist/cli.js init --dev "$PWD"
```

- In command 2, replace `<version>` with the `version` in `setup/package.json`. With another value, setup stops
  with the error `router_version_mismatch`.
- In command 4, `--dev "$PWD"` makes setup build the `lunafold` program from this checkout with Go, instead of
  downloading a release. Keep `--dev "$PWD"` on every `init`. What setup asks and creates: [setup](https://lunafold-snowy.vercel.app/docs/setup.md).
- To connect a server, add `--image <ref>` to command 4. `<ref>` is the server image, pinned by its digest, which
  the file `release-digests.json` of a Lunafold release names ([machines](https://lunafold-snowy.vercel.app/docs/machines.md) shows its form).

Commands 1 to 3 are the steps of the release workflow, `.github/workflows/release.yml`. Lunafold's tests run the
dev mode against fakes only, never against a real account, so treat these commands as a contributor's path.

## The repository's layout

| Path | What is in it |
| --- | --- |
| `app/` | A Go module with the one `lunafold` program: `lunafold daemon` on a computer, `lunafold runner` on a server, and the command line. Sync is in `app/internal/sync/`, the Claude Code adapter in `app/internal/agents/claude/`, defaults and limits in `app/internal/contract/defaults.go` |
| `router/`, `router/web/` | The hub: a Cloudflare Worker and a Durable Object, with WebDAV in `router/src/webdav/`. The web app is in `router/web/` |
| `providers/` | The machine providers: your own server, a local one for tests, and Fly.io, which is being switched off |
| `machine/`, `deploy/` | The server image, `compose.yaml`, and the installer `install.sh` |
| `setup/` | The npm package `lunafold`: setup and uninstall |
| `contracts/` | The specification: one Markdown file per topic, JSON Schemas, examples and TypeScript types |
| `e2e/` | The end to end tests, and the chaos suite in `e2e/chaos/` |
| `docs/` | The plan `docs/LAUNCH.md`, this guide in `docs/guide/`, reviews, research and test reports |
| `site/`, `tools/docs/` | The website: the landing page, and the docs in `site/docs/`, which `tools/docs/build.mjs` generates from `docs/guide/` |

## Change the docs

The guide is `docs/guide/*.md`. The website's docs, `llms.txt` and `llms-full.txt` are generated from the guide.
After a change in `docs/guide/` or `tools/docs/`, build them again, then check them. The check fails on a stale
file, a broken link or a broken writing rule.

```sh
make docs
make docs-check
```

## Rules for changes

1. **The plan decides what is built.** `docs/LAUNCH.md` holds the feature list for the beta. The list is frozen, and
   a new idea goes to the roadmap after launch.
2. **The contract changes first.** The files in `contracts/` say how the parts talk to each other. A change to a
   message, a route or a behaviour that two parts share starts in the contract, and its decision is recorded in
   `contracts/DECISIONS.md`. Protocol v1 only grows: you may add optional fields, message types, error codes and
   routes, and nothing is renamed, removed, retyped or made required.
3. **One home for every number, one owner per directory.** Each timer, threshold and limit has one name in section 9
   of `contracts/config.md`, mirrored in `app/internal/contract/defaults.go`. Section 4.1 of
   `contracts/architecture.md` lists which part owns which path: keep a change inside one part where you can.
4. **Tests pass and stay local.** A change is done when `make test` passes. No test may need a real account, a real
   server or the real `claude`. Installs use lockfiles (`npm ci`, `go.sum`), and GitHub Actions are pinned by commit.
5. **Docs tell the truth about status.** Every page says what works today and what is planned. `AGENTS.md` at the
   root of the repository holds the rules for agents that work on the code.
6. **The owner releases.** An agent that works in the owner's repository commits, pushes or publishes only when the
   owner asks. A release follows `docs/RELEASING.md`, and only the owner publishes to npm.

## Next

- [How it works](https://lunafold-snowy.vercel.app/docs/how-it-works.md): how the parts fit together.
- [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): the guide's entry page for a coding agent.
