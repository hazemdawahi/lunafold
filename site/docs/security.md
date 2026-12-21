# Security

Your code and the agent's context stay in your own Cloudflare account and on your own machines. There's no Lunafold
server and no Lunafold account. So whoever controls that account, or one of your machines, can read your files.

## How each part signs in

| Who | Signs in with | Until |
| --- | --- | --- |
| Your computer | Its own token, in the macOS Keychain | You revoke it |
| Your server | Its own token, which only root can read | You revoke it |
| You, in the web app | Your passkey | 7 days without use, and 30 days at most |
| A file app | Its own app password | You delete that password |

## On a server

- Lunafold runs in one container, `lunafold-machine`. It connects out to your hub, encrypted, and opens no port.
- Claude runs as a normal user, not root. Your allowed commands and your hooks are copied from your computer.
- A server also keeps the rules it has, so a rule you remove on your computer stays allowed there.
- Claude's API key stays in plain text in `~/.lunafold/machine.env`, and never passes through your hub. Anyone who
  can run Docker there can read it, and so can Claude. Connect only a server you trust.
- Changes Claude makes there to protected files, such as `.mcp.json`, wait for `lunafold review` on your computer.

## Know the risks

- There's no sandbox: Claude runs with its user's rights and Claude Code's permission modes.
- Text in a `CLAUDE.md` file or in Claude's memory can steer later replies, and every machine can change both.
- Any program that runs as you can read your computer's token.
- There's no outside audit yet. The rules are in [`contracts/auth.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/auth.md).

## Lost a machine or a passkey

Revoke a lost machine in the web app, under **Devices**. Or do it in a terminal, and approve with the link it prints:

```sh
# find the machine's id, then end its access
lunafold devices
lunafold devices revoke <deviceId>
```

Lost every passkey? Run setup again with `--recover`, as on [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md). It asks you to
sign in to Cloudflare, then signs out every machine, browser and file app. Your files stay.

## In the beta

A new computer joins only once you approve it on your phone.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what leaves a machine, and what never does.
