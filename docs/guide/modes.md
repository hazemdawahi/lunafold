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

`lunafold claude` runs Claude Code so that a handoff can interrupt a running turn cleanly. When a session open in
`lunafold claude` comes back to the Mac (from the cloud machine after the Mac woke, a mode change or "bring back", or
in laptop mode after the Mac slept), Lunafold restarts Claude Code in that terminal with `--resume`, and a turn that
was cut off is continued. Meanwhile the terminal says "this session continued on the cloud machine; continuing here
with its work": wait a moment, Claude Code comes back by itself (if you exit instead, the session continues in
Lunafold's daemon). When the Mac sleeps in laptop mode, no other device takes the session, so the terminal says "this
terminal no longer runs this session", then "continuing this session here" once the Mac wakes. Prompts from the web
page or your phone that are still waiting when the session comes back run in Lunafold's daemon instead, and the
terminal tells you how to continue there. A session that no terminal has open continues in the daemon, and once you
close the terminal, new prompts from the web page or your phone run there too.

Plain `claude` works too: Lunafold follows it through hooks, but cannot restart it. A plain `claude` still open on a
session that comes back keeps the session paused until you close it. Once you exit a plain `claude`, new prompts from
the web page or your phone run in Lunafold's daemon. To continue in a terminal, or when a terminal says its session
moved elsewhere, run `lunafold claude --resume <sessionId>`.

## Other commands on the Mac

- `lunafold status`: connection, mode, sync and held deletes
- `lunafold sync confirm <id>`: applies deletes the mass-delete guard holds back, once you approve the request on the
  web page; `lunafold sync reject <id>` drops them and the files come back. `lunafold status` shows the id
  ([safety](security.md#safety))
- `lunafold sessions`: lists your sessions
- `lunafold machine`: the cloud machine's state. `lunafold machine size` lists the sizes with their prices;
  `lunafold machine size small|medium|large`, `lunafold machine start` and `lunafold machine stop` do what the
  Status screen's machine card does, once you approve the request on the web page. If Claude is working, a resize or
  stop asks first (`--yes` answers yes in scripts).
- `lunafold review`: accept or reject the cloud machine's changes to protected files ([safety](security.md#safety))
- `lunafold doctor`: checks the install (config, Keychain, daemon, router, hooks, Node.js, Claude Code and its
  sign-in, the ACP adapter)

How the router picks the device for each session: [how it works](how-it-works.md).
