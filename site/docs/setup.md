# Set up

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Set up your first computer with one command, then open Lunafold on your phone.

## You need

- A Mac, a Linux PC or a Windows PC, with Node.js 22.19 or later and Claude Code.
- A Cloudflare account. A free one works, and setup never asks for a card.
- Your phone.

## Run setup

1. In your projects folder, such as `~/dev`, run one command:
   ```sh
   npx lunafold init
   ```
   In your home folder, it picks the folder that holds the projects where you used Claude. It tells you which folder it
   links.
2. Sign in to Claude Code if you're signed out, then to Cloudflare, and choose **Allow** there.
3. Scan the QR code with your phone, and confirm with your face, fingerprint or screen lock. That makes your passkey:
   it signs you in from then on, without a password.

Every project in that folder shows up on its own. Add servers and other computers later, with one line from your
phone.

## Let your phone ring

1. On an iPhone, tap **Share** in Safari, then **Add to Home Screen**. Open Lunafold from there, and sign in.
2. In the web app's settings, tap **Turn on notifications**, then **Allow**.
3. Tap **Send a test**.

Other phones and computers start with step 2. To add another phone, choose **Get a setup link** in the web app's
settings, and open that link on the phone.

## Update or remove

To update Lunafold, or to pick up where setup stopped, run setup again:

```sh
npx lunafold init
```

To remove Lunafold, your hub and the container on your server:

```sh
npx lunafold uninstall
```

The folder on your computers stays. Your hub's copy goes, with the history of your files.

Lost every passkey? [Security](https://lunafold-snowy.vercel.app/docs/security.md) has the way back in.

## Next

- [Add your machines](https://lunafold-snowy.vercel.app/docs/machines.md): another computer or a server.
- [Sessions](https://lunafold-snowy.vercel.app/docs/sessions.md): start one, and move it with a tap.
