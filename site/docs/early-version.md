# Try the early version

Run Lunafold today from source, on your Mac, Linux and Windows computers. The other pages describe it as it launches.

**Try it with a copy of a small folder,** not with work that exists only once. We still find and repair faults in the sync.
Protect your Cloudflare account too: whoever gets into it [can read your files](https://lunafold-snowy.vercel.app/docs/security.md#who-can-read-what).

## You need

- macOS 13 or later, Linux, or Windows 11. On Windows, use PowerShell.
- Git, [Go](https://go.dev/dl/) 1.27.5 and Node.js 22.19 or later.
- A free Cloudflare account, without a payment method.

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

   Did you try version 0.1.3? Uninstall it on each computer first. Then add `--new` to this command for a new hub.

3. On another computer, build it the same way. Then join:

   ```sh
   node setup/dist/cli.js join --dev "$PWD"
   ```

If setup stops, run its command again. Keep the `lunafold` folder: where a text says `npx lunafold`, type
`node setup/dist/cli.js` in it. To update, run `git pull` and `node setup/scripts/from-source.mjs` there. Then type
`node setup/dist/cli.js init --dev "$PWD"`.

## How it's tested

At every change, tests cut the network, the power and Lunafold itself in the middle of its work. A test fails when a file gets
lost. They run on test machines, not on a real laptop with its lid closed.

## Not in this code yet

**Servers.** A build from source can't add one by itself: it has no server image.

`lunafold help --all` shows what your build has. We tried Windows only on GitHub's machines, and no computer yet with a closed lid.

## Remove it

Run `node setup/dist/cli.js uninstall` in the `lunafold` folder. It also prints how you delete your hub.

## Next

- [Set up your first computer](https://lunafold-snowy.vercel.app/docs/setup.md): how it goes on the launch day.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): when a step fails.
