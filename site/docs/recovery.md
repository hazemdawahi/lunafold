# Get your work back

Bring back an older version, a deleted file, or your whole folder on a new computer.

**Lunafold is no backup.** Older versions and deleted files stay for 30 days, up to 500 versions of a file. When your hub is
nearly full, the oldest go earlier. A delete reaches all your machines. Keep a real backup of what you can't lose.

## A file is wrong or deleted

1. In your synced folder, list its versions. For a folder, you see what was changed and deleted in it:

   ```sh
   lunafold history demo/login.tsx
   ```

2. Bring one back, with its number from the list:

   ```sh
   lunafold restore demo/login.tsx 1841
   ```

The file you have now isn't lost. It's in the list too, or it stays beside the old one under another name. A deleted file or
folder needs no number. `.env` files, [private projects](https://lunafold-snowy.vercel.app/docs/what-syncs.md#keep-a-project-private) and single files inside
`.git` have no versions here.

## Two machines changed the same file

You keep both. The second version is saved beside the first, with the machine and the time (UTC) in its name, such as
`report (conflict from MacBook 2026-12-16 143005).xlsx`. Keep what you want, and delete the other. `lunafold status` lists them.

Did both commit on the same branch? Both commits stay, one of them on a branch such as `main-from-MacBook-1a2b3c4d`.

## Many files vanished at once

When a machine deletes more than 50 files and more than 30% of your folder, the delete waits. Your other machines keep the
files. Run `lunafold status` on the machine that deleted them. It shows two commands:

- `lunafold sync reject` **keeps the files.** They come back on that machine too.
- `lunafold sync confirm` **deletes them on all your machines.**

**A smaller delete doesn't wait,** such as one project in a big folder. It reaches all your machines at once. Bring it back
as above, within 30 days.

## Every computer is gone

1. On a new computer, run `npx lunafold`, and sign in to your Cloudflare account.
2. Choose **Use your recovery code**, and paste it.
3. It shows your machines. Take out the computer that's gone, and choose **I lost it, or it broke**.

Your files come back, and your `.env` values too: the last edit of each file. **What was only on the old computer is lost
with it.** That's private projects, files that Git ignores, files that hold keys, and changes it hadn't sent yet.

- **No code either?** Run `npx lunafold --recover`. It brings your files back and makes a new code. The `.env` values
  are lost: get new keys where they come from. Is an old computer still somewhere? Use that one instead.
- **You lost only the code?** Run `lunafold yes --new-code` on a computer that's in. The old code then opens nothing new.

## Next

- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): when a computer is lost, stolen or hacked.
- [Limits and costs](https://lunafold-snowy.vercel.app/docs/costs.md): how much room older versions have.
