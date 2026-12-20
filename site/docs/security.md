# Security

> **Status.** Works today in the early version. The beta adds secrets for your servers, approved once.

Your code, `CLAUDE.md` files and Claude's context live only in your Cloudflare account and on your machines: there
is no Lunafold server.

## Where your data lives

- **No Lunafold account.** Your hub, the part of Lunafold in your own Cloudflare account, has one owner, you, and
  no sign-up.
- **Your files,** `CLAUDE.md` files, the conversation and Claude's context are in your hub's private storage and on
  each machine you connected. Whoever controls your Cloudflare account or one of those machines can read them.
- **Your Cloudflare account is the root of trust.** Whoever controls it can read your storage and take over your
  hub. Lunafold does not encrypt your files with a key of your own.
- **Secrets stay put.** Logins, keys and `.env` files stay on their machine: see [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md).

## How each part signs in

| Who | Signs in with | Kept in | Ends |
| --- | --- | --- | --- |
| Your computer | Its own token | The macOS Keychain | When you revoke the computer |
| Your server | Its own token | A file that only root can read, in Lunafold's container | When you revoke the server |
| You, in the web app | A passkey: your face, your fingerprint or your screen lock | Your phone or your password manager | After 7 days without use, 30 days at most |
| A file app | An app password, one per app | That app | When you delete the app password |

Setup connects your first passkey and your server with codes that work once. The passkey's code works for 10
minutes. When you have made the passkey, setup asks "Is this you?". The server's code works for one hour. Every
machine connects out to your hub, encrypted.

## When the web app asks for your passkey again

Unless you used your passkey in the last 5 minutes, the web app asks for it again before a risky step. Such steps
change your passkeys, app passwords, settings, machines, browsers or protected files. Confirming a mass delete,
erasing a file and approving a request from the `lunafold` command are risky steps too. To allow a tool call for a session on your computer, your passkey check must
be from the last 15 minutes.

## What a server can do

- **It opens no port.** A server connects out to your hub, and nothing connects in.
- **Claude's sign-in skips your hub.** Setup sends it over SSH, or you type it at a prompt on the server. The server
  keeps it in plain text in `~/.lunafold/machine.env`, which only the user who installed Lunafold can read.
- **Claude is not root.** On a server, Claude runs as the normal user `luna`. Only root can read Lunafold's token.
- **Your permission rules come along.** A command you allowed in Claude Code on your computer runs on the server
  without asking, and your hooks run there too. A server keeps the rules it has and adds yours. So a rule you
  remove on your computer stays allowed on a server that has it.
- **Risky changes wait for you.** A server's change to a protected file, such as `.claude/`, `.mcp.json`,
  `.git/config` or `.vscode/`, waits until you accept it with `lunafold review` on your computer.
- **Treat your server as sensitive.** Anyone in its `docker` group is root there and can read Claude's sign-in.
  Claude can read it too.

## Risks to know

- **No sandbox.** Claude runs with its user's rights and Claude Code's permission modes. Lunafold adds nothing.
- **Text can steer Claude.** `CLAUDE.md` files and Claude's memory stay writable from the web app and from servers,
  because Claude needs them everywhere. Text placed there can steer later replies.
- **Secrets in a conversation.** A secret that Claude prints, for example with `cat .env`, syncs with the
  conversation.
- **Other programs.** Any program that runs as you can read your computer's token in the Keychain.

## If a machine or a passkey is lost

1. Revoke the lost machine in the web app, under Devices, or with these commands. The second one prints a link and
   a code: approve it in the web app. Your hub closes the machine's connection at once.

   ```sh
   # your machines and their ids
   lunafold devices
   # end a machine's access
   lunafold devices revoke <deviceId>
   ```

2. If you lost every passkey, or think someone else got in, run setup again with `--recover`. Run it in the folder
   where you cloned Lunafold:

   ```sh
   # take your Lunafold back
   node setup/dist/cli.js init \
     --dev "$PWD" --recover
   ```

Recovery uses your Cloudflare sign-in as proof that you are the owner. It ends every token, web session, app
password and unused code, gives this computer a new token, and asks which passkeys are yours. Your files, their
history and your sessions stay. Your browsers and file apps must sign in again.

For a server over SSH, setup asks for Claude's sign-in again and installs the server again. For a server you
connected with a pasted line, setup prints the steps again: run them on the server.

## In the beta

- **Another computer.** You run `npx lunafold join <hub-address>` on it, then type on your phone the code that it
  prints.
- **A Linux computer** keeps its token in a file that only you can read.
- **Secrets for a server.** Claude finds the values a project needs, and you approve them once for that server. Or
  you turn on full auto: a mode in which nothing asks, off by default, and turned on with your passkey. The values
  go to that server only, sealed so that your hub cannot read them.

## Details

- **No direct access to storage.** Machines and browsers never get your storage's credentials. Every read and write
  goes through your hub.
- **Hashes only.** Your hub stores a SHA-256 hash of each token and app password, and the public key of each passkey.
- **Wrong tries are limited.** After 20 failed sign-ins, 10 wrong codes or 10 wrong app passwords from one address in
  15 minutes, your hub refuses more wrong tries from that address. A correct one still passes.
- **Pinned software.** The server image is pinned by its digest and holds no Anthropic software. A server installs
  Claude Code from npm at its first start, from a lockfile with a hash for each package.
- **Reviews.** No outside audit yet. The rules are in [`contracts/auth.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/auth.md).

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what is synced, and what never leaves a machine.
- [Reliability and known gaps](https://lunafold-snowy.vercel.app/docs/reliability.md): what happens to your work when something fails.
