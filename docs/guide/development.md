# Development

| Path | Component | Tests | Or directly |
|---|---|---|---|
| `app/` | Go module: sync, agent state and Claude adapter, runtime and CLI, fake ACP agent, contract types | `make app` | `cd app && go vet ./... && go test -race ./...` |
| `router/` | Cloudflare Worker and Durable Object; WebDAV in `router/src/webdav/` | `make router` | `cd router && npm ci && npm run typecheck && npm test` |
| `router/web/` | web page | `make web` | `cd router/web && npm ci && npm run check` |
| `providers/` | Fly, own-machine and local machine providers | `make providers` | `cd providers && npm ci && npm test` |
| `machine/`, `deploy/` | machine image, `compose.yaml`, `install.sh` | `make machine` | `npm ci` in `router/` and `e2e/`, then `sh machine/test/run.sh`, then `cd deploy/test && go test ./...` |
| `setup/` | npm package `lunafold` (the setup CLI) | `make setup` | `cd setup && npm ci --ignore-scripts && npm test` |
| `contracts/` | specification, JSON Schemas, examples, TypeScript types | `make contracts` | `cd contracts/ts && npm ci && npm test` |
| `e2e/` | end-to-end harness: the real `lunafold` daemon and runner, the router under `wrangler dev`, the fake ACP agent | `make e2e` | `make web-build`, `npm ci` in `router/`, then `cd e2e && npm ci && npm test` |

- `make test` runs them all.
- `make chaos` runs the chaos suite, which `make test` leaves out (`e2e/chaos/`, about 17 minutes). It is the E2E
  harness with faults injected: sleep, network loss, frozen and killed processes, a TCP fault proxy, failed machine
  starts. [docs/chaos/REPORT.md](../chaos/REPORT.md) says what it covers.

## What you need

- Go 1.27.5 and Node.js 22.19 or later
- `openssl`: the E2E and image tests make a throwaway CA
- Docker, for the machine image tests
- Playwright's Chromium and WebKit, for the web page tests. `make web` installs them; directly:
  `cd router/web && npx playwright install chromium webkit`

## Ports and isolation

The tests listen on 127.0.0.1 only:

- the web page tests' mock router: 18510 (`LF_MOCK_PORT`)
- the E2E runs: 18900-18929 (`LUNAFOLD_E2E_PORT_BASE`); the chaos suite also uses 18930-18932 and 18950-18951
- the image tests' router: 18960-18961 (`LUNAFOLD_TEST_ROUTER_PORT`)

Tests never touch real accounts or your own Claude Code. They use fakes, temporary home directories, and the fake ACP
agent in `app/cmd/fake-acp-agent` instead of `claude`.

## Where to start

Start with [contracts/README.md](../../contracts/README.md) (index, ownership, checklists). Each component's build
report is in [docs/build/](../build). How the parts fit together: [how it works](how-it-works.md).

## Status

0.1.2, the first published release, for Mac laptops.

- **Done:** the contracts (protocol v1) and the eight components (sync, agent state and Claude adapter, runtime and
  CLI, router, web page, WebDAV, machine image and providers, setup), wired together. The end-to-end tests pass
  locally with the real binaries, the router under `wrangler dev` (a local Cloudflare runtime) and the fake ACP agent:
  the demo loop (phone → laptop → sleep → cloud machine → wake → laptop) and a WebDAV edit from the phone. The machine
  image runs the real runner in its tests, an own-machine install included. The chaos tests of docs/PLAN.md pass
  locally too (`make chaos`: sleep, power loss and frozen processes mid-turn, mid-sync and mid-handoff, network
  faults, failed machine starts, conflicts, mass deletes, big files, two runners for one session;
  [docs/chaos/REPORT.md](../chaos/REPORT.md)).
- **CI:** [.github/workflows/ci.yml](../../.github/workflows/ci.yml) runs each `make test` target and `make chaos`
  on every push and pull request, with the `app` tests on both Linux and macOS.
- **Releases:** [docs/RELEASING.md](../RELEASING.md). Each release is tried on real Cloudflare, Fly.io and Claude Code
  accounts before it is published.
- **Not yet:** a real deployment on an own host.
- **Planned** ([docs/PLAN.md](../PLAN.md) "Later"): Codex, Gemini CLI and OpenCode adapters; more hosting providers
  (Cloudflare Containers, Daytona, E2B, Modal, Hetzner, AWS); a connector for Claude and ChatGPT apps; team folders;
  an optional paid hosted version; native iOS and Android apps, so the folder appears in the Files app with no
  third-party app.
