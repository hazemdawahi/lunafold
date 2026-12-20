# Contribute

> **Status.** Works today in the early version: build and test on a Mac or on Linux. The beta adds release tests on
> real computers.

To change Lunafold's code, clone the repository and run `make test`: it builds and tests every part on your machine.

## Build and test

You need Go 1.27.5, Node.js 22.19 or later, `openssl`, and Docker for the server image's tests, plus `ssh` and
`ssh-keygen` for the own-server test. On a Mac or on Linux:

```sh
# get the code, and go into your copy
git clone https://github.com/hazemdawahi/lunafold.git && cd lunafold
# build and test every part
make test
```

`make test` installs each part's npm packages when they are missing. The web app's tests download Playwright's
Chromium and WebKit. Each part also has its own target:

| Command | What it builds and tests |
| --- | --- |
| `make contracts` | The Go and TypeScript types, the JSON Schemas and their examples |
| `make app` | The `lunafold` program: format check, `go vet` for macOS and Linux, race tests, build |
| `make router` | The hub: type check and tests |
| `make web` | The web app: type check, unit tests, build, then browser tests |
| `make providers` | The machine providers |
| `make machine` | The server image and the installer `deploy/install.sh`, in Docker, with the own-server test below. `LUNAFOLD_TEST_OWN_SERVER=0` leaves that test out |
| `make machine-server-test` | The own-server test alone, about five minutes: setup installs Lunafold over SSH on a Linux server in Docker, then updates and removes it |
| `make setup` | The setup program |
| `make e2e` | End to end: the real `lunafold` daemon and runner, a local hub, and a fake agent |
| `make chaos` | The end to end stack with faults injected. About 17 minutes, and not part of `make test` |
| `make binaries` | `lunafold` for Linux, and for macOS on a Mac, plus the fake agent |
| `make image` | The server image `lunafold-machine:dev`, with the Linux build inside |

## Tests stay on your machine

- Apart from the own-server test, tests listen on 127.0.0.1 only, on fixed ports from 18510 to 18961.
  [AGENTS.md](https://github.com/hazemdawahi/lunafold/blob/main/AGENTS.md) lists the ports and the variables that move them.
- The own-server test uses ports the system picks and, on Linux, Docker's bridge address, which only your computer
  reaches. It runs on Docker Desktop, or on a Linux Docker engine with the containerd image store. Elsewhere it
  skips itself and says why.
- Tests never touch a real account or your own Claude Code. They use fakes, temporary home folders, and a fake agent
  in place of `claude`.
- The tests cover one Mac and one server. They do not cover a second computer, real sleep, or the real Claude Code.

CI runs every `make test` target, `make chaos` and `make docs-check` on each push and pull request. It runs the `app`
tests on Linux and on macOS, and it uses no secrets.

## Try your change

[Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) runs your build with your own accounts: setup then creates a real hub and
its storage in your Cloudflare account. A `lunafold` that you run by hand uses your own `~/.lunafold`, Claude Code
settings and Keychain. So give it a temporary `HOME`, as [AGENTS.md](https://github.com/hazemdawahi/lunafold/blob/main/AGENTS.md) shows.

## Change the docs

The guide is `docs/guide/*.md`. The website's docs, `llms.txt` and `llms-full.txt` are made from it: change the guide,
never those files. Then build them and check them:

```sh
# build the website's docs from the guide
make docs
# check them; this writes nothing
make docs-check
```

The check fails on a stale file, a broken link or a broken writing rule. The writing rules are in
[AGENTS.md](https://github.com/hazemdawahi/lunafold/blob/main/AGENTS.md), under "Writing rules for docs".

## Rules for changes

1. **The plan decides what is built.** `docs/LAUNCH.md` holds the beta's feature list. The list is frozen, and a new
   idea goes to the roadmap after launch.
2. **The contract changes first.** A change that two parts share starts in `contracts/`, with its decision in
   `contracts/DECISIONS.md`. Protocol v1 only grows.
3. **One home for every number:** section 9 of `contracts/config.md`, mirrored in `app/internal/contract/defaults.go`.
4. **Done means `make test` passes.** No test needs a real account, a real server or the real `claude`. Installs use
   lockfiles, and GitHub Actions are pinned by commit.
5. **The owner releases.** An agent commits, pushes or publishes only when the owner asks.

[AGENTS.md](https://github.com/hazemdawahi/lunafold/blob/main/AGENTS.md) has the layout of the repository and every rule in full.

## In the beta

- Release tests on a real Linux PC, and on a real Windows PC through WSL2.
- A test of the whole `lunafold add` path over SSH, on a local Linux machine in Docker, on every change.

## Next

- [How it works](https://lunafold-snowy.vercel.app/docs/how-it-works.md): how the parts fit together.
- [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): how an agent helps a person use Lunafold.
