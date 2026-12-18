<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/lunafold-logo-dark.svg">
    <img src="docs/brand/lunafold-logo-light.svg" alt="Lunafold" width="340">
  </picture>
</p>

<p align="center"><b>Link a folder to your own cloud or server. Switch any time.</b></p>

Claude Code works in it on your Mac or on your cloud machine. Close the laptop and the session keeps going there;
open it and the session comes back.

<!-- Demo video goes here (docs/PLAN.md "Launch"). -->

- **Your cloud or server.** A Fly.io machine that stops when idle, so you pay only while it runs, or any Linux
  machine with Docker. Files sync through your own Cloudflare account. No Lunafold service, no sign-up.
- **Easy switch.** Laptop, Cloud or Auto (the Mac while it's awake, the cloud while it sleeps), from your phone or
  with `lunafold mode`.
- **Your phone.** Watch, chat and approve on a passkey-protected web page; open the files in any WebDAV app.

> [!NOTE]
> **Pre-release:** not yet published or run with the real Claude Code ([status](docs/guide/development.md#status)).

## Setup

You need a Mac with Node.js 22.19+ and Claude Code 2.1.327+, a Cloudflare account with R2, and for the cloud
machine a Fly.io account or a Linux machine with Docker. In the folder, run:

```sh
npx lunafold@<version> init
```

No version is published yet ([setup guide](docs/guide/setup.md)).

## More

[Modes](docs/guide/modes.md) · [What syncs](docs/guide/what-syncs.md) · [Phone and file apps](docs/guide/access.md) ·
[Hosting and costs](docs/guide/hosting.md) · [Safety and security](docs/guide/security.md) ·
[How it works](docs/guide/how-it-works.md) · [Development](docs/guide/development.md)

License: to be decided; the plan is open source and free to self-host ([docs/PLAN.md](docs/PLAN.md)).
