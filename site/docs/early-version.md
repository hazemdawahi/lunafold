# Try the early version

Run Lunafold today from source, on one Mac and, if you want, one server. The other pages describe it as it launches. Not
here yet: Linux and Windows computers, more machines, picking one per session, other agents, and jobs that outlast
Claude. Also ports, Stop and Start, own copies for parallel sessions, and projects that get ready by themselves.

- **Your Mac:** macOS 13 or later, Go 1.27.5, Node.js 22.19 or later, and Claude Code 2.1.327 or later, signed in.
- **Cloudflare:** an account with R2 turned on, which can need a card. R2 bills past 10 GB. You also need your phone.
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
Drive. For a server, replace `--machine none` with `--own-host user@host --image <ref>`. You can't change either later:

```sh
node setup/dist/cli.js init --dev "$PWD" --folder ~/dev/my-app --machine none
```

- `<ref>` is the older server image: `image.reference` in `release-digests.json`, from the newest GitHub release.
- No SSH to the server? Use `--own-one-liner` instead of `--own-host user@host`, and follow the steps it prints.
- For the server's sign-in, paste an Anthropic API key, or later run `lunafold agent auth set --ssh user@host --now`.
- Scan the QR code with your phone. If setup stops, run its command again. Last, run `lunafold doctor` in a new terminal.

## How it works today

- Start Claude with `lunafold claude` in your folder, so it can move. On a server, its Auto mode becomes Accept edits.
- By default (`lunafold mode auto`) a running session moves to your server when your Mac sleeps. An idle one stays.
- Back at your Mac, tap **Switch to laptop** in the web app or run `lunafold bring-back <sessionId>`. Not in Cloud mode.
- `lunafold mode laptop` keeps sessions on your Mac, `lunafold mode cloud` on your server. The web app can switch too.
- Your phone can't send prompts to a session that's open in a terminal. A question waits 1 hour for your answer.
- What Claude runs in the background ends soon after its reply. A command with a log file and `&` at its end goes on.
- On your server, ask Claude to install what the project needs, such as `node_modules/`. It can't install system packages.
- Did an older build set up your server? Its next update loses files that aren't in the web app yet: look there first.
- Commit on one machine at a time. Delete a folder only while no other machine changes files in it.
- Check a file in the web app before you rely on it: `lunafold status` can say `idle` while files still move.
- If Lunafold can't read a subfolder, its scans fail while status still says `idle`. Move that subfolder out.
- After a network cut of over 45 seconds in a session, hand edits become conflict copies and deleted files come back.

## Repair or remove

- Can't sign in anywhere, or `lunafold doctor` fails `keychain`? Run `node setup/dist/cli.js init --dev "$PWD" --recover`.
  With a server, add `--image <ref>`. It puts your build's hub back, signs out every device, then gives you a new link.
- `lunafold doctor` fails `claude_agent_acp`? Run `node setup/dist/cli.js init --dev "$PWD" --adapter`.
- Remove it once everything synced: `node setup/dist/cli.js uninstall` also prints how to remove your server and hub.

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): when a step or a session fails.
