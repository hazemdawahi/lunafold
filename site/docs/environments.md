# A new machine gets ready

Your project's environment comes back by itself on a new machine: its tools, its packages and the values from `.env`. A
server gets its databases too, and they start empty. You say yes once.

![A session on a new server. Getting demo ready: Node.js 22, npm packages, Postgres, .env. Then: Ready. All 24 tests pass there.](https://lunafold-snowy.vercel.app/docs/img/environments.webp "The project demo, on a server that never had it.")

## On another computer

[Add the computer](https://lunafold-snowy.vercel.app/docs/machines.md), and approve it on your phone. That one yes covers the rest: your projects come first,
then your tools, each project's packages and its `.env` values. The project you used last is ready first.

## On a server

1. Start a session there, or [move one there](https://lunafold-snowy.vercel.app/docs/sessions.md#change-the-machine), and ask for what you want.
2. The first time, your phone asks once: may this project run its own commands there, and get the values from your
   `.env` files? Confirm with your face, fingerprint or screen lock.
3. Your agent installs what's missing, starts the databases and runs the project's checks. Then it does what you asked
   for.

It writes the steps into the project's `.lunafold/` folder, and your next server follows them.

## What comes, and how

| What | How it gets there |
| --- | --- |
| Tools | Your global npm packages. Between two Macs or two Linux machines, also Homebrew or apt packages and languages. Your agent installs the rest |
| Packages | Installed from the project's lock file, such as `package-lock.json` |
| `.env` values | Sealed on your computer for that one machine. Your hub can't read them |
| Databases | On a server, your agent installs and starts them, and they start empty. On a computer, you start them |
| Logins | They stay where they are. You sign in once on each machine |

## Something is missing?

- **An `.env` value.** Your phone names it. Add it to the project's `.env` file on your computer: it goes where you
  said yes.
- **A sign-in,** such as GitHub. Your phone shows the page to open and the code to type.
- **Anything else.** Ask your agent: "Make this project run here." It writes the fix down for the next machine.

## Details

- An `.env` value can differ per machine. The password of a server's own database stays on that server.
- Docker Compose files don't run on a server. Your agent installs the same services there without Docker.
- Commits made on a server carry your name and sync to your computer. Push them from there.
- For a tool of your own, write `~/.lunafold/machine-setup.sh` on your computer. Each server runs it at every start.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what every machine gets, and what stays where it is.
- [Security](https://lunafold-snowy.vercel.app/docs/security.md): who can read your `.env` values.
