# What syncs

Your folder and Claude Code's state sync live to a bucket in your Cloudflare account.

| What | Details |
|---|---|
| Your folder | every file, including uncommitted work and the `.git` directory; `.gitignore` and `.lunafoldignore` apply; caches such as `node_modules/`, `.venv/` and `__pycache__/` are skipped |
| Session history | each Claude Code session whose working directory is inside the folder: transcript (including compaction summaries), tool results, file checkpoints, subagent and workflow files; sessions active in the last 14 days first, older ones on demand |
| Instructions and memory | `CLAUDE.md` files, project and agent memory |
| To-dos and plans | Claude Code's task lists and plans |
| Your Claude Code setup | copied from the Mac to the cloud machine: settings (secrets removed), skills, slash commands, agents, output styles, rules, plugins, MCP server configuration |
| Your tools | the list of your global npm packages and your own `~/.lunafold/machine-setup.sh`, installed and run on the cloud machine |

Paths are rewritten per machine ([how it works](how-it-works.md)).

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
