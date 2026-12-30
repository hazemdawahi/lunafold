# Security

Your files stay on your machines and in your own Cloudflare account. There's no Lunafold server and no Lunafold account.

## Who can read what

| Who | Your files | Your `.env` values |
| --- | --- | --- |
| Your computers | All of them | All of them |
| A server you connected | All but your private projects | Only after your yes |
| Whoever is root there, or can use Docker there | What that server has | What that server has |
| Whoever gets into your Cloudflare account | All but projects that were always private, with older versions | Stored there only encrypted |
| A machine you removed | What it had | What it had |

## Protect these three

1. **Your Cloudflare account.** Your files aren't encrypted there against somebody who's signed in. Use a strong password and
   two-factor sign-in.
2. **Your recovery code.** Together with your Cloudflare sign-in, it opens everything.
3. **Your computers.** Lock their screens, and encrypt their disks. Whoever controls one of them counts as you.

## Who gets in

- **A computer** gets in after a yes on one that's in already, or with your recovery code.
- **A server** gets in when you connect it over your own SSH. It gets your folder after your yes.
- **For a yes,** you use your fingerprint, your PIN or a password. An agent has none of them. Say yes only when you asked for
  something yourself.

## What Lunafold can't protect

- **A program that runs as you,** an agent too, can read and change your files. It can also start commands on your other
  machines. There's no sandbox on your computer.
- **A server you connected can change your files,** and the change reaches your computers. A change that could run a program
  there, such as in `.vscode` or `.mcp.json`, waits for your `lunafold review`.
- **A hacked machine** keeps what it got. [Remove it, and change your keys](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md).
- **The first time you connect to a server,** you trust the key it shows, as with `ssh`.
- **Lunafold itself** comes from npm and GitHub. Whoever takes over those could change it.
- **Your agent** sends what it reads to its maker, as it does without Lunafold.

There's no outside audit yet. The exact rules are in the repository, under
[`contracts/auth.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/auth.md).

## Next

- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): when one is lost, stolen or hacked.
- [Use your .env values](https://lunafold-snowy.vercel.app/docs/env-files.md): what a server gets, and when.
