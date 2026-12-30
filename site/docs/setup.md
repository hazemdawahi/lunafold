# Set up your first computer

One command links your projects folder, and from then on it syncs. Start on the computer that has your projects.

Launching early 2027. Until then, you can [build it from source](https://lunafold-snowy.vercel.app/docs/early-version.md).

## You need

- A Mac, a Windows PC or a Linux computer, with Node.js 22.19 or later.
- A free Cloudflare account of your own. Setup never asks for a card.
- One folder with your projects, such as `~/dev`. Don't take one in iCloud Drive, OneDrive or another synced folder.

## Set it up

1. Open a terminal in that folder, and run the command:

   ```sh
   npx lunafold
   ```

2. Sign in to Cloudflare in your browser, and choose **Allow**. Lunafold puts your hub into your account.
3. Look at the folder, its projects, and whether they fit. Pick the ones that should stay
   [on this computer only](https://lunafold-snowy.vercel.app/docs/what-syncs.md#keep-a-project-private).
4. **Save your recovery code** where you keep your passwords. Lunafold shows it once and can't show it again.
5. Press **I saved it**, and confirm with your fingerprint, your PIN or a password.

Your files now go up. It can take a while, and you can go on working. To see how far it is:

```sh
lunafold status
```

## What the recovery code is for

It lets a new computer in when all your others are off or gone. It also opens your `.env` values there. Without a computer
and without the code, nobody can open those values again.

Whoever has the code and your Cloudflare sign-in gets everything. So don't keep it in your synced folder.

## Update or uninstall

- **Update:** run `npx lunafold` again. If setup stopped half way, the same command goes on.
- **Uninstall:** run `npx lunafold uninstall`. Your folder stays, and so does your hub. The command prints how you delete the
  hub too. That deletes its copy of your files, and all older versions.

## Details

- **On Windows,** type `npx.cmd` instead if PowerShell refuses `npx`. Keep the folder on the PC's own drive. If your
  projects are in WSL2, run the command there.
- **Does it not all fit?** Setup names the largest projects and asks you, before anything goes up.
  [Limits and costs](https://lunafold-snowy.vercel.app/docs/costs.md) has the numbers.

## Next

- [Add another computer](https://lunafold-snowy.vercel.app/docs/computers.md): the same command, and a yes on this one.
- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): run your commands there.
