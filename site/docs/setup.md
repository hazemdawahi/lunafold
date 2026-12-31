# Set up your first computer

One command links your projects folder, and from then on it syncs. Start on the computer that has your projects.

Launching early 2027. Until then, you can [build it from source](https://lunafold-snowy.vercel.app/docs/early-version.md).

## You need

- A Mac with macOS 13 or later, a PC with Windows 11, or a Linux computer.
- Node.js 22.19 or later, from [nodejs.org](https://nodejs.org).
- A free Cloudflare account of your own. Setup never asks for a card.
- One folder for your work, such as `~/dev` or `~/Work`. Your whole Documents or Desktop folder doesn't work, but a folder
  inside it does. Don't take one that iCloud Drive, OneDrive or another program syncs already.

## Set it up

1. Open a terminal in that folder, and run the command:

   ```sh
   npx lunafold
   ```

   On Windows, type `npx.cmd lunafold` if PowerShell refuses `npx`.

2. Look at the folder and its projects. Each folder in it is a project, with or without Git. Press `f` for another folder, or
   `k` to keep a project [on this computer only](https://lunafold-snowy.vercel.app/docs/what-syncs.md#keep-a-project-private).
3. Sign in to Cloudflare in your browser, and choose **Allow**. Lunafold puts a small app into your account. These pages call
   it your hub.
4. **Save your recovery code** where you keep your passwords. Lunafold shows it once and can't show it again.
5. Press **I saved it**, and confirm with your fingerprint or your PIN. Without them, choose a new password for Lunafold on this
   computer. These pages call it your Lunafold password.

Setup checks that your files fit, and then they go up. It can take a while, and you can go on working. `lunafold status`
says how far it is.

## What the recovery code is for

It lets a new computer in when all your others are off or gone. It also opens your `.env` values there. Without a computer
and without the code, nobody can open those values again.

Whoever has the code and your Cloudflare sign-in gets everything. So don't keep it in your synced folder.

## Update or uninstall

- **Update:** run `npx lunafold` again. If setup stopped half way, the same command goes on.
- **Uninstall:** run `npx lunafold uninstall`. Your folder stays, and so does your hub. On your first computer, the command
  also prints how you delete the hub. That deletes its copy of your files, and all older versions.

## Details

- **To open a terminal in a folder** on a Mac, type `cd` and a space, drag the folder into the terminal, and press Enter. On
  Windows, right-click the folder and choose **Open in Terminal**.
- **On Windows,** keep the folder on the PC's own drive. If your projects are in WSL2, run the command there.
- **Does it not all fit?** Setup names the largest projects and asks you, before anything goes up.
  [Limits and costs](https://lunafold-snowy.vercel.app/docs/costs.md) has the numbers.

## Next

- [Add another computer](https://lunafold-snowy.vercel.app/docs/computers.md): the same command, and a yes on this one.
- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): run your commands there.
