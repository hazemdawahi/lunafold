# Try the early version

> **Status.** Works today in the early version, on a Mac. The beta adds one command that replaces these steps.

Run today's early version on your Mac: you build it from source, and setup creates your hub and its storage in your
own Cloudflare account. Your hub is the part of Lunafold that runs there. Until the beta, `npx lunafold` prints a
notice and changes nothing.

Today Lunafold runs on one Mac and, if you want, one server, connected during setup. That server gets no GPU access.
It is tested only with a test server in Docker, not yet on a real one. The known gaps are on
[Reliability and known gaps](https://lunafold-snowy.vercel.app/docs/reliability.md).

## What you need

- A Mac with macOS 13 or later, Apple silicon or Intel.
- Node.js 22.19 or later, Claude Code 2.1.327 or later and signed in, and Go 1.27.5 for the build.
- A Cloudflare account with R2, Cloudflare's file storage, turned on. Cloudflare may ask for a payment method.
- Your phone, for your passkey: your face, your fingerprint or your screen lock.
- For a handoff: a server, which is any Linux machine with Docker, and an Anthropic API key for Claude there.

## Decide three things first

Setup refuses to change them later.

1. **The folder to link,** such as `~/dev/my-app`, not your home folder and not a folder in iCloud Drive. All of it
   goes to your server, with your `CLAUDE.md` files and Claude's context. Sessions there pause when the folder is
   larger than 40% of the server's free disk.
2. **A server or not.** Setup connects a server only on its first run. With one, the default mode Auto moves a
   running session to your server while your Mac sleeps. Without one, sessions pause while your Mac sleeps.
3. **Your hub's address.** Without your own domain, your hub gets a `workers.dev` address. Some file apps need your
   own domain: see [Open files in a file app](https://lunafold-snowy.vercel.app/docs/file-apps.md).

## 1. Build it

```sh
# get the code, and go into your copy
git clone https://github.com/hazemdawahi/lunafold.git && cd lunafold
# build the web app
make web-build
# install the hub's packages
cd router && npm ci
# build the hub with setup's version, 0.1.0
./node_modules/.bin/wrangler deploy --dry-run --outdir dist \
  --define 'LUNAFOLD_ROUTER_VERSION:"0.1.0"'
# install the setup program's packages
cd ../setup && npm ci --ignore-scripts
# build setup, then go back to the root of your copy
npm run build && npm run package-assets && cd ..
```

`--dry-run` uploads nothing. 0.1.0 is the version in `setup/package.json`. With another version, setup stops with
`router_version_mismatch`. Keep this copy of the repository: you run setup and uninstall from it.

## 2. Run setup

Run one of these two commands from the root of your copy.

```sh
# early version: no server
node setup/dist/cli.js init --dev "$PWD" \
  --folder <folder> --machine none
```

```sh
# early version: with a server, over SSH
node setup/dist/cli.js init --dev "$PWD" \
  --folder <folder> --machine own \
  --own-host user@host --image <ref>
```

| In the command | What it means |
| --- | --- |
| `--dev "$PWD"` | Builds the `lunafold` command from your copy, with Go. Keep it on every run |
| `<folder>` | The folder to link, such as `~/dev/my-app`. Always pass it: without it, setup offers your copy of Lunafold |
| `user@host` | Your server's SSH address, such as `root@203.0.113.7`, or an alias from `~/.ssh/config`. Setup uses your SSH keys |
| `<ref>` | The server image. Copy `image.reference` from `release-digests.json` in the newest release at `github.com/hazemdawahi/lunafold/releases` |
| `--own-one-liner` | Replaces `--own-host user@host` when your Mac cannot reach the server over SSH: see [Connect a server](https://lunafold-snowy.vercel.app/docs/machines.md) |

No image is built from `main` yet, so the release's image holds older code than your build. No test has tried the
two together yet. Running setup again is safe: run the same command, and setup continues where it stopped.

## 3. Answer setup's questions

| Setup asks | Your answer |
| --- | --- |
| "Name for this space" | Enter keeps the folder's name. The web app shows it |
| "Which Cloudflare Workers plan does your account have?" | Your account's plan: Free, the default, or Paid. Then sign in, in the browser that opens |
| "Have you set the Cloudflare spending limits?" | Asked on the Paid plan only. Set them where setup shows, then answer yes |
| "Serve Lunafold on a custom domain ...?" | Enter, for no: your hub gets a `workers.dev` address. Answer yes only with a domain already in your Cloudflare account |
| "workers.dev subdomain" | Asked when your account has no `workers.dev` subdomain yet. Enter keeps the suggested name, which becomes part of your hub's address |
| "How should the cloud machine sign in to Claude?" | Asked for a server over SSH only. Choose "With an Anthropic API key", not the default, then paste the key |
| A QR code, then "Open the link on this Mac instead?" | Enter, for no. Scan the code with your phone, make your passkey, then answer yes to "Is this you?" |
| "Create an app password ...?" | Enter, for no. An app password lets a file app open your folder |
| "Stay signed in to Cloudflare ...?" | Enter. If setup signed you in, Enter signs you out: any program that runs as you could use that sign-in |

The cloud machine is your server. The QR code's link works once, for 10 minutes.

## 4. Check it

```sh
# in a new terminal: check this Mac
lunafold doctor
# see your hub and your workspace
lunafold status
```

A new terminal finds `lunafold`, because setup added it to your shell's `PATH`. Then `lunafold doctor` prints a fix
under each failed check, and `lunafold status` shows `router: connected` when your Mac reaches your hub. Here
`router` is the command's word for your hub. A build from source prints `lunafold 0.0.0-dev` as its version.

On your phone, open your hub's address, which setup printed at the end, and sign in with your passkey. Then, in a
terminal in your linked folder, start Claude with `lunafold claude`, so that a handoff can move the session.

## Next

- [Continue on another machine](https://lunafold-snowy.vercel.app/docs/handoff.md): your first handoff, step by step.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to check when a step fails.
