# Open files in a file app

> **Status.** Works today in the early version. The beta keeps it as it is.

Open a workspace in Finder or in a file app on your phone, as a network folder. A workspace is the folder that you
linked, with your `CLAUDE.md` files in it.

Your hub serves it over WebDAV, a standard way for file apps to open files on a server. The hub is the part of
Lunafold in your own Cloudflare account. A file app signs in with an app password: a password for that one app.

## Make an app password

1. In the web app, open **More**, then **Connect a file app**.
2. Add a new app password. Name it after the app, such as "iPhone Owlfiles".
3. Turn on **Read only** if the app only reads files.
4. Choose **Create**, and confirm with your passkey: your face, your fingerprint or your screen lock.
5. Copy the password now. The web app shows it only once.

Make one app password for each app, so that you can revoke one alone. Setup also offers to make one.

## Connect

The web app shows these values beside the new password:

| Field | Value |
| --- | --- |
| Server | `https://<hub-address>/dav/`, with your hub's address |
| User name | `lunafold` |
| Password | The app password |

In Finder on a Mac:

1. Choose **Go**, then **Connect to Server**.
2. Type the server address, then sign in with the user name and the app password.

On a phone:

1. Install a file app that speaks WebDAV, such as Owlfiles.
2. In that app, add a WebDAV server with the three values.
3. On an iPhone, turn on the app's Files integration. Other apps can then open and save your files in place.

The iPhone Files app's own **Connect to Server** speaks SMB, not WebDAV, so it cannot open your workspace.

## What is safe

- An app password opens files only. It cannot read sessions, change the mode or change settings.
- A change from a file app gets the same file history as any other change. A delete of many files at once waits
  for your OK.
- A save over a newer version becomes a conflict copy, so you keep both. Some apps save by writing a new file and
  renaming it: such a save replaces the newer version, with no conflict copy. Get it back from the file's history.
- An app password cannot change protected files, such as `.claude/`, `.git/config`, `.mcp.json` or `.vscode/`. It
  cannot write a file that never syncs, such as `.env`.
- Use `https://` only. An app password sent over plain `http://` is revoked at once.
- One upload is at most 8 MiB on Cloudflare's Workers Free plan, and 100 MB on Workers Paid.
- To end an app's access, revoke its app password in the web app. The app loses access at once.

## File apps

Not every app in this table is tested with Lunafold yet.

| Phone or computer | App | What you get |
| --- | --- | --- |
| iPhone, iPad | Owlfiles, WebDAV Manager, FE File Explorer | Your files in the Files app, so other apps open and save them in place |
| iPhone, iPad | Documents (Readdle) | Browse and edit inside the app only |
| Android | Owlfiles, DAVx⁵ | Other apps open and save. With DAVx⁵, an app cannot open a file for reading and writing at once |
| Android | Solid Explorer | Browse and edit inside the app only |
| Mac | Finder | Read and write |
| Any computer | rclone, Cyberduck | Read and write |

## If an app shows error 1010

Cloudflare can block some file apps on a `workers.dev` address, with error 1010. The fix is your own domain for
the hub:

1. In setup, answer yes to "Serve Lunafold on a custom domain of yours instead of workers.dev?". The domain must
   already be in your Cloudflare account.
2. In Cloudflare, add a configuration rule to that domain that turns off Browser Integrity Check for paths that
   start with `/dav/`. Setup prints a link to Cloudflare's guide.

Choose the domain in your first setup. Setup cannot change the address of a hub that already runs, because your
passkeys belong to it.

## Next

- [Follow Claude from your phone](https://lunafold-snowy.vercel.app/docs/access.md): the web app on your phone.
- [Security](https://lunafold-snowy.vercel.app/docs/security.md): passkeys, app passwords and protected files.
