# Open files in a file app

Open your linked folder, such as `~/dev`, in Finder or in a file app on your phone, like a network drive.

## Make an app password

1. In the web app, open **More**, then **Connect a file app**.
2. Add an app password for one app, named after it, such as "iPhone Owlfiles". Turn on **Read only** if it only reads.
3. Choose **Create**, confirm with your passkey, and copy the password. It's shown only once.

## Connect

Use three values: the server `https://<hub-address>/dav/`, the user name `lunafold`, and your app password.

- **Mac:** in Finder, choose **Go**, then **Connect to Server**, and type the server address.
- **iPhone or iPad:** add a WebDAV server in Owlfiles, WebDAV Manager or FE File Explorer, then turn on its Files
  integration. Other apps can then open and save your files in place. The Files app's own **Connect to Server**
  speaks SMB, so it can't connect.
- **Android or another computer:** Owlfiles or DAVx⁵ on Android, and rclone or Cyberduck anywhere.

## Good to know

- Use `https://` only. An app password sent over `http://` is revoked right away.
- An app password opens files only. It can't change protected files, such as `.claude/` or `.git/config`, or write
  `.env` files.
- Saving over a newer version keeps both, as a conflict copy. Apps that save by renaming a new file replace the newer
  version instead: restore it from the file's history.
- One upload is at most 8 MiB on Cloudflare's Workers Free plan, and 100 MB on Workers Paid.
- To end an app's access right away, revoke its password in the web app.

## If an app shows error 1010

Cloudflare can block some file apps on a `workers.dev` address. Your own domain fixes it:

1. In your first setup, answer yes to "Serve Lunafold on a custom domain of yours instead of workers.dev?". The
   domain must already be in your Cloudflare account. Your passkeys belong to that address, so it can't change later.
2. In Cloudflare, add a configuration rule that turns off Browser Integrity Check for paths that start with
   `/dav/`. Setup prints a link to Cloudflare's guide.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): passkeys, app passwords and protected files.
