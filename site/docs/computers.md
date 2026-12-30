# Add another computer

Your whole folder comes to a new laptop or desktop with the same command as on your first one.

## You need

- A Mac, a Windows PC or a Linux computer, with Node.js 22.19 or later.
- Room on its disk for the whole folder.
- One of your computers that's in already, switched on. If there's none, you need your
  [recovery code](https://lunafold-snowy.vercel.app/docs/recovery.md#every-computer-is-gone).

## Add it

1. On the new computer, open a terminal and run the command:

   ```sh
   npx lunafold
   ```

2. Sign in to the same Cloudflare account, and choose **Allow**.
3. On a computer that's in already, click Lunafold's notice. Both screens now show a number with six digits.
4. Is it the same number? Press **The same** on the new computer.
5. On the other one, press **Yes, let it in**. Confirm with your fingerprint, your PIN or your password.

The files arrive in the background. `lunafold status` says how far it is.

If the numbers differ, press **Not the same**. Nobody gets in. Try once more. If they differ again, change the password
of your Cloudflare account.

## Make it ready to work

Your files come, but not your programs. Install the tools you use, and sign in to them. Then get each project's packages,
for example:

```sh
cd ~/dev/demo
npm install
```

## Details

- The new computer also gets the values of your [`.env` files](https://lunafold-snowy.vercel.app/docs/env-files.md). A computer that a company manages doesn't.
- From then on it can start commands on your other machines, and they can start some on it.
- Does it have a folder with the same projects already? Files that differ stay in both versions.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what comes along, and what doesn't.
- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): use both computers at once.
