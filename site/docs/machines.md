# Add your machines (beta)

> **Status.** Planned for the beta, early 2027. Today: [the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Add another computer with one line from your phone, and a server with one command.

## Another computer

1. On your phone, choose **Add a computer**, and copy the line it shows.
2. On the new computer, with Node.js and Claude Code signed in, run that line:
   ```sh
   # beta: add this computer
   npx lunafold join lunafold-abc123.you.workers.dev
   ```
3. Type the code it prints on your phone.

Your folder downloads with your `CLAUDE.md` files and the agent's context, then stays in sync. On a Windows PC,
keep your folder in the WSL file system.

## A server

Any Linux machine with Docker works, at any provider or at home, on x86 or ARM. Add it from your computer:

```sh
# beta: add a server with your SSH keys and an Anthropic API key
lunafold add user@your-server
```

- **No SSH?** Lunafold gives you one line to paste on the server, or to use as its startup script. It needs `curl`.
- **Docker:** your SSH user can run Docker, or use `sudo` without a password. On Debian and Ubuntu, Lunafold offers
  to install it.
- **A GPU?** An NVIDIA card with its driver is enough: Lunafold sets up NVIDIA's Container Toolkit. A RunPod pod
  won't work, since it has no Docker of its own.
- **Size:** 2 CPUs and 4 GB of memory for most projects, 8 CPUs and 16 GB for big builds.

## Stop and start a server

- **Stop** syncs everything, moves your sessions away, then powers the server off.
- **Start** is one button. One of your machines that is on starts the server with your provider's tool, such as
  `aws`, so sign in to that tool.
- **At home,** one of your computers wakes the server over your network.
- **All off?** On AWS or Google Cloud, your phone can start the server with a key that can only start and stop it.
- **Stop when idle** is off by default. It stops a server where nothing has run for a time you choose.
- **The bill:** AWS and Google Cloud stop billing a stopped server's computing time. Hetzner and DigitalOcean bill
  until you delete it.
- **Never by itself:** Lunafold never creates, resizes or deletes a server.

## Open an app that runs on a server

```sh
# beta: list the ports that programs listen on
lunafold ports
# open port 3000 at localhost:3000, for you only
lunafold ports open 3000
```

## Next

- [Sessions](https://lunafold-snowy.vercel.app/docs/sessions.md): pick the machine for each session.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what each machine gets.
