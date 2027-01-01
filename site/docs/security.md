# Security

Your files stay on your machines and in your own Cloudflare account. There's no Lunafold server and no Lunafold account.

## Who can read what

| Who | Your files | Your `.env` values |
| --- | --- | --- |
| Your computers | All but another computer's private projects | All, but not on a computer that a company manages or somebody else is admin on |
| A server you connected | All but your private projects | Only if you approve it |
| Whoever is root there, or can use Docker there | What that server has | What that server has |
| Whoever gets into your Cloudflare account | All files and older versions, but no project that was private from the start | Only their names. The values are encrypted there |
| A machine you removed | What it had. A computer also reaches your servers until you take its SSH key off them | What it had |

A later change to a `.env` value [doesn't sync between computers](https://lunafold-snowy.vercel.app/docs/env-files.md). Make it on each one.

## Protect these three

1. **Your Cloudflare account.** Cloudflare, and anybody who gets in, can read your files there. Only `.env` values are end-to-end
   encrypted. Whoever gets in can also read your commands and what they printed, hold changes back, and delete the copy there with
   all older versions. Use a strong password and two-factor sign-in.
2. **Your recovery code.** Together with your Cloudflare sign-in, it opens everything.
3. **Your computers.** Lock their screens, and encrypt their disks. Whoever controls one of them counts as you.

## Who gets in

- **A computer** gets in when you approve it on one that you've already set up, or with your recovery code.
- **A server** gets in when you connect it over your own SSH. It gets your folder once you approve that.
- **A browser** gets in from one of your computers. Type `lunafold open`, or click **Open Lunafold** at its icon on a Mac or a
  Windows PC. For another browser, type `lunafold open --new`. You sign in with your fingerprint, face or screen lock. The page
  shows your files, machines and jobs. It changes no file, only settings, such as how long older versions stay.
- **To approve something,** you use your fingerprint, your PIN or your Lunafold password. An agent has none of them.

## What Lunafold can't protect

- **A key in an ordinary file** goes to your hub and every server. Two examples are a token in `.mcp.json` and one in the
  address of a Git remote. [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md) says which files stay.
- **A program that runs as you,** an agent too, can read and change your files. It can also start commands on your other machines.
  There's no sandbox on your computer. It can also show you a fake window, so approve only what you asked for yourself.
- **A server you connected can change your files,** and the change reaches your computers. Settings that start programs by
  themselves, such as `.vscode` and `.mcp.json`, wait for your `lunafold review`. Other code doesn't, and runs when you run it.
- **A hacked machine** keeps what it got. [Remove it, and change your keys](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md).
- **The first time you connect to a server,** you trust the key it shows, as with `ssh`.
- **Lunafold itself** comes from npm and GitHub. Whoever takes over those could change it.
- **Your agent** sends what it reads to its maker, as it does without Lunafold.

There's no outside audit yet. The exact rules are in the repository, under
[`contracts/trust.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/trust.md).

## Next

- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): when one is lost, stolen or hacked.
- [Use your .env values](https://lunafold-snowy.vercel.app/docs/env-files.md): what a server gets, and when.
