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
- Claude's API key stays in plain text in `~/.lunafold/machine.env`, and never passes through your hub. Anyone who
  can run Docker there can read it, and so can Claude. Connect only a server you trust.
- Every program there can read the project secrets you approved for that server. Your hub can't.
- Some files can run code or steer the agent, such as `.mcp.json`. A change Claude makes to one there waits for
  `lunafold review` on your computer.

## Know the risks

- There's no sandbox on your computer: Claude runs with your rights and Claude Code's permission modes.
- Your phone asks you to trust a folder's hooks and MCP servers, unless Claude Code already trusts that folder on your
  computer. It asks again when one is new or changed. It compares the commands, not the scripts they start.
- Text in a `CLAUDE.md` file or in Claude's memory can steer later replies, and every machine can change both.
- A notification shows the project and the machine on your lock screen, but no command, file or reply. Your browser's
  maker, such as Apple or Google, delivers it and can't read it.
- A browser keeps ringing after its sign-in ends. To stop it, remove it in the web app's settings.
- Any program that runs as you can read your computer's token.
- There's no outside audit yet. The rules are in [`contracts/auth.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/auth.md).

## Lost a machine or your phone

Revoke a lost machine in the web app, under **Devices**. Or do it in a terminal, and approve with the link it prints:

```sh
# find its id, then end its access
lunafold devices
lunafold devices revoke <deviceId>
```

For a lost phone, delete its passkey in the web app, under **Passkeys**. That ends its notifications too.

Can't sign in anywhere? Run `npx lunafold init --recover`. It asks you to sign in to Cloudflare, then signs out every
machine, browser and file app. Your files stay.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what leaves a machine, and what never does.
