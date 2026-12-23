# Security

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Your code and Claude's conversations stay in your own Cloudflare account and on your own machines. There's no Lunafold
server and no Lunafold account. Claude Code still sends what it reads to Anthropic, as it does now. Whoever controls
your Cloudflare account, or one of your machines, can read your files.

## How each part signs in

| Who | Signs in with | Until |
| --- | --- | --- |
| You, in the web app | Your face, fingerprint or screen lock | 7 days without use, and 30 days at most |
| A computer | Its own token, in the Keychain on a Mac, or in a file only you can read on Linux | You revoke it |
| A server | Its own token, which only root can read | You revoke it |
| A file app | Its own app password | You delete that password |

A new computer joins only once you approve it on your phone.

## On a server

- Lunafold runs in one container, `lunafold-machine`. It connects out to your hub, encrypted, and opens no port.
- Claude can install what a project needs, in an area of its own. Lunafold's token stays out of its reach. Lunafold asks
  you once per server, because its container then runs with fewer of Docker's protections.
- Your allowed commands and hooks are copied from your computer. A command you remove there stays allowed on the server.
- Claude signs in there itself, with your Claude plan. Lunafold never sees, stores or copies that login. An API key, if
  you choose one, stays in plain text in `~/.lunafold/machine.env`, and never passes through your hub.
- The programs Claude runs there can read that login or key. So can the server's first user, and anyone who can run
  Docker there. Connect only a server you trust. Your claude.ai connectors stay off on it.
- Every program there can read the project secrets you approved for that server. Your hub can't.
- A change to a file that runs code or steers Claude, such as `.mcp.json`, waits for `lunafold review` on your computer.

## Know the risks

- There's no sandbox on your computer: Claude runs with your rights and Claude Code's permission modes.
- In Bypass permissions nothing asks before Claude runs a command. You allow it once, with your face, fingerprint or
  screen lock, and every machine checks that itself.
- Whoever gets into your hub or your unlocked phone can then use it on all your machines. Turn it off in the settings.
- Your phone asks you to trust a folder's hooks and MCP servers, unless Claude Code already trusts that folder on your
  computer. It asks again when one is new or changed. It compares the commands, not the scripts they start.
- Text in a `CLAUDE.md` file or in Claude's memory can steer later replies, and every machine can change both. In Auto
  mode it can even allow a command, so your phone first asks you to trust the project.
- A notification shows the project and the machine on your lock screen, but no command, file or reply. Your browser's
  maker delivers it and can't read it. A browser keeps ringing after its sign-in ends: remove it in the app's settings.
- Any program that runs as you can read your computer's token.
- There's no outside audit yet. The rules are in [`contracts/auth.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/auth.md).

## Lost a machine or your phone

Revoke a lost machine in the web app, under **Devices**. Or run `lunafold devices`, which shows its id, then
`lunafold devices revoke <deviceId>`. Approve with the link that it prints.

For a lost server, sign Claude out too: on claude.ai, under **Settings**, **Account**, **Where you're logged in**, log
out its **Claude Code** entry. Not there? Delete it under **Settings**, **Claude Code**. Delete its API key, if any, in
Anthropic's Console. For a lost phone, delete its passkey in the web app, under **Passkeys**: its notifications end too.

Can't sign in, or think someone else runs your hub? Run `npx lunafold init --recover`. You sign in to Cloudflare, it puts
Lunafold's own code back on your hub, and it signs out every machine, browser and file app. Your files stay.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what leaves a machine, and what never does.
