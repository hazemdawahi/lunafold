# How it works

```mermaid
flowchart LR
  subgraph mac["Your Mac"]
    cc["Claude Code"]
    daemon["lunafold daemon"]
  end
  subgraph cf["Your Cloudflare account"]
    worker["Worker: router, web page, WebDAV"]
    control["Durable Object: modes, leases, file index, history"]
    bucket[("R2 bucket")]
  end
  subgraph cloud["Your Fly.io app or Linux host"]
    runner["lunafold runner"]
    agent["Claude Code"]
  end
  phone["Phone: web page, WebDAV app"]
  cc -- "hooks, ACP" --> daemon
  daemon -- "files, agent state, live events" --> worker
  runner -- "files, agent state, live events" --> worker
  phone -- "passkey, app password" --> worker
  worker --- control
  worker --- bucket
  control -. "start, stop (Fly)" .-> runner
  runner -- "ACP" --> agent
```

1. The daemon on the Mac watches the folder and Claude Code's files. It uploads changed chunks to the bucket through
   the Worker and commits each change to the Durable Object. The Durable Object keeps the file index and the history,
   and tells the other devices.
2. The Durable Object decides which device runs each session, from the [mode](modes.md) and whether the Mac is awake.
   Only the holder of a session's lease may run it or upload its state.
3. When the Mac sleeps, the daemon finishes uploading and releases its sessions. The router starts the machine, which
   downloads up to the point the Mac reached and resumes each session through the Claude Code adapter for the
   [Agent Client Protocol](https://github.com/agentclientprotocol/agent-client-protocol) (ACP).
4. When the Mac wakes, sessions on the machine stay there until you switch them; a switch makes the machine flush and
   release, and the Mac syncs in and resumes. A switch waits for the machine's reply to end, or stops it and the Mac
   continues it. When the machine stops by itself, no session stays there any more.
5. Live chat events go from the device running the session, through the router, to the web page. Prompts and
   approvals from the phone go back the same way.
6. Paths differ per machine. Devices store their paths as placeholders, and each device puts back its own.

The full specification is in [contracts/](../../contracts/README.md); the design is in [docs/DESIGN.md](../DESIGN.md).
See also [what syncs](what-syncs.md) and [safety and security](security.md).
