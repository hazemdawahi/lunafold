# Remove a machine

A machine that you remove gets nothing new, and it can't start commands any more. The files it has stay on its disk.

## Remove it

1. On another computer that's in, run this with the machine's name:

   ```sh
   lunafold remove gpu-box
   ```

2. Confirm with your fingerprint, your PIN or your password.
3. Read which projects' `.env` values it had.

## Was it lost, stolen or hacked?

Removing it isn't enough. Whoever has it may still have your files and every `.env` value it got.

1. Remove it, as above. Do this first.
2. Change the keys and passwords from your `.env` files, at the services they come from.
3. Sign that machine out of your other accounts, such as GitHub, your cloud provider and your AI agent.
4. Look at what it changed last: `lunafold history demo` lists the changes in a project. You can
   [bring older versions back](https://lunafold-snowy.vercel.app/docs/recovery.md).

Was your recovery code on it, or your Cloudflare sign-in? Change your Cloudflare password, and make a new code on another
computer:

```sh
lunafold yes --new-code
```

## You give a server back

Remove it here first. Then delete the server or its disk at your provider, because your files are still on it. Deleting only the
container isn't enough.

## You give a computer away

Remove it from another computer. On the old one, run `npx lunafold uninstall`, then erase its disk as its maker says.

## Details

- A job that runs on a removed server goes on until it ends, but its results don't come home. Stop it first, or wait.
- You can't remove your last computer. Uninstall Lunafold there instead.
- To add a machine again, set it up like a new one.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): who can read what.
- [Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md): when the machine had something that you need.
