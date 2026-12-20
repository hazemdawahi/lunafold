# Machines

> **Status.** Early version: one server, connected in the first setup over SSH or with a file you copy and a line you paste, tested in Docker and not yet on a real server, without GPU access. Beta: `lunafold add` at any time, one pasted line, a startup script, several servers with pick, pause and resume, and GPU access.

This page answers how you bring your own machines to Lunafold: what a server needs, the three ways to connect one,
how you use several servers in the beta, what Lunafold never does to a server, and who bills what.

Lunafold has no server of its own and rents you none. A server is any Linux machine with Docker that you connect, at
any provider or at home. A computer is a machine you work at. A server gets your linked folder with its
conversation, your `CLAUDE.md` files and Claude's context, so Claude continues there from the last saved point.

## What a server needs

| Need | Detail |
| --- | --- |
| Linux with Docker | A virtual machine or bare metal, x86-64 or ARM64. Docker is installed and your user can run it. Lunafold uses the Compose plugin when the plugin is there. In the beta, Lunafold offers to install Docker when it is missing. A machine that is itself a container without a Docker of its own, such as a RunPod pod, does not work. |
| A way in | SSH from your computer, or any terminal on the server where you can paste a line. A web console is enough. The pasted line needs `sha256sum` on the server, and in the beta also `curl`. |
| HTTPS going out | The server connects out to your hub, the part of Lunafold that runs in your own Cloudflare account, so you open no port. The server also downloads its image and Claude Code. |
| Free disk | The image takes about 1.5 GB. Add room for your folders. |
| Claude's sign-in | An Anthropic API key, which each server keeps as its own copy. The section on Claude's sign-in says more. |
| Size | 2 CPUs and 4 GB of memory for most coding, 8 CPUs and 16 GB for big builds, more memory for data work, and an NVIDIA GPU for training (GPU access is beta). |

## Three ways to connect a server

All three run the same installer on the server. Then the server appears in Lunafold. The early version connects a
server in the first setup only: setup refuses to add one later (error `machine_change_unsupported`).

| Way | What you do | Works |
| --- | --- | --- |
| 1. SSH from your computer | Run one command on your computer. Lunafold uses your SSH keys. | Early version: in the first setup only. Beta: at any time |
| 2. A line on the server | Paste a line into a terminal on the server. Use this way when you reach the server only through a web console. | Early version: in the first setup only, with a file to copy first. Beta: at any time, one line |
| 3. The same line as a startup script | Give the line to your provider as the startup script of a new server. The server connects itself on its first boot. Claude's sign-in is not in the line: you add it afterwards, from your computer over SSH or at a prompt on the server. | Beta |

**Way 1, SSH.** `user@host` is the SSH address of your server. Lunafold sends the installer and Claude's sign-in
through the SSH connection itself, never on a command line.

**Way 2, a line on the server.** Setup prints what to run, and you never write it by hand. The line holds your
hub's address, a code that works once and expires after one hour, the exact image and a checksum of the installer.
The installer asks for Claude's sign-in at a prompt and does not show what you type. In the early version, from a
checkout, setup prints two steps: you copy `deploy/install.sh` to the server (setup prints an `scp` example), then
you paste the line, which checks the copy and runs it. In the beta, one line downloads the installer, checks it and
runs it, and you get the line in the terminal or from "Add machine" in the web app.

```sh
# beta: connect a server at any time
lunafold add user@host
# early version, from a checkout, in the first setup: way 1, over SSH
node setup/dist/cli.js init --dev "$PWD" --machine own \
  --own-host user@host --image <ref>
# early version, from a checkout, in the first setup: way 2, prints the steps
node setup/dist/cli.js init --dev "$PWD" --machine own \
  --own-one-liner --image <ref>
```

`<ref>` is the server image, pinned by its digest: `ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest>`.
The file `release-digests.json` of a Lunafold release names that release's image.

## Claude's sign-in on a server

The early version's setup also accepts a subscription token from `claude setup-token`, and offers that token first.
Whether a subscription may be used on a server is being checked against Anthropic's terms, so choose the API key
for now. Claude's sign-in never passes through your hub.

To change the sign-in later, run this command on your computer (early version). The command asks for the key at a
prompt and writes the key to the server over SSH. `--now` restarts the container with the new key, which needs
Docker Compose on the server: without Compose the command writes the key and stops with a message.

```sh
lunafold agent auth set --ssh user@host --now
```

## Several machines: pick, pause, resume (beta)

The early version connects at most one server. In the beta you keep several connected, for example a small server
and a strong one, and you pick one per task.

| You want to | How (beta) | What happens |
| --- | --- | --- |
| See your machines | `lunafold machines`, or the web app | Each server shows its name, CPU, memory, disk, GPU and state: online, offline or paused. |
| Pick a server | `lunafold use <name>`, or the web app | For one session or as the default. One machine at a time still holds a session. If the server is offline, you get a clear message and the session stays where it is. |
| Pause a server | In the web app or the terminal. The plan names no command yet | The server takes no sessions. What was running there moves back to your computer or pauses. |
| Resume a server | In the web app or the terminal | The server takes sessions again. |

Pausing is not switching off: a paused server keeps running, so your provider keeps billing it, and Lunafold says
so when you pause. Shutting a server down from Lunafold comes after the beta.

## A machine with a GPU (beta)

A machine with a GPU connects like any other machine with Docker. To use the GPU, the server needs an NVIDIA card
with its driver and NVIDIA's Container Toolkit. The early version gives the container no access to a GPU.

- The driver is there and the toolkit is missing: the installer offers to install the toolkit and to set Docker up
  for it. The installer then proves the result with a small GPU run in a container.
- The driver is missing: you get a clear message with the fix for the server's system.
- Datasets and model weights do not sync by default. You allow a folder when you want its files synced.
- A job you start in the background, for example with `nohup`, keeps running when the session moves back.

## What Lunafold never does to a server

- Lunafold never creates, resizes, deletes, starts or switches off a server that you connected, and opens no port
  on it. You do those things at your provider. Your server is always on, so a session never waits for a boot.
- One exception, being switched off: the early version's setup can create a machine at Fly.io, and Lunafold starts,
  stops and resizes that machine. From the beta on, you bring your own machine.

What the installer does on a server today: it writes two files that only your user can read into `~/.lunafold`
(`machine.env` and `compose.yaml`), pulls the image, and starts one container named `lunafold-machine` with one
Docker volume named `lunafold-data`. Inside the container, Claude runs as a normal user, not as root. `machine.env`
holds Claude's sign-in, and anyone who can run Docker on the server can read it: connect only a server you trust.

## Who bills what

Lunafold is free and bills you nothing. You pay your own providers. Your server's provider bills the server for
as long as it exists. Cloudflare bills the hub and the storage. Its free plan has daily limits, and past them sync
stops until midnight UTC. Anthropic bills Claude's use on the server to your API key. By default, sessions on a
server pause for the day after $25 of API spending. Every price and limit: [costs and limits](https://lunafold-snowy.vercel.app/docs/hosting.md).

## Next

- [Computers](https://lunafold-snowy.vercel.app/docs/computers.md): the same folder on another computer.
- [Modes](https://lunafold-snowy.vercel.app/docs/modes.md): choose when a session runs on a server.
