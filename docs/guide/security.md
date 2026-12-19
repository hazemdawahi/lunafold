# Safety and security

## Safety

- **Version history.** Every change is recorded with its device and time. Older versions are kept for 30 days (a
  setting; at most 500 versions per file). Restore any version, or a recently deleted file, from the web page; a
  restore is a new change.
- **Conflict copies.** When two devices change the same file, nothing is overwritten: the other version is saved next
  to it, for example `report (conflict from MacBook 2026-12-16 143005).xlsx`. Inside `.git`, one device is the
  authority per repository, and the other device's refs are kept under `refs/lunafold/conflicts/`.
- **Per-file locks.** A file being edited in the browser, open in Office or LibreOffice, or locked by a WebDAV app is
  shown to every device. A WebDAV lock holds back device changes to a file for at most 15 minutes a day.
- **Mass-delete guard.** A folder that suddenly vanishes or empties never syncs its deletes. When one device or app
  deletes more than 50 files or 30% of the folder (whichever is more) within 10 minutes, the deletes wait until you
  confirm them with a passkey check: on the web page, or with `lunafold sync confirm <id>` on the Mac, which asks you
  to approve it on the web page the same way (`lunafold status` shows the id). Until then the files stay everywhere.
  The same guard holds back mass overwrites from the web page, WebDAV apps and the cloud machine.
- **One runner per session.** The router lets exactly one device at a time run a session and refuses the session's
  uploads from any other device, so two sides never run one session.
- **Protected files.** Changes the cloud machine makes to files that make tools run code or change agent behaviour
  (`.claude/`, `.mcp.json`, `.git/config`, `.vscode/` and others) wait on the Mac until you accept them with
  `lunafold review`.

## Security model

- **Your accounts only.** The router, bucket and machine run in your Cloudflare account and your Fly organization or
  host. One deployment has exactly one owner.
- **One credential per boundary.** Each token stays on its device, and the router stores only SHA-256 hashes of
  tokens and passwords.
  - Devices use a device token: on the Mac in the Keychain; on the cloud machine in a root-only file or a Fly secret.
  - The browser uses passkeys only. Web sessions end after 7 days idle or 30 days.
  - WebDAV apps use app passwords, one per device, revocable.
  - The `lunafold` CLI uses one-hour admin tokens that you approve on the web page and that are never written to disk.
- **Claude credentials never leave their device**: not in the bucket, not through the router
  ([where each machine keeps its login](what-syncs.md#never-synced)).
- **Fresh passkey checks.** Adding or removing passkeys, creating app passwords, changing settings, confirming mass
  deletes, purging, writing protected files, and allowing a tool call in a session running on the laptop need a recent
  passkey check. Each one shows up as a security event.
- **A private bucket.** Devices and browsers never get bucket credentials; every byte passes through the Worker.
- **Cloud access.** On Fly.io, the Worker holds one Fly deploy token that expires after a year. It can manage your whole
  Lunafold app on Fly, not just start and stop the machine, and it also reaches your Fly organization's WireGuard
  network and remote builders; narrowing it is planned. Setup's Fly organization token and the Fly token the CLI uses
  to update machine secrets are never stored. Setup does not revoke the organization tokens it creates with flyctl
  (`lunafold-setup`, one in each run), though. The one made in a run that gives the Worker a new deploy token stays
  valid for a year; keep it: the deploy token is made from it, and whether revoking it also revokes that token is not
  documented. The others expire after a day.
- **No inbound connections to the cloud machine.** The runner dials out to the router. Agents run as an unprivileged
  user (`luna`); the runner and its token are root-only.
- **Hardened web page.** A content security policy, user files served as downloads or in sandboxed frames, and hidden
  characters (such as right-to-left overrides) shown visibly in file names and permission prompts.
- **Supply chain.** Release archives are checked against SHA-256 digests shipped inside the npm package and against
  GitHub artifact attestations. The machine image is deployed by digest. It contains no Anthropic software: the machine
  installs Claude Code and Claude's ACP adapter from npm when it first starts, from lockfiles in the image, so each
  package is checked against its recorded hash and no install script runs except Claude Code's own setup step. Setup
  installs the ACP adapter on the Mac from the same lockfile, the same way. npm
  releases use trusted publishing with provenance, except the first, published by hand with two-factor authentication.
  Workflows pin Actions by commit SHA, and builds use lockfiles.
- **Limits.** Agents run with your user's rights and Claude Code's permission modes; Lunafold adds no sandbox.
  `CLAUDE.md` and memory files stay writable from the phone and the cloud machine, so text placed there can steer
  later agent turns. Transcripts can contain secrets an agent displayed
  ([secrets in transcripts](what-syncs.md#secrets-in-transcripts)). On your own machine, treat the host as sensitive
  ([why](hosting.md#your-own-linux-machine-with-docker)).

Details: [contracts/auth.md](../../contracts/auth.md) and
[contracts/architecture.md §2](../../contracts/architecture.md#2-trust-boundaries).
