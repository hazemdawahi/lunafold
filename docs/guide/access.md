# Access from your phone and other devices

## Web page

Your Worker serves a web app at `https://lunafold.<your subdomain>.workers.dev` or your own domain. Add it to your
phone's Home Screen and sign in with a passkey. Only you can sign in: there are no accounts and no sign-up.

- **Sessions:** every session with its full chat history, then live streaming. Type prompts (they queue while the
  agent works), cancel, approve or deny tool calls, answer the agent's questions, start new sessions, open or resume
  past ones, switch a session on the cloud machine to your laptop (now, or when its reply ends).
- **Files:** browse; view text, code, PDF, images and Excel (as tables); upload; download a file or a zip; version
  history, restore and recently deleted; conflict copies and delete confirmations.
- **Edit in the browser:** text and code files up to 2 MiB. Saving checks the version you opened. If the agent changed
  the file meanwhile, you get a merge view (overwrite, merge, or save as a conflict copy) instead of a silent
  overwrite.
- **Open in app:** open Office files and PDFs in the phone's own apps (the iOS share sheet; share or download on
  Android), then save back with "Replace with new version". Saving back is checked against the version you opened,
  the same way. On Android the installed page also receives files shared to it.
- **Status:** agent states, the mode switch, cloud machine start, stop and size, warnings such as security events and
  budgets.
- **Settings:** devices, passkeys, web sessions and app passwords.

## WebDAV

Connect to `https://<your host>/dav/` with the user name `lunafold` and an app password.

- Create one app password per device or app, on the web page or in [setup](setup.md#the-steps) step 7. It is shown
  once, can be read-only or limited to chosen folders, and can be revoked at any time.
- WebDAV writes go through the same version history, locks, conflict copies and mass-delete guard as every other
  change ([safety](security.md#safety)).
- App passwords cannot change protected files (such as `.claude/`, `.git/config`, `.mcp.json` or `.vscode/`).
- An app password sent over plain `http://` is revoked at once.
- One upload is at most 8 MiB on Workers Free and 100 MB on Workers Paid
  ([plans](hosting.md#cloudflare-router-web-page-webdav-storage)).

### Phone apps

The iPhone Files app's own "Connect to Server" speaks SMB, not WebDAV, and Android has no built-in WebDAV client. So a
phone needs one of these apps. The list comes from
[contracts/webdav.md §11](../../contracts/webdav.md#11-client-compatibility-and-what-phones-need) and
[docs/research/webdav-mobile.md](../research/webdav-mobile.md); not all are tested with Lunafold yet.

| Device | App | What you get |
|---|---|---|
| iPhone, iPad | Owlfiles (free tier), WebDAV Manager (Premium), FE File Explorer | the folder appears in the Files app, so Office, iWork and Preview can open and save in place |
| iPhone, iPad | Documents (Readdle) | browse and edit inside the app only |
| Android | Owlfiles | open and save from other apps |
| Android | DAVx⁵ (WebDAV mount) | open and save from other apps; apps that open files read-write fail (a DAVx⁵ limit) |
| Android | Solid Explorer | browse and edit inside the app only |
| Mac | Finder (Go → Connect to Server) | read and write |
| Any computer | rclone, Cyberduck | read and write; recommended on Windows, where Explorer's WebDAV support is deprecated |

A native phone app is planned ([status](development.md#status)).

### Error 1010

If an app fails with Cloudflare error 1010 on `workers.dev`, serve Lunafold on a custom domain (setup offers it). Then
add a configuration rule to that zone that turns off the Browser Integrity Check for paths starting with `/dav/`.
Passkeys are then registered again for the new address.
