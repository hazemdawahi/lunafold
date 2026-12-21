# Try the early version

Run Lunafold today on one Mac, plus one server if you want, built from source. You need:

- macOS 13 or later, with Go 1.27.5, Node.js 22.19 or later, and Claude Code 2.1.327 or later, signed in.
- A Cloudflare account with R2 turned on, and your phone.
- For a server: Linux with Docker that your SSH user can run, or `sudo` without a password, and an Anthropic API
  key. It has no GPU, and runs an image older than your build, untested with it. No real server has been tested yet.

## Build and set up

```sh
git clone https://github.com/hazemdawahi/lunafold.git && cd lunafold
make web-build
# build the hub; --dry-run uploads nothing
cd router && npm ci && ./node_modules/.bin/wrangler deploy --dry-run \
  --outdir dist --define 'LUNAFOLD_ROUTER_VERSION:"0.1.0"'
cd ../setup && npm ci --ignore-scripts
npm run build && npm run package-assets && cd ..
# set up without a server
node setup/dist/cli.js init --dev "$PWD" --folder ~/dev/my-app --machine none
# or with one, over SSH; without SSH, use --own-one-liner instead of --own-host
node setup/dist/cli.js init --dev "$PWD" --folder ~/dev/my-app \
  --own-host user@host --image <ref>
```

- Pick a folder such as `~/dev/my-app`, not your home folder or iCloud Drive. Setup can't change the folder, the
  server or your hub's address later.
- `<ref>` is `image.reference` in `release-digests.json`, from the newest GitHub release.
- For the server's sign-in, choose "With an Anthropic API key". Then scan the QR code with your phone.
- If setup stops, run the same command again. Then, in a new terminal, run `lunafold doctor` to check it all.

## How it works today

- Start Claude with `lunafold claude` in your folder, so its session can move.
- Auto, the default mode, moves a running session to your server when your Mac sleeps. An idle one stays on your Mac.
- Back at your Mac, tap **Switch to laptop** in the web app to bring the session back.
- `lunafold mode laptop` keeps sessions on your Mac, and `lunafold mode cloud` keeps them on your server.
- Commit on one machine at a time. Delete a folder only while no other machine changes files in it.
- Before you rely on a file, check it in the web app. `lunafold status` can say `idle` while files still move.
- Keep folders Lunafold can't read out of your folder: they make its scans fail, while status still says `idle`.
- After a network cut of over 45 seconds in a session, hand edits become conflict copies and deleted files come back.
- Updating Lunafold on your server loses the files it hadn't uploaded yet.

## Repair or remove

```sh
# lost every passkey, or doctor fails keychain
node setup/dist/cli.js init --dev "$PWD" --recover
# doctor fails adapter
node setup/dist/cli.js init --dev "$PWD" --adapter
# remove it from this Mac; --purge also deletes ~/.lunafold
node setup/dist/cli.js uninstall
```

Check first that your last change synced. Uninstall then prints the commands that remove your server and your hub.

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): when a step or a session fails.
