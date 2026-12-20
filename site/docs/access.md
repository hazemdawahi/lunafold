# Access

> **Status.** Early version (0.1.3 for Macs, built from source): the web app with passkey sign-in, laid out for a phone screen, and WebDAV with app passwords. Beta: a redesigned web app that also fits a tablet and a laptop screen, text that appears while Claude writes it, and Markdown documents shown as rendered pages.

This page answers how you follow and steer a session, and open your files, from your phone or from a laptop where
Lunafold is not installed.

The names on this page: the hub is the part of Lunafold that runs in your own Cloudflare account. A session is one
conversation with Claude, and a workspace is a folder you linked with Lunafold. A computer is a machine you work at,
and a server is a Linux machine with Docker that you connected.

## The web app

Your hub serves the web app. There is nothing to install from an app store and no Lunafold account. You open your
hub's address in a browser and sign in with a passkey, which your phone unlocks with your face, your fingerprint or
its screen lock. Only you can sign in.

- **Address.** `https://<worker name>.<your subdomain>.workers.dev`, or your own domain if you chose one during
  setup. The worker name is the name of the hub's Worker in your Cloudflare account. In the early version the worker
  name is `lunafold` unless you chose another name.
- **First sign-in.** Setup prints a link and a QR code. Open the link on your phone and create a passkey. The link
  works once, for 10 minutes ([setup](https://lunafold-snowy.vercel.app/docs/setup.md)).
- **Another phone or a laptop.** In the web app, open the passkey settings and create a link for it. Open that
  link on the other phone or laptop and create a passkey there. That link also works only once.
- **Home Screen.** You can add the web app to your phone's Home Screen and open the web app from there.
- **Staying signed in.** A browser stays signed in for 7 days without use, and for 30 days at the most. Sensitive
  actions ask for your passkey again ([security](https://lunafold-snowy.vercel.app/docs/security.md)).

In the early version the web app is laid out for a phone. On a laptop the same web app works, as one narrow column.
The web app sends no push notifications in the early version, so you open the web app to see whether Claude waits
for an answer. This guide shows no picture of the web app, because the web app is being redesigned for the beta.

### What you can do in the web app

| Area | What you can do in the early version |
| --- | --- |
| Sessions | Read each session's whole chat history, then see new messages as they arrive. Send prompts: a prompt waits in a queue while Claude is replying. Cancel a reply. Approve or deny tool calls, and answer Claude's questions. Start a new session or open a past session. Switch a session from the server to your computer. |
| Files | Browse a workspace. View text and code, images, PDFs, audio, video, and spreadsheets as tables. Upload files, download a file, or download a folder as a zip. Open a file's history, restore an earlier version, and restore deleted files: Restore does not reach every kept version yet ([reliability](https://lunafold-snowy.vercel.app/docs/reliability.md#known-gaps)). See conflict copies. |
| Editing | Edit text and code files of up to 2 MiB in the browser. Saving checks the version you opened. If the file changed in the meantime, you get a merge view with three choices: overwrite, merge, or save as a conflict copy. The editor never overwrites a newer version silently. |
| Other apps | Open a file in another app on your phone, then save the new version back with "Replace with new version". The save is checked against the version you opened. |
| Status and settings | Change the mode. See your machines and the warnings. Confirm or reject deletes that Lunafold held back. See today's API cost and set the daily limit. Manage passkeys, signed-in browsers, app passwords and machines. |

### Planned for the beta

- **A new design (beta)** that fits a phone, a tablet and a laptop. On a laptop: workspaces and sessions in a
  sidebar, the chat in the middle, and a file open beside the chat.
- **Live text (beta).** Text appears while Claude writes it, with a line that says what Claude is doing.
- **Rendered documents (beta).** A Markdown file is shown as a rendered page. The early version shows a Markdown
  file as plain text.
- **More control over a session (beta).** A button moves a session to the server, and you can change Claude's
  permission mode during a session. In the early version you pick the permission mode (Default, Accept edits or
  Plan) when you start a session.

## WebDAV: a workspace as a network folder

WebDAV lets a file app on your phone, or Finder on a Mac, open a workspace like a network folder. WebDAV is part of
the early version. Connect with these values:

| Field | Value |
| --- | --- |
| Address | `https://<your hub's address>/dav/` |
| User name | `lunafold` |
| Password | An app password |

- **App passwords.** Create one app password for each app, in the web app or when setup offers one. The app
  password is shown once. An app password can be read-only or limited to chosen workspaces. Deleting an app password
  in the web app ends its access at once.
- **Files only.** An app password opens files. An app password cannot read sessions, change the mode or change
  settings.
- **The same safety rules, with one exception.** A change made over WebDAV gets the same file history and mass-delete
  guard as every other change, and a direct save over a newer version becomes a conflict copy
  ([reliability](https://lunafold-snowy.vercel.app/docs/reliability.md)). An app that saves through a temporary file and a rename replaces the newer version,
  which then stays in the file's history only.
- **Protected and secret files.** An app password cannot change protected files such as `.claude/`, `.git/config`,
  `.mcp.json` or `.vscode/`, and cannot write a file on the never-synced list ([what syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md)).
- **HTTPS only.** An app password that is sent over plain `http://` is revoked at once.
- **Upload size.** One upload is at most 8 MiB on Cloudflare's Workers Free plan and 100 MB on Workers Paid.

### File apps

The iPhone Files app's own "Connect to Server" speaks SMB, not WebDAV, so a phone needs one of the apps below. Not
every app in this table has been tested with Lunafold yet.

| Device | App | What you get |
| --- | --- | --- |
| iPhone, iPad | Owlfiles, WebDAV Manager, FE File Explorer | The workspace appears in the Files app, so other apps can open a file and save it in place |
| iPhone, iPad | Documents (Readdle) | Browse and edit inside the app only |
| Android | Owlfiles, DAVx⁵ | Open and save from other apps. With DAVx⁵, an app that opens a file for reading and writing fails |
| Android | Solid Explorer | Browse and edit inside the app only |
| Mac | Finder: Go, then Connect to Server | Read and write |
| Any computer | rclone, Cyberduck | Read and write. Use one of these two on Windows, where Explorer's own WebDAV support is deprecated |

If an app fails with Cloudflare error 1010 on a `workers.dev` address, serve the hub on your own domain, which setup
offers. Then add a configuration rule in that domain's zone that turns off Browser Integrity Check for paths that
start with `/dav/`. Passkeys are bound to the hub's address, so you register your passkeys again after the change.

## Next

- [Modes](https://lunafold-snowy.vercel.app/docs/modes.md): what Switch to laptop does and when a session moves.
- [Security](https://lunafold-snowy.vercel.app/docs/security.md): passkeys, app passwords and protected files.
