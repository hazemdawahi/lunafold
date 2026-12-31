# Try the early version

Run Lunafold today from source, on your Mac, Linux and Windows computers. The other pages describe it as it launches.

**Try it with a copy of a small folder,** not with work that exists only once. We still find and repair faults in the sync.
Protect your Cloudflare account too. Today, whoever gets into it can read and change your files, start commands on your
machines, and get at your `.env` values.

## You need

- macOS 13 or later, Linux, or Windows 11. On Windows, use PowerShell.
- Git, [Go](https://go.dev/dl/) 1.27.5 and Node.js 22.19 or later.
- A free Cloudflare account, without a card.

## Build it and set it up

1. Get the code, and build it. This uploads nothing:

   ```sh
   git clone https://github.com/hazemdawahi/lunafold.git
   cd lunafold
   node setup/scripts/from-source.mjs
   ```

2. Set up your computer, with a folder for the test:

   ```sh
   node setup/dist/cli.js init --dev "$PWD" --folder ~/dev/my-app
   ```

3. On another computer, build it the same way. Then join:

   ```sh
   node setup/dist/cli.js join --dev "$PWD"
   ```

Keep the `lunafold` folder: updates and the removal run from it. If setup stops, run its command again.

## Not in this code yet

- **The recovery code, and the yes on another computer.** Setup shows a QR code instead. Your phone makes a passkey with it,
  and lets new computers in.
- `lunafold remove` and `lunafold yes`. To remove a machine, use `lunafold devices` and `lunafold devices revoke <id>`.
- `lunafold history` and `lunafold restore`. Until then, older versions are on your hub's page.
- `--results` and `--live` for `lunafold run`, and the promise that a job keeps the files it started with.
- **Servers.** The server image that's published is older than this code and runs no commands.

`lunafold help` shows what your build has. We tried Windows only on GitHub's machines, and no computer yet with a closed lid.

## Remove it

Run `node setup/dist/cli.js uninstall` in the `lunafold` folder. It also prints how you delete your hub.

## Next

- [Set up your first computer](https://lunafold-snowy.vercel.app/docs/setup.md): how it goes on the launch day.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): when a step fails.
