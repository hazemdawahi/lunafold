# Modes and handoff

| Mode | Sessions run on |
|---|---|
| **Auto** (default) | the Mac while it is on and awake, the cloud machine otherwise |
| **Laptop** | always the Mac; while it sleeps, sessions pause instead of using the cloud |
| **Cloud machine** | always the cloud machine (on Fly.io you can resize it for heavy work); prompts typed into `claude` on the Mac are blocked with a message |

Switch at any time on the web page or with `lunafold mode auto`, `lunafold mode laptop` or `lunafold mode cloud`.
The mode never changes by itself.

## Auto mode

- **The Mac goes to sleep** (lid closed, sleep, shutdown or logout). The daemon has up to 20 seconds to upload the
  folder's changes and the session's state, then releases the session. The router starts the cloud machine, which
  syncs up to that point and resumes the session from where it was. A turn that was cut off is continued.
- **The Mac wakes up.** A session running in the cloud comes back at the end of its current turn. To bring it back at
  once, use "Bring back to laptop" on the web page, `lunafold bring-back <sessionId>` or
  `lunafold claude --resume <sessionId>`.
- **The Mac drops off without sleeping** (crash, network loss). Its hold on the session expires after a minute and the
  cloud machine takes over. Edits the Mac makes in that session's folder after that become conflict copies.

## Claude Code in a terminal

`lunafold claude` runs Claude Code so that a handoff can stop and restart it cleanly. Plain `claude` works too:
Lunafold follows it through hooks. A terminal whose session moved elsewhere tells you to resume with
`lunafold claude --resume <sessionId>`.

## Other commands on the Mac

- `lunafold status`: connection, mode, sync and held deletes
- `lunafold sessions`: lists your sessions
- `lunafold review`: accept or reject the cloud machine's changes to protected files ([safety](security.md#safety))
- `lunafold doctor`: checks the install (config, Keychain, daemon, router, hooks, Node.js, Claude Code and its
  sign-in, the ACP adapter)

How the router picks the device for each session: [how it works](how-it-works.md).
