# Set up (beta)

> **Status.** Planned for the beta, early 2027. Today: [the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Set up your first computer with one command, then add your other machines.

## You need

- A Mac, a Linux PC or a Windows PC through WSL2, with Node.js and Claude Code.
- A Cloudflare account with R2 file storage turned on. Cloudflare may ask for a payment method.
- Your phone.

## Run setup

1. Go to the folder that holds your projects, and run setup:
   ```sh
   # beta: set up, and link ~/dev
   cd ~/dev && npx lunafold init
   ```
2. Pick your agent and sign in, then continue with Cloudflare in the browser that opens.
3. Scan the QR code with your phone, and confirm with Face ID or your fingerprint.

## Update, recover or remove

```sh
# beta: update, or pick up where setup stopped
npx lunafold init
# after you lost every passkey
npx lunafold init --recover
# remove Lunafold, your hub and your server's container
npx lunafold uninstall
```

## Next

- [Add your machines (beta)](https://lunafold-snowy.vercel.app/docs/machines.md): add a computer or a server after setup.
- [Start a session](https://lunafold-snowy.vercel.app/docs/sessions.md): pick the project, agent, model and machine.
