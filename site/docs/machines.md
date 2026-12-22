# Add your machines

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Add a computer or a server any time after setup, with one line from your phone.

## Another computer

1. On your phone, choose **Add machine**. It shows one line.
2. On the new computer, install Node.js 22.19 or later, sign in to Claude Code, and type that line:
   ```sh
   npx lunafold join lunafold-abc123.you.workers.dev
   ```
3. On your phone, type the code it prints, and confirm with your face, fingerprint or screen lock.

Your folder downloads with your `CLAUDE.md` files and Claude's conversations, then stays in sync. In WSL2, keep it in
the WSL file system, not under `/mnt/c`.

## A server

Any Linux machine with Docker works, at any provider or at home, on x86 or ARM. Choose **Add machine** on your phone,
run its line on the server, then tap yes at **Is this your server?** The line needs `curl`, and can be a startup script.

Or add it from your computer, with your SSH keys:

```sh
lunafold add user@your-server
```

- **Claude there** uses your Claude plan. Once the server is ready, Claude's own sign-in opens in your terminal: open
  its link, sign in, and paste the code. Prefer an Anthropic API key? Paste that when Lunafold asks. After a startup
  script, or when your phone says that the sign-in ends, run `lunafold agent login claude --on user@your-server`.
- **Docker:** the user you connect as must be able to run it, or to use `sudo` without a password. On Debian and
  Ubuntu, Lunafold offers to install it.
- **A GPU?** An NVIDIA card with its driver is enough: Lunafold sets up the Container Toolkit. RunPod pods won't work.
- **Size:** 2 CPUs and 4 GB of memory for most projects, 8 CPUs and 16 GB for big builds.

## Stop and start a server

- **Stop** syncs everything, then powers the server off. Its sessions wait until you start it again or move them.
- **Start** is one button. Another of your machines runs your provider's tool, such as `aws`, so stay signed in to it
  there. At home, one of your computers wakes the server over your network.
- **Every machine off?** On AWS or Google Cloud, your phone can start it with a key that can only start and stop it.
- **Stop when idle** is off by default. It stops a server where nothing has run for a time you choose.
- **The bill:** AWS and Google Cloud stop billing a stopped server's computing time. Hetzner and DigitalOcean bill
  until you delete it. Lunafold never creates, resizes or deletes a server.

## Open an app that runs on a server

Only you can open it, and the server opens no port to the internet:

```sh
# list the ports that programs listen on
lunafold ports
# open port 3000 at localhost:3000
lunafold ports open 3000
```

## Next

- [Sessions](https://lunafold-snowy.vercel.app/docs/sessions.md): pick the machine for each session.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what each machine gets.
