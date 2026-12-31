# Get your work back

Bring back an older version, a deleted file, or your whole folder on a new computer.

**Lunafold is no backup.** Older versions and deleted files stay for 30 days, up to 500 versions of a file. When your hub is
nearly full, the oldest versions go earlier. A delete reaches all your machines. Keep a real backup of what you can't lose.

## A file is wrong or deleted

1. In your synced folder, `lunafold history` alone lists the last changes and deletes. With a file's name, it lists its versions:

   ```sh
   lunafold history "trip/My report.xlsx"
   ```

2. Bring one back, with its number from the list. A deleted file or folder needs no number:

   ```sh
   lunafold restore "trip/My report.xlsx" 1841
   ```

The file you have now isn't lost: it's in the list too, or stays beside the old one. Close a program that has it open first.
`.env` files, [private projects](https://lunafold-snowy.vercel.app/docs/what-syncs.md#keep-a-project-private) and single files inside `.git` have no versions here.

## Two machines changed the same file

You keep both. The second version is saved beside the first, with the machine and the time (UTC) in its name, such as
`report (conflict from MacBook 2026-12-16 143005).xlsx`. Keep what you want, and delete the other. `lunafold status` lists them.
If both committed on the same branch, one commit is now on a branch such as `main-from-MacBook-1a2b3c4d`.

## Many files vanished at once

When a machine deletes more than 50 files and more than 30% of all files, the delete waits. Your other machines keep the
files. Run `lunafold status` on the computer that deleted them. It shows two commands:

- `lunafold sync reject` **keeps the files.** They come back on that machine too.
- `lunafold sync confirm` **deletes them on all your machines.**

Did a server delete or change that many? That waits too, and `lunafold status` on each computer says what to type.

**A smaller delete doesn't wait.** Files inside `.git` count for the 30% too, so a whole project can go without a question. Bring
it back as above, within 30 days.

## Every computer is gone

1. On a new computer, run `npx lunafold`, and sign in to your Cloudflare account.
2. Choose **Use your recovery code**, and paste it.
3. It shows your machines. Take out the computer that's gone, and choose **It is lost or broken now**.

Your files come back, and your `.env` values too. **What was only on the old computer is lost with it.** That's private
projects, files that Git ignores, files that hold keys, and changes it hadn't sent yet.

- **No code either?** Is an old computer still somewhere? Use that one. Else run `npx lunafold --recover`. Your files come back,
  with a new code. Your `.env` values are lost, and every other machine has to be added again.
- **You lost only the code?** Run `lunafold yes --new-code` on a computer that's in. Keep both codes until all of them were on.
- **You forgot your Lunafold password?** `lunafold yes --new-key` makes a new one with your recovery code.

## Next

- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): when a computer is lost, stolen or hacked.
