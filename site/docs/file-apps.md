# Open files in a file app

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Open your linked folder, such as `~/dev`, in Finder or in a file app on your phone, like a network drive.

Cloudflare can block some file apps on a `workers.dev` address. If you plan to use one, set up with your own domain
from the start, as under "If an app shows error 1010" below.

## Make an app password

1. In the web app, open **More**, then **Connect a file app**.
2. Add an app password for one app, named after it, such as "iPhone Owlfiles". Turn on **Read only** if it only reads.
3. Choose **Create**, confirm with your face, fingerprint or screen lock, and copy the password. It's shown only once.

## Connect

Use three values: the server `https://<hub-address>/dav/`, the user name `lunafold`, and your app password.

- **Mac:** in Finder, choose **Go**, then **Connect to Server**, and type the server address.
- **iPhone or iPad:** add a WebDAV server in Owlfiles, WebDAV Manager or FE File Explorer, then turn on its Files
  integration. Other apps can then open and save your files in place. The Files app's own **Connect to Server**
  can't open it.
- **Android or another computer:** Owlfiles or DAVx⁵ on Android, and rclone or Cyberduck anywhere.

## Good to know

- Use `https://` only. An app password sent over `http://` is revoked right away.
- An app password opens files only. It can't change protected files, such as `.claude/` or `.git/config`, or write
  `.env` files.
- Saving over a newer version keeps both, as a conflict copy. Some apps replace the newer version instead: restore it
  from the file's history.
- One upload is at most 8 MiB on Cloudflare's Workers Free plan, and 100 MB on Workers Paid.
- To end an app's access right away, revoke its password in the web app.

## If an app shows error 1010

Your own domain fixes it. It must already be in your Cloudflare account, and your hub's address can't change later:

1. Give setup your domain on its first run:
   ```sh
   npx lunafold init --domain lunafold.example.com
   ```
2. In Cloudflare, add a configuration rule that turns off Browser Integrity Check for paths that start with
   `/dav/`. Setup prints a link to Cloudflare's guide.

Already set up without it? Remove Lunafold first, as on [Set up](https://lunafold-snowy.vercel.app/docs/setup.md), then set it up with your domain. That
deletes your files' history.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): app passwords and protected files.
