# Follow Claude from your phone

> **Status.** Works today in the early version, on a phone, tablet or computer. The beta adds a button that moves
> a session to your server.

On your phone, open your hub's address and sign in with your passkey: you read each session's chat, answer Claude
and send prompts. Your hub is the part of Lunafold in your own Cloudflare account. It serves this web app, so there
is no app to install and no Lunafold account.

## Open the web app

1. At the end of setup, scan its QR code with your phone, or open its link there. Make your passkey: your face,
   your fingerprint or your screen lock. The link works once, for 10 minutes.
2. Later, open your hub's address and sign in with your passkey. Setup shows the address in its last lines, after
   `Router:`.
3. Add the web app to your phone's Home Screen, so that it opens like an app.

The address looks like `https://lunafold.you.workers.dev`, where `you` is your Cloudflare account's `workers.dev`
name, unless you chose another name or your own domain. To see it again, run this on your computer:

```sh
# print your hub's address
grep routerUrl ~/.lunafold/config.json
```

- **Another phone or a computer.** In the web app, open **More**, then **Passkeys**, and choose **Get a setup
  link**. Open that link on the other phone or computer, and make a passkey there. The link works once.
- **Staying signed in.** A browser stays signed in for 7 days without use, and for 30 days at most.
- **Your passkey again.** Some actions ask for your passkey again, such as a change to your settings or your
  passkeys.

On a phone, the web app shows one screen at a time, with the tabs **Sessions**, **Files**, **Status** and **More**
at the bottom. On a computer, a sidebar lists your workspaces with their sessions, and the same tabs sit at its foot.
In a narrower window, such as on a tablet, the sidebar starts folded to icons. A file that you open, such as one
that Claude links in the chat, shows beside the screen or over it.

## Follow and answer a session

The **Sessions** tab lists your sessions. A session is one conversation with Claude. Open one to:

- read its whole chat, then each reply as Claude writes it, with a line that says what Claude is doing;
- send a prompt, which waits its turn while Claude replies;
- cancel a reply;
- allow or deny a tool call, and answer Claude's questions;
- move it from your server back to your computer, with **Switch to laptop**.

You also start a new session or open a past one there. For a new session, you choose Claude's permission mode:
**Ask before edits** (the default), **Accept edits** or **Plan only**. During a session, you change it at the top of
the chat. A session open in a terminal keeps the mode it has there.

- Allowing a tool call that runs on your computer asks for your passkey, unless you used it in the last 15 minutes.
  Choosing **Accept edits** for a session on your computer asks for it too.
- While a session is open in a terminal on your awake computer, type there. A prompt from the web app waits, or is
  refused with a message.
- The web app sends no notifications. Open it to see whether Claude waits for you.

## Your files

The **Files** tab shows your workspace: the folder you linked, with your `CLAUDE.md` files.

- View text and code, images, PDFs, audio, video, spreadsheets as tables, and Markdown files as formatted pages.
- Upload files. Download a file, or a folder as a zip.
- Edit text and code files of up to 2 MiB. If the file changed since you opened it, choose: overwrite, merge, or
  save a conflict copy beside it.
- Choose **Open in app** to edit a file in another app on your phone. Come back, then choose **Replace with new
  version**.
- Open a file's history to restore an earlier version, or restore a deleted file. Lunafold keeps each earlier
  version for 30 days, up to the newest 500 versions of a file. A restore is a new version, so you can undo it.
- See your conflict copies. When two machines change one file, the second change is saved beside it as a copy.

Restore covers your files, `CLAUDE.md` files included, but not the conversation. To open your files in Finder or in
a file app, see [Open files in a file app](https://lunafold-snowy.vercel.app/docs/file-apps.md).

## Status and settings

- **Status** tab: choose the mode, under "Where sessions run". See your server, today's API cost, warnings and the
  size of your stored files. Lunafold holds a delete of many files until you confirm or reject it here.
- **More** tab: **Settings**, such as the daily limit on API spending and how long file history stays. You also
  find **Devices**, **Passkeys**, **Signed-in browsers**, and **Connect a file app** for app passwords.

## In the beta

- A button moves a session to your server.
- The web app shows the projects in each linked folder, with their sessions, and whether a server is paused.

## Next

- [Choose where sessions run](https://lunafold-snowy.vercel.app/docs/modes.md): which machine runs a session.
- [Open files in a file app](https://lunafold-snowy.vercel.app/docs/file-apps.md): your workspace in Finder or on your phone.
