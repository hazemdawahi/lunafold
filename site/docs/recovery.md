# Get your work back

Get back to work when a machine is gone, a sync stopped or a file is wrong. What reached your hub is safe there, with
its history.

## A machine is gone

It's asleep, it crashed or it lost its network. Its sessions wait, and your other machines work on.

- Wait until it's back, or pick another machine for the session.
- If its newest messages never reached your hub, Lunafold says how many before you go on. When the machine comes back,
  they're next to the session.
- If it's gone for good, remove it in the web app. What was only there is lost, such as a server's database.
- A lost server? On claude.ai, under **Settings**, **Account**, **Where you're logged in**, log out its **Claude Code**
  entry. Not there? Delete it under **Settings**, **Claude Code**. End its API keys and other sign-ins at their makers.

## Your laptop is lost or stolen

1. In the web app, remove the laptop. It loses its access at once.
2. Its disk still holds your files. Change the keys in your `.env` files, and sign that laptop out of GitHub, Claude and
   your other accounts.
3. [Add a new computer](https://lunafold-snowy.vercel.app/docs/machines.md). Your projects, uncommitted work and conversations come back from your hub.

Lost your phone? Delete its passkey in the web app, under **Passkeys**. That ends its notifications too. If you can't
sign in anywhere, run this on a computer:

```sh
npx lunafold init --recover
```

It opens Cloudflare, signs out every machine, browser and file app, and deletes all passkeys. Your files stay.

## A sync stopped

Usually you do nothing. After a cut, Lunafold goes on where it stopped, and no machine ever gets half a file.

- No internet, or Cloudflare is down? Work on at your computer. Your changes go up when it's back.
- Still stuck? `lunafold status` says why, and [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md) has the fix.

## Two machines changed the same file

You keep both. The second one is saved next to the first as a conflict copy, such as `report (conflict from MacBook
2026-12-16 143005).xlsx`. Keep the one you want, and delete the other. If both machines committed, both commits stay,
one of them on a branch of its own.

## A file is deleted or wrong

Open it in the web app and restore an older version. Lunafold keeps 30 days of them, up to the newest 500 of a file, as
long as your hub has room. Deleted files wait there too, at the end of their folder. Erase one there, and it's gone for
good, with its history. When many files vanish at once, your phone tells you.

## The disk is full

The machine's page says so. Free some space, and sync goes on by itself: the missing files wait in your hub. Is the hub
itself full? [What it costs](https://lunafold-snowy.vercel.app/docs/costs.md) has two ways to get more room.

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): start with `lunafold doctor`.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what comes back, and what stays on each machine.
