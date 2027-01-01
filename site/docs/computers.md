# Add another computer

Run the same command on a new laptop or desktop, and your whole folder syncs to it.

## You need

- A Mac with macOS 13 or later, a PC with Windows 11, or a Linux computer.
- Node.js 22.19 or later, from [nodejs.org](https://nodejs.org).
- Enough disk space for the whole folder.
- A computer that you've already set up, switched on, to approve the new one. If there's none, use your
  [recovery code](https://lunafold-snowy.vercel.app/docs/recovery.md#every-computer-is-gone).

## Add it

1. On the new computer, open a terminal and run the command:

   ```sh
   npx lunafold
   ```

   On Windows, type `npx.cmd lunafold` if PowerShell refuses `npx`.

2. Sign in to the same Cloudflare account, and choose **Allow**.
3. Use your fingerprint or your PIN, or choose a Lunafold password for this computer.
4. Approve the new device on a computer that you've already set up: click Lunafold's icon there, or run `lunafold yes`. Both screens
   now show a six-digit number.
5. If the numbers match, press **The same** on the new computer.
6. On the other one, press **Yes, let it in**. Confirm with your fingerprint, your PIN or that computer's Lunafold password.

Lunafold creates the folder and shows where it is, such as `~/dev`. Your files download in the background, and `lunafold status`
shows the progress. Try it: save a file in the folder on one computer, and open it on the other.

Approve only in a window whose address begins with `localhost`. If the numbers don't match, press **Not the same**, and nobody gets
in. Try once more. If they still don't match, change the password of your Cloudflare account.

**If the new computer already has a `~/dev` with files,** Lunafold doesn't touch it, and it doesn't sync. Your synced folder is then
`~/dev-2`. Copy over what only the old one has, and work in the new one from then on.

## Make it ready to work

Your files sync, but your programs don't. Install the tools you use, and sign in to them. Then install each project's packages, for
example with `npm install`.

## Details

- The new computer also gets the values of your [`.env` files](https://lunafold-snowy.vercel.app/docs/env-files.md). A computer that a company manages, or that
  somebody else is admin on, doesn't.
- It can now run commands on your other machines, and your other computers can run commands on it. A server can't. A computer that
  a company manages, or that somebody else is admin on, takes none until you run `lunafold jobs on` there.
- For a new version, run `npx lunafold` on each computer.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what does, and what doesn't.
- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): use both computers at once.
