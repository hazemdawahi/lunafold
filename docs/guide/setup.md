# Setup

Setup runs on your Mac, takes about 5 minutes and creates everything in your own accounts.

## What you need

- A Mac with macOS 13 or later (Apple silicon or Intel), Node.js 22.19 or later and Claude Code 2.1.327 or later.
- A Cloudflare account with R2 enabled. In the dashboard, open Storage & databases → R2; the checkout may ask for a
  payment method.
- For the cloud machine, a Fly.io account or your own Linux machine with Docker. You can also run without a cloud
  machine; sessions then pause while the Mac sleeps ([hosting choices](hosting.md#cloud-machine)).
- For the cloud machine, a Claude subscription or an Anthropic API key. With a subscription, setup can run
  `claude setup-token` for you.
- Optional: the GitHub CLI (`gh`), signed in, so setup also verifies the release's GitHub attestation.

## Run it

In the folder you want to sync, run:

```sh
npx lunafold@<version> init
```

`<version>` is the exact version of a release, such as `0.1.0`. To sync another folder, pass
`--folder <path>`.

## The steps

1. **Pick your folder.** Use one outside iCloud Drive, such as `~/lunafold`: iCloud can swap its files for
   placeholders, which breaks the sync. Setup asks first for a folder in iCloud Drive, which includes Desktop and
   Documents when iCloud syncs them.
2. **Cloudflare.** Sign in through Wrangler (kept in the macOS keyring) or with a scoped token in
   `CLOUDFLARE_API_TOKEN`. Choose Workers Free or Paid; on Paid, setup asks you to set spending limits in the
   dashboard. Choose the address: your `workers.dev` subdomain or a custom domain. Setup creates a private R2 bucket.
3. **Cloud machine.**
   - Fly.io: setup needs an org token for a few minutes and never stores it. At a terminal `flyctl` makes it by
     default: setup installs `flyctl` with Homebrew when it is missing and Homebrew is installed (it stays installed),
     then signs you in in the browser if needed. Without `flyctl` and Homebrew you paste a token, and you can always
     paste one instead; setup also asks for one when a step fails or the sign-in takes more than 10 minutes. Without
     a terminal setup neither installs `flyctl` nor signs you in. Setup creates the app, an encrypted volume and the
     machine in the nearest region, and gives the router one app-scoped Fly token with an expiry.
   - Your own machine: setup installs the container over SSH, or prints a command to paste on the host.
4. **Connect your agent.** A token from `claude setup-token` or an API key goes from memory straight into the cloud
   machine's secrets; it is not stored on the Mac. Setup then:
   - installs the `lunafold` app on the Mac, checked against the SHA-256 digests shipped in the npm package, and with
     `gh attestation verify` when `gh` is available
   - installs Claude's ACP adapter with npm (about 80 MB, in `~/.lunafold/agents/`) from the lockfile the cloud machine
     uses. Through it your Mac runs, with your own Claude Code, the sessions you start from your phone and those you
     switch back from the cloud machine. Without npm or a network connection setup warns and goes on; run setup again
     to install it. Behind a proxy, setup passes `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` and `NODE_EXTRA_CA_CERTS` on
     to npm, and none of your npm settings
   - deploys the router
   - keeps the Mac's device token in the Keychain
   - installs the Claude Code hooks and a launchd agent
5. **Set your passkey.** Setup prints a link and a QR code. Scan it with your phone and create a passkey (Face ID,
   Touch ID or fingerprint). Setup then shows the new passkey and asks "Is this you?".
6. **Add the page to your phone's Home Screen** and sign in there with the passkey ([access](access.md)).
7. **Optional: an app password** for a WebDAV file app. Setup shows the address, the user name `lunafold` and the
   password (once).

At the end, unless `~/.lunafold/bin` is on your `PATH` already, setup puts the `lunafold` command there without
asking: it adds one line, marked `# added by lunafold setup`, to your shell profile (`~/.zprofile` for zsh, or the
one in `$ZDOTDIR`; for bash the profile a login shell reads) and names the file; uninstall removes the line. With
`--no-modify-path` it leaves the profile alone and prints the line to add; `~/.lunafold/setup-state.json` keeps that
choice, so later runs do the same. If you comment out setup's line, setup leaves it so and adds no other. Then it
signs out of the Wrangler and Fly logins it made, unless you choose to stay signed in, and runs `lunafold doctor`. A
login you had before setup that setup used stays, unless you choose to sign out.

## Run it again

Re-running `init` is safe. Each step is recorded, so a re-run continues where a run stopped and repeats nothing that
is done.

## Options

- `--folder <path>`: the folder to sync (default: the current folder)
- `--dry-run`: print every step, change nothing
- `--machine fly|own|none`: the cloud machine
- `--plan free|paid`: the Cloudflare Workers plan
- `--domain <host>`: serve Lunafold on a custom domain of a zone in your account
- `--region <code>`: the Fly region (default: the nearest)
- `--storage s3`: use R2 through its S3 API ([storage](hosting.md#storage))
- `--no-modify-path`: leave your shell profile alone; setup prints the line that puts `lunafold` on your `PATH`

`npx lunafold@<version> --help` lists them all.

## Recover or uninstall

- `npx lunafold@<version> init --recover` takes the deployment back after lost passkeys or a suspected takeover.
  Every earlier device token, web session and app password stops working.
- `lunafold setup --adapter` (`npx lunafold@<version> init --adapter`) installs or repairs only Claude's ACP adapter on
  the Mac, the fix `lunafold doctor` names when it is missing: no question, no other step.
- `npx lunafold@<version> uninstall [--purge]` removes Lunafold from the Mac: the daemon, the hooks, the app and
  Claude's ACP adapter, and the line setup added to your shell profile (a profile setup created for it goes too). The
  rest of `~/.lunafold` (your settings, the daemon's state and logs) stays unless you pass `--purge`.
