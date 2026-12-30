# Get your work back

Bring back an older version, a deleted file, or your whole folder on a new computer.

**Lunafold is no backup.** Older versions and deleted files stay for 30 days, up to 500 versions of a file. When your hub is
nearly full, the oldest go earlier. A delete reaches all your machines. Keep a real backup of what you can't lose.

## A file is wrong or deleted

1. List its versions. For a folder, you see what was changed and deleted in it:

   ```sh
   lunafold history demo/login.tsx
   ```

2. Bring one back, with its number from the list:

   ```sh
   lunafold restore demo/login.tsx 1841
   ```

Without a number, a deleted file or folder comes back as it was. If something else is in its place now, that stays beside
it under another name. `.env` files and Git's own files have no versions here.

## Two machines changed the same file

You keep both. The second version is saved beside the first, with the machine and the time in its name, such as
`report (conflict from MacBook 2026-12-16 143005).xlsx`. Look at both, keep what you want, and delete the other one.

Did both commit on the same branch? Both commits stay, one of them on a branch such as `main-from-MacBook-1a2b3c4d`. Merge
it when you like.

## Many files vanished at once

When a machine deletes a large part of your folder, the delete waits. No other machine loses anything. `lunafold status` then
shows two commands. One lets the delete through, and the other drops it.

## Every computer is gone

1. On a new computer, run `npx lunafold`, and sign in to your Cloudflare account.
2. Choose **Use my recovery code**, and paste it.

Your files come back, and your `.env` values too. What a machine never sent is lost with it.

**No code either?** Run `npx lunafold --recover`. It brings your files back and makes a new code. The `.env` values
are lost: get new keys where they come from. Is an old computer still somewhere? Use that one instead.

## You lost only the code

Make a new one on a computer that's in. The old one then opens nothing new.

```sh
lunafold yes --new-code
```

## Next

- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): when a computer is lost, stolen or hacked.
- [Limits and costs](https://lunafold-snowy.vercel.app/docs/costs.md): how much room older versions have.
