# Use your .env values on every machine

Your `.env` files reach your other machines encrypted, and a server gets them only after your yes.

## On your computers

You do nothing. A computer that you let in gets the values of your whole folder, with or without Git.

**A later change doesn't follow.** Did you change a value or a leaked key? Change it on each of your computers. A server
with your yes gets it by itself. Lunafold keeps no older versions of these values, so have them in your password manager too.

A computer that a company manages, or that somebody else has admin rights on, gets none. To bring them there all the same,
run this on it:

```sh
lunafold values bring
```

## On a server

1. Start a command there, such as `lunafold run gpu-box -- npm test`.
2. If the project has `.env` values, Lunafold asks on your computer: "Let gpu-box use the .env values of demo?"
3. Say yes for this project, or for all projects on that server. Or start the command without them.

To say yes before a command needs it, run `lunafold values allow gpu-box`. To start one without the values and without the
question, add `--without-env` before the `--`.

After your yes, **every program that runs on that server can read them.** So can whoever is root there. Give a server its own
test keys where you can.

## Take them back

Run `lunafold values take-back gpu-box`, or [remove the server](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md). Lunafold takes the values out there as
soon as the server is on. What a program read before is out of your hands. If you don't trust that machine any more, change
the keys at the services they come from.

## Details

- `.env`, files such as `.env.local`, and `.dev.vars` go this way. `.env.example` syncs like any other file.
- `prod.env` syncs like any other file too. If it holds secrets, name it `.env.prod`.
- A `.env` file that you deleted doesn't come back from your hub. Copy it from another computer.
- Your hub keeps the values only encrypted, one copy for each machine that may have them. Their names are readable there.
- Does your recovery code bring back a file with other values than the one that's there? It comes beside it, such as
  `.env.from-MacBook-Pro`. Take what you need, then delete it.
- Did you commit a `.env` file to Git? Then it's also in the repository, and that copy isn't encrypted. Change those keys.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): who can read what.
- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): also when it's lost or hacked.
