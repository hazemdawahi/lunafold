# Use your .env values on every machine

Your `.env` values sync end-to-end encrypted, and a server gets them only if you approve it.

## On your computers

There's nothing to do. A computer that you add gets the values of all your projects.

**Later changes don't sync between computers.** If you change a value or a leaked key, change it on each of your computers. A server
that you approved gets it by itself. Lunafold keeps no older versions of these values, so keep them in your password manager too.

A computer that a company manages, or that somebody else has admin rights on, gets none. To bring them there anyway, run this on it:

```sh
lunafold values bring
```

## On a server

1. Start a command there, such as `lunafold run gpu-box -- npm test`.
2. If the project has `.env` values, Lunafold asks on your computer: "Let gpu-box use the .env values of demo?"
3. Approve it for this project, or for all projects on that server. Or start the command without them.

To approve it in advance, run `lunafold values allow gpu-box`. To start a command without the values and without the question, add
`--without-env` before the `--`.

Once you approve, **every program that runs on that server can read them.** So can whoever is root there. Give a server its own test
keys where you can.

## Take them back

Run `lunafold values take-back gpu-box`, or [remove the server](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md). Lunafold removes the values there as soon as
the server is on. It can't undo what a program read before. If you don't trust that machine any more, change the keys at the
services they come from.

## Details

- `.env`, files such as `.env.local`, and `.dev.vars` go this way. `.env.example` syncs like any other file.
- `prod.env` syncs like any other file too. If it holds secrets, name it `.env.prod`.
- A `.env` file that you deleted doesn't come back from your hub. Copy it from another computer.
- Your hub keeps the values only encrypted, one copy for each machine that may have them. Their names are readable there.
- Does your recovery code bring back other values than the file that's there? You get both: the second is named such as
  `.env.from-MacBook-Pro`. Take what you need, then delete it.
- If you committed a `.env` file to Git, it's also in the repository, and that copy isn't encrypted. Change those keys.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): who can read what.
- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): also if it's lost or hacked.
