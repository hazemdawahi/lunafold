# Remove a machine

A removed machine gets nothing new and can't start commands any more. The files it already has stay on its disk.

## Remove it

1. On another of your computers, run this with the machine's name:

   ```sh
   lunafold remove gpu-box
   ```

2. Confirm with your fingerprint, your PIN or your Lunafold password. Lunafold then shows which projects' `.env` values it had.

## If it was lost, stolen or hacked

Removing it isn't enough. Whoever has it may still have your files and every `.env` value it got.

1. Remove it, as above. Do this first.
2. Run `lunafold jobs`, and stop what isn't yours. **A command that it started on your other machines goes on,** with your rights
   on a computer. If one ran there, treat that machine as hacked too.
3. Change the keys and passwords from your `.env` files, at the services they come from. Do the same for a token in `.mcp.json`
   or in the address of a Git remote.
4. Take its SSH key off your servers (`~/.ssh/authorized_keys`). Sign it out of iCloud, Google, GitHub, your cloud provider and your agent.
5. Look at what it changed last, with `lunafold history demo` for a project. You can [bring older versions back](https://lunafold-snowy.vercel.app/docs/recovery.md).

If your recovery code or Cloudflare sign-in was on it, change your Cloudflare password. Then type `lunafold yes --new-code`
on another computer.

## Before you delete a server

Some files exist only there, and you lose them with the server.

1. Sync back the results that Git ignores, from the project's folder: `lunafold run gpu-box --results checkpoints/ -- echo`. Then
   `lunafold run gpu-box -- lunafold status` names other files that didn't sync.
2. Run `lunafold jobs`. Wait until every job there has ended and its results are here.
3. Remove the server, as above.
4. Delete it or its disk at your provider. Your files are still on it, and deleting only the container isn't enough.

## Before you give a computer away

Some files exist only there, and you lose them when you erase it.

1. On the old computer, run `lunafold status`, and wait until everything is in sync.
2. Copy what never syncs: private projects, files that Git ignores, [files that hold keys](https://lunafold-snowy.vercel.app/docs/what-syncs.md#not-synced), and `.env`
   values that you changed only there.
3. Remove it from another computer, as above.
4. On the old one, run `npx lunafold uninstall`. If it says that it kept files, copy them. Then erase the disk.

## Details

- A job that runs on a removed server goes on until it ends, but its results don't sync back.
- You can't remove your last computer. Uninstall Lunafold there instead.
- Removing a computer signs every browser out of the page. Sign in again with one touch, or type `lunafold open --new`.
- To add a machine again, set it up like a new one. Any of your computers can update the hub with `npx lunafold`.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): who can read what.
- [Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md): if the machine had something that you need.
