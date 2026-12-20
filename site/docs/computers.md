# Add another computer (beta)

> **Status.** Planned for the beta, early 2027. Today: Lunafold runs on one Mac.

Add a Mac, a Linux PC or a Windows PC through WSL2, and your folder stays in sync on it both ways.

On every computer your workspace is a normal folder, like a synced drive. Your `CLAUDE.md` files and Claude's context
are synced too, so Claude on the new computer picks the conversation up where it was last saved.

## What you need

- The new computer: a Mac, a Linux PC (x86 or ARM), or a Windows PC through WSL2.
- Node.js and Claude Code on it, with Claude Code signed in. Logins never sync, so each computer signs in on its own.
- Your phone, signed in to the web app with your passkey.

## Add a computer

1. On your phone, open Settings and choose "Add a computer". Your phone shows a command with your hub's address.
2. On the new computer, run that command:

   ```sh
   # beta: add this computer
   npx lunafold join <hub-address>
   ```

   `<hub-address>` is your hub's address, such as `lunafold-abc123.you.workers.dev`.
3. On your phone, type the code that the command prints.
4. Your folder downloads. From then on it stays in sync both ways: you work in it with or without Claude, and your
   changes show up on your other computers.

## Good to know

- **Your sessions.** You switch a session between your computers and your servers, from the web app or the terminal.
  A session runs in one place at a time.
- **Paths.** Each computer keeps its own folder path and user name, such as `/Users/you/app` on a Mac and
  `/home/you/app` on a Linux PC. Lunafold rewrites the paths in the conversation for each machine.
- **Secrets.** Keys, `.env` files and logins stay on each computer, unless you allow a file to sync.
- **File names.** A Mac's disk cannot hold two names that differ only by case, such as `Notes.md` and `notes.md`.
  Lunafold then keeps both files: it gives the second one a new name. That is a conflict copy: a second file beside
  the first.

## Linux and Windows through WSL2

- Lunafold for Linux is built for x86 and ARM.
- On a Windows PC, Lunafold is the Linux build, and it runs inside WSL2.
- Keep your folder in the WSL file system. Lunafold refuses a folder on a Windows drive, under `/mnt/c`, and shows how
  to move it into WSL.
- Windows gives WSL no warning before the PC sleeps. A session there waits until the PC wakes, unless you turned on
  its Auto switch. Then your server takes the session over after a short wait.

## Today

Today Lunafold runs on one Mac, and you build it from source: see [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md). Setup
refuses a computer that is not a Mac, and no command adds a second computer. To see your machines:

```sh
# list your computer and your server
lunafold devices
```

[Security](https://lunafold-snowy.vercel.app/docs/security.md) shows how to remove a machine's access.

## Next

- [Connect a server](https://lunafold-snowy.vercel.app/docs/machines.md): so Claude keeps working while every computer sleeps.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what reaches your other computers, and what never does.
