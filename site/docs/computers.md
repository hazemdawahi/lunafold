# Add another computer

Your whole folder comes to a new laptop or desktop with the same command as on your first one.

## You need

- A Mac with macOS 13 or later, a PC with Windows 11, or a Linux computer.
- Node.js 22.19 or later, from [nodejs.org](https://nodejs.org).
- Room on its disk for the whole folder.
- One of your computers that's in already, switched on. If there's none, you need your
  [recovery code](https://lunafold-snowy.vercel.app/docs/recovery.md#every-computer-is-gone).

## Add it

1. On the new computer, open a terminal and run the command:

   ```sh
   npx lunafold
   ```

   On Windows, type `npx.cmd lunafold` if PowerShell refuses `npx`.

2. Sign in to the same Cloudflare account, and choose **Allow**.
3. Give your fingerprint or your PIN, or choose a new Lunafold password for this computer.
4. On a computer that's in already, click Lunafold's icon, or run `lunafold yes`. Both screens now show a number with
   six digits.
5. Is it the same number? Press **The same** on the new computer.
6. On the other one, press **Yes, let it in**. Confirm with your fingerprint, your PIN or the Lunafold password of that computer.

Lunafold makes the folder and says where it is, such as `~/dev`. The files arrive in the background, and `lunafold status`
says how far it is. Try it: save a file in the folder on one computer, and open it on the other.

Only a window whose address begins with `localhost` asks for a real yes. If the numbers differ, press **Not the same**, and
nobody gets in. Try once more. If they differ again, change the password of your Cloudflare account.

**Is there a `~/dev` with files on it already?** Lunafold doesn't touch it, and it doesn't sync. Your synced folder is then
`~/dev-2`. Copy in what only the old one has, and work in the new one from now on.

## Make it ready to work

Your files come, but not your programs. Install the tools you use, and sign in to them. Then get each project's packages,
such as with `npm install`.

## Details

- The new computer also gets the values of your [`.env` files](https://lunafold-snowy.vercel.app/docs/env-files.md). A computer that a company manages, or that
  somebody else is admin on, doesn't.
- From then on it can start commands on your other machines, and they can start some on it. A computer that a company
  manages takes none until you run `lunafold jobs on` there, with your fingerprint, PIN or Lunafold password.
- For a new version, run `npx lunafold` on each computer.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what comes along, and what doesn't.
- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): use both computers at once.
