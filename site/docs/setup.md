# Set up your first computer

One command, and your projects folder starts to sync. Begin on the computer that has your projects.

Launching early 2027. Until then, you can [build it from source](https://lunafold-snowy.vercel.app/docs/early-version.md).

## You need

- A Mac with macOS 13 or later, a PC with Windows 11, or a Linux computer.
- Node.js 22.19 or later, from [nodejs.org](https://nodejs.org). Open a new terminal after you install it.
- Your own free Cloudflare account. About 3.5 GB fits without a payment method. Whoever gets into it
  [can read your files](https://lunafold-snowy.vercel.app/docs/security.md), but not `.env` values. Lunafold [isn't a backup](https://lunafold-snowy.vercel.app/docs/recovery.md).
- One folder for your work, such as `~/dev`. No such folder yet? Create one in your home folder, such as `Work`, and move your files
  in. Don't use Documents, Desktop or a folder that iCloud Drive, OneDrive or another program syncs.

## Set it up

1. Open a terminal in that folder: on a Mac, type `cd ~/Work` in Terminal. On Windows, right-click the folder and choose
   **Open in Terminal**. Then run the command:

   ```sh
   npx lunafold
   ```

   On Windows, type `npx.cmd lunafold` if PowerShell refuses `npx`.

2. Check the folder: everything in it syncs, with or without Git. Press `f` to choose another one, or `k` to keep a project
   [on this computer only](https://lunafold-snowy.vercel.app/docs/what-syncs.md#keep-a-project-private). No `k` there? Press Ctrl-C, and run
   `npx lunafold --keep-here diary` with the project's name.
3. Sign in to Cloudflare in your browser, and choose **Allow**. Lunafold creates a small app in your account: your hub.
4. **Save your recovery code** where you keep your passwords. Lunafold can't show it again. If a later run shows another one, throw
   the old one away.
5. Press **I saved it**, and confirm with your fingerprint or your PIN. If you have neither, choose a password for Lunafold on this
   computer. These pages call it your Lunafold password.

Your files upload while you keep working. In a new terminal, `lunafold status` shows the progress, and `lunafold open` shows your
files and machines in your browser. If setup stops halfway, run it again.

## What the recovery code is for

Use it to add a computer when all your others are off or gone. It also unlocks your `.env` values. If every computer and the code
are gone, nobody can. Whoever has the code and your Cloudflare sign-in gets everything, so don't keep it in your synced folder.

## Update or uninstall

- **Update:** run `npx lunafold` again on each computer, and [the add command](https://lunafold-snowy.vercel.app/docs/servers.md) for a server.
- **Uninstall:** run `npx lunafold uninstall`. Your folder stays, and so does your hub. On your first computer, the command also
  prints how to delete the hub. That deletes its copy of your files and all older versions.

## Details

- **If macOS asks** whether Lunafold can use a folder, choose **Allow**. Otherwise, nothing in it syncs.
- **On Windows,** keep the folder on the PC's own drive, such as `C:\Users\you\dev`. Lunafold doesn't sync folders in WSL.
- **If it doesn't all fit,** setup names the largest projects and asks you before anything uploads. [Storage & limits](https://lunafold-snowy.vercel.app/docs/costs.md) has
  the numbers.

## Next

- [Add another computer](https://lunafold-snowy.vercel.app/docs/computers.md): run the same command, and approve it on this one.
- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): run your commands there.
