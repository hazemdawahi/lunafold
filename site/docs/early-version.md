# Try the early version

Run Lunafold today from source, on your Mac and Linux computers and, if you want, one server. The other pages describe it
as it launches. Not here yet: Windows computers, more servers, other agents, and jobs that outlast Claude. Also ports,
Stop and Start, own copies for parallel sessions, and projects that get ready by themselves.

- **Your computer:** macOS 13 or later, or Linux, with Go 1.27.5, Node.js 22.19 or later, and Claude Code 2.1.327 or later.
- **Cloudflare:** an account. Setup opens the page to turn on R2, which can need a card. R2 bills past 10 GB.
- **A server, if you want one:** Linux, Docker your SSH user can run (or `sudo` with no password), an Anthropic API key.
  No Claude plan, GPU, Auto mode or Bypass permissions there yet. It's untested with your build and on any real server.

## Build and set up

```sh
git clone https://github.com/hazemdawahi/lunafold.git && cd lunafold
make web-build
# build the hub; --dry-run uploads nothing
cd router && npm ci && ./node_modules/.bin/wrangler deploy --dry-run \
  --outdir dist --define 'LUNAFOLD_ROUTER_VERSION:"0.1.0"'
cd ../setup && npm ci --ignore-scripts
npm run build && npm run package-assets && cd ..
```

Keep this folder: repair and removal run from it. Sync a folder such as `~/dev/my-app`, not your home folder or iCloud
Drive. For a server, add `--own-host user@host --image <ref>` now: you can't add one later.

```sh
node setup/dist/cli.js init --dev "$PWD" --folder ~/dev/my-app
```

- `<ref>` is the older server image: `image.reference` in `release-digests.json`, from the newest GitHub release.
- No SSH to the server? Use `--own-one-liner` instead of `--own-host user@host`, and follow the steps it prints.
- For the server's sign-in, paste an Anthropic API key, or later run `lunafold agent auth set --ssh user@host --now`.
- Scan the QR code with your phone. If setup stops, run its command again. It goes on from there.
- Another computer? Build Lunafold there too, then run `node setup/dist/cli.js join --dev "$PWD"`. Your files and
  conversations come along. Your Claude settings don't yet, and nobody has tried it on two real computers.

## How it works today

- Start Claude with `lunafold claude` in your folder, so it can move. On a server, its Auto mode becomes Accept edits.
- Your Mac's sessions wait while it sleeps. To move one, tap its machine. `lunafold bring-back <sessionId>` brings one back.
- A new session starts where the project's last one ran. For a new project, the web app's settings name the machine.
- Your phone can't send prompts to a session that's open in a terminal. A question waits 1 hour for your answer.
- What Claude runs in the background ends soon after its reply. A command with a log file and `&` at its end goes on.
- On your server, ask Claude to install what the project needs, such as `node_modules/`. It can't install system packages.
- Did an older build set up your server? Its next update loses files that aren't in the web app yet: look there first.
- Two machines committed on one branch? Both stay. Commit your files, then merge a branch like `main-from-MacBook-1a2b3c4d`.
- `lunafold status` can say `idle` while files still move, or while it can't read a subfolder: move that one out. Check a
  file in the web app before you rely on it. Delete a folder only while no other machine changes files in it.

## Repair or remove

- Can't sign in anywhere, or `lunafold doctor` fails `keychain`? Run `node setup/dist/cli.js init --dev "$PWD" --recover`.
  With a server, add `--image <ref>`. It signs out every device, deletes every passkey and shows a new code to scan.
- `lunafold doctor` fails `claude_agent_acp`? Run `node setup/dist/cli.js init --dev "$PWD" --adapter`.
- Remove it once everything synced: `node setup/dist/cli.js uninstall` also prints how to remove your server and hub.

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): when a step or a session fails.
