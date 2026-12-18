# What syncs

Your folder and Claude Code's state sync live to a bucket in your Cloudflare account.

| What | Details |
|---|---|
| Your folder | every file, including uncommitted work and the `.git` directory; `.gitignore` and `.lunafoldignore` apply; caches such as `node_modules/`, `.venv/` and `__pycache__/` are skipped |
| Session history | each Claude Code session whose working directory is inside the folder: transcript (including compaction summaries), tool results, file checkpoints, subagent and workflow files; sessions active in the last 14 days first, older ones on demand |
| Instructions and memory | `CLAUDE.md` files, project and agent memory |
| To-dos and plans | Claude Code's task lists and plans |
| Your Claude Code setup | copied from the Mac to the cloud machine: settings (secrets removed), skills, slash commands, agents, output styles, rules, plugins, MCP server configuration |
| Your tools | the list of your global npm packages, installed on the cloud machine, and your own `~/.lunafold/machine-setup.sh`, run there at every start ([below](#your-setup-script)) |

Paths are rewritten per machine ([how it works](how-it-works.md)).

## Your setup script

`~/.lunafold/machine-setup.sh` runs on the cloud machine at every start of the machine, as its user `luna`, in the
background for at most 15 minutes, with its output in `/data/logs/machine-setup.log` there (each run starts with a
line giving its start time and the script's SHA-256; once the log is over 10 MB it becomes `machine-setup.log.1` at the
next run); if it still runs at the time limit or when the machine stops, it and what it started get a stop signal and
are killed at most 4 seconds later if still running (a program it starts in a process group of its own, with
`setsid`, is not stopped). Behind a proxy it gets the cloud machine's `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` and
`NODE_EXTRA_CA_CERTS`, as npm there does. A failure shows as a warning on the web page's status screen. A Fly machine
starts from a fresh copy of its image every time (your own machine at every image update), so what the script
installed is gone and it installs it again: write it so it is safe to run again, for example
`command -v rg >/dev/null || …`. A session that starts as soon as the machine is up may
run before the script has finished. Your global npm packages stay on the machine's volume and are installed only when
missing.

## Never synced

- **Logins and secrets as files.** Claude Code's credentials, Lunafold's own tokens, and secret files in your folder:
  `.env` and `.env.*` (except `.env.example`, `.env.sample` and `.env.template`), keys and certificates (`*.pem`,
  `*.key`, `*.p12`, `id_rsa*` and others), `.npmrc`, `.netrc`, `.aws/`, `.ssh/`, `credentials.json`, Terraform state
  and variables, and the rest of the list in
  [contracts/state.md §10.3](../../contracts/state.md#103-never-synced-project-files). The router refuses these paths
  too, and `.git/hooks/` never syncs.
- **Each machine keeps its own login:** the Mac in the Keychain, a Fly machine in Fly's encrypted app secrets, your
  own machine in an env file only its owner can read (mode 0600).
- **Secret-looking settings.** Environment entries in Claude Code settings, and MCP server environment entries and
  headers, whose name or value looks like a secret are removed before upload. The web page lists them by name as
  "needs a secret on the cloud machine".
- **Device-local Claude Code state:** caches, shell snapshots, IDE files, telemetry, and anything Lunafold does not
  know.

To sync a file from the never-synced list anyway, run `lunafold spaces allow-secret <space> <pattern>` on the Mac.
Such files are stored in your bucket but written only to laptops, never to the cloud machine.

## Secrets in transcripts

Secrets are never synced as files, but agent transcripts can contain secrets an agent displayed (for example the
output of `cat .env`). Transcripts are uploaded byte for byte, because resuming a session needs them exact. Two things
narrow this:

- Each device replaces its own secrets (its Lunafold token, its Claude credential) with placeholders before upload.
- The chat shown on the web page is redacted before it leaves the device. Text that matches known secret patterns
  (API keys such as `sk-ant-…` or `ghp_…`, AWS keys, private keys, JWTs and others) becomes `[redacted:…]`, and tool
  calls on never-synced files show `[never-synced file]`.

A file that synced by mistake can be purged from its history on the web page. More on credentials:
[security](security.md#security-model).
