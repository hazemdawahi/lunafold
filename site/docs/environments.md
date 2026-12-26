# A new machine gets ready

Your project's environment comes back by itself on a new machine: its tools, its packages and the values from `.env`. A
server gets its databases too, and they start empty. You say yes once.

![A session on a new server. demo is ready: Node 22, packages (npm), Postgres. All 24 tests pass there.](https://lunafold-snowy.vercel.app/docs/img/environments.webp "The project demo, on a server that never had it.")

## On another computer

[Add the computer](https://lunafold-snowy.vercel.app/docs/machines.md), and approve it on your phone. That one yes covers the rest: your projects come first,
then your tools, each project's packages and its `.env` values. The project you used last is ready first.

- **By itself:** the Node, Python or Go and the packages of each project you used in the last two weeks. On a Mac, also
  your Homebrew tools. What the computer has already stays as it is. Rather not? Run `lunafold back --off`.
- **One command:** `lunafold back` names what is left with its fix, such as Homebrew itself. Add `--look` to see what
  waits for your Enter, such as an install script that a server changed.
- **Yours to do:** sign-ins, databases, Docker, and apt packages on Linux.

## On a server

1. Start a session there, or [move one there](https://lunafold-snowy.vercel.app/docs/sessions.md#change-the-machine), and ask for what you want.
2. The first time, your phone asks once: may this project get the values from your `.env` files there? It asks about
   the packages too, unless your agent is Claude and already trusts that folder on your computer. Confirm with your
   face, fingerprint or screen lock.
3. Lunafold installs the tools and packages and starts the databases. The session shows it in one line. Then your
   message goes to your agent.

Your agent knows what's there and what's missing, and does the rest, such as the database's tables. What it installs by
hand goes into the project's `.lunafold/setup.sh`, and your next server runs that by itself.

## What comes, and how

| What | How it gets there |
| --- | --- |
| Tools | Global npm packages, and the project's Node, Python or Go. Between two Macs, also Homebrew tools |
| Packages | Installed from the project's lock file, such as `package-lock.json` |
| `.env` values | Sealed on your computer for that one machine. Your hub can't read them |
| Databases | On a server, Postgres and Redis start by themselves. Your agent sets up any other. On a computer, you start them |
| Logins | They stay where they are. You sign in once on each machine |

## Something is missing?

- **An `.env` value.** Your phone names it. Add it to the project's `.env` file on your computer: it goes where you
  said yes.
- **A sign-in,** such as GitHub. Your phone shows the page to open and the code to type.
- **A step that failed,** such as a package. The session names it with the reason, and your agent goes on from there.
- **Anything else.** Ask your agent: "Make this project run here." It writes the fix down for the next machine.

## Details

- An `.env` value can differ per machine. The password of a server's own database stays on that server.
- Docker Compose files don't run on a server. Their Postgres and Redis start there without Docker, and your agent
  sets up the rest.
- Commits made on a server carry your name and sync to your computer. Push them from there.
- For a tool of your own, write `~/.lunafold/machine-setup.sh` on your computer. Each server runs it at every start.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what every machine gets, and what stays where it is.
- [Security](https://lunafold-snowy.vercel.app/docs/security.md): who can read your `.env` values.
