# Set up your first computer

One command links your projects folder, and from then on it syncs. Start on the computer that has your projects.

Launching early 2027. Until then, you can [build it from source](https://lunafold-snowy.vercel.app/docs/early-version.md).

## You need

- A Mac with macOS 13 or later, a PC with Windows 11, or a Linux computer.
- Node.js 22.19 or later, from [nodejs.org](https://nodejs.org). Open a new terminal after you installed it.
- A free Cloudflare account of your own. Setup never asks for a card.
- One folder for your work, such as `~/dev`. None yet? Make a new one in your home folder, such as `Work`, and move your files
  in. Don't take Documents, Desktop or a folder that iCloud Drive, OneDrive or another program syncs.

## Set it up

1. Open a terminal in that folder: on a Mac, type `cd ~/Work` in Terminal. On Windows, right-click the folder and choose
   **Open in Terminal**. Then run the command:

   ```sh
   npx lunafold
   ```

   On Windows, type `npx.cmd lunafold` if PowerShell refuses `npx`.

2. Look at the folder: everything in it syncs, with or without Git. Press `f` for another folder, or `k` to keep a project
   [on this computer only](https://lunafold-snowy.vercel.app/docs/what-syncs.md#keep-a-project-private). No `k` there? Press Ctrl-C, and run
   `npx lunafold --keep-here diary` with the project's name.
3. Sign in to Cloudflare in your browser, and choose **Allow**. Lunafold puts a small app into your account: your hub.
4. **Save your recovery code** where you keep your passwords. Lunafold can't show it again. If a later run shows another
   code, throw the older one away.
5. Press **I saved it**, and confirm with your fingerprint or your PIN. Without them, choose a new password for Lunafold on this
   computer. These pages call it your Lunafold password.

Your files go up while you go on working. In a new terminal, `lunafold status` says how far it is, and `lunafold open` shows your
files and machines in your browser. Did setup stop half way? The same command goes on.

## What the recovery code is for

It lets a new computer in when all your others are off or gone, and opens your `.env` values there. Without a computer and
without the code, nobody can open those values again. Whoever has the code and your Cloudflare sign-in gets everything, so
don't keep it in your synced folder.

## Update or uninstall

- **Update:** run `npx lunafold` again on each computer, and [the add command](https://lunafold-snowy.vercel.app/docs/servers.md) for a server.
- **Uninstall:** run `npx lunafold uninstall`. Your folder stays, and so does your hub. On your first computer, the command
  also prints how you delete the hub. That deletes its copy of your files, and all older versions.

## Details

- **Does macOS ask** if Lunafold may use a folder? Choose **Allow**, or nothing in there syncs.
- **On Windows,** keep the folder on the PC's own drive, such as `C:\Users\you\dev`. Lunafold doesn't sync folders in WSL.
- **Does it not all fit?** Setup names the largest projects and asks you, before anything goes up.
  [Limits and costs](https://lunafold-snowy.vercel.app/docs/costs.md) has the numbers.

## Next

- [Add another computer](https://lunafold-snowy.vercel.app/docs/computers.md): the same command, and a yes on this one.
- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): run your commands there.
