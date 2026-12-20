# Connect a server

> **Status.** Works today in the early version, during setup only. The beta adds `lunafold add`, at any time.

Connect any Linux machine with Docker, and Claude keeps working there while your computer sleeps.

Lunafold has no server of its own and rents you none: you bring a server, at any provider or at home. Your server
gets your linked folder with its conversation, your `CLAUDE.md` files and Claude's context, so Claude continues there
from the last saved point.

## What a server needs

- **Linux with Docker.** A virtual machine or bare metal, x86-64 or ARM64. Docker is installed, and your user can run
  it, or run it with `sudo`. Over SSH, `sudo` must work without a password. At a terminal on the server, it may ask
  for yours. When the installer needs `sudo`, it never adds your user to the `docker` group, so your own `docker`
  commands there need `sudo` too. A machine that is itself a container without Docker of its own, such as a
  RunPod pod, does not work.
- **A way in.** SSH from your computer. Without SSH: a terminal on the server where you can paste a line, and a way
  to copy one file there. The pasted line needs `sha256sum` on the server.
- **HTTPS going out.** The server connects out to your hub, so you open no port. It also downloads its image and
  Claude Code.
- **Free disk.** The image takes about 1.5 GB. Add room for your folder.
- **Claude's sign-in.** An Anthropic API key. Each server keeps its own copy.

For most coding, 2 CPUs and 4 GB of memory are enough. Big builds want 8 CPUs and 16 GB, and data work more memory.

## Connect a server today

Today you connect a server only while you run setup for the first time. Setup refuses to add one later, with the error
`machine_change_unsupported`. [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) has the commands. Setup connects the server
in one of two ways:

1. **Over SSH,** with `--own-host user@host`. Setup installs Lunafold on the server through your SSH connection.
2. **With a line to paste,** with `--own-one-liner`, when your Mac cannot reach the server over SSH. Setup prints
   two steps: copy the file `deploy/install.sh` from your copy to the server, then run the line it prints there.

So the second way still needs some way to copy one file to the server. Setup's example uses `scp`, which needs SSH:
when you have SSH, use `--own-host`. Paste the line within one hour: its code works once. The installer asks for Claude's sign-in, and
hides what you type. When the line has finished on the server, press Enter in setup.

Lunafold's tests connect a test server that runs in Docker. No real server has been tested yet. The server's
container gets no access to a GPU.

## Claude's sign-in on a server

Use an Anthropic API key. Setup also offers a token from `claude setup-token`, and offers it first. A Claude
subscription on a server is being checked against Anthropic's terms, so choose the API key for now. Your sign-in
never passes through your hub.

To change the key later, run this on your computer. It asks for the key, hides it, and writes it to your server over
SSH.

```sh
# change Claude's key on your server
lunafold agent auth set \
  --ssh user@host --now
```

`--now` restarts the container with the new key, which needs Docker's Compose plugin on the server. Without Compose,
the server uses the new key from its next restart.

## What Lunafold puts on a server

The installer writes two files into `~/.lunafold` on the server, `machine.env` and `compose.yaml`, and only your user
can read them. It pulls the image and starts one container, `lunafold-machine`, with one Docker volume,
`lunafold-data`.

Inside the container, Claude runs as a normal user, not as root, so it cannot install system packages. The file
`machine.env` holds Claude's sign-in, and anyone who can run Docker on the server can read it: connect only a
server you trust.

## In the beta

```sh
# beta: connect a server at any time
lunafold add user@host
```

- `lunafold add` checks the server over SSH, installs Lunafold there, asks your OK on your phone, and gives the
  server its own Claude sign-in over SSH.
- A server you cannot reach over SSH gets one line from your phone to paste on it. That line also needs `curl`.
- The same line can be your provider's startup script, so a new server connects itself on its first boot. You add
  Claude's sign-in afterwards, from your computer over SSH or at a prompt on the server.
- When your server has no Docker, Lunafold offers to install it on Debian and Ubuntu.
- A machine with a GPU connects like any other. It needs an NVIDIA card with its driver and NVIDIA's Container
  Toolkit: Lunafold sets the toolkit up for you, or tells you what is missing.
- A job you start in the background, for example with `nohup`, keeps running when the session moves back.
- A server gets only the projects you use there, with the `CLAUDE.md` files above them. Claude makes each project
  ready once per server.
- You keep several servers connected, and pause, stop or start each one: see
  [Manage your servers (beta)](https://lunafold-snowy.vercel.app/docs/manage-servers.md).

## Next

- [Choose where sessions run](https://lunafold-snowy.vercel.app/docs/modes.md): when a session runs on your server.
- [Close the lid and come back](https://lunafold-snowy.vercel.app/docs/handoff.md): your first handoff, step by step.
