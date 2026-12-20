# Manage your servers (beta)

> **Status.** Planned for the beta, early 2027. Today: one server, connected during setup and always on.

Keep several servers connected, choose one for each task, and pause, stop or start each one. A server is any Linux
machine with Docker that you connected.

## See your servers

The web app shows your machines with their state: online, sleeping or paused. In a terminal:

```sh
# beta: list your machines
lunafold machines
```

It lists each machine with its name, CPU, memory, disk, GPU and state.

## Choose a server

Choose a server for one session, or as the default, in the web app or in a terminal:

```sh
# beta: choose a server by its name
lunafold use <name>
```

- A session runs in one place at a time.
- A session goes back to the server that last ran it.
- When that server is offline or paused, the session runs on your awake computer, or waits. Lunafold moves it to
  another server only when you choose one.
- When you choose a server that is offline, Lunafold says so, and the session stays where it is.

## Pause and resume

Pause stops Lunafold's use of a server, while the server keeps running. You pause and resume a server in the web app
or in a terminal.

- A paused server takes no sessions. What ran there moves back to your computer, or waits.
- A paused server still uploads what its programs wrote.
- Your provider still bills a paused server, and Lunafold says so.
- When you resume it, the server takes sessions again.

## Stop and start

- **Stop** syncs everything, moves the sessions away, and then powers the server off.
- **Start** runs your provider's own start command on your computer. Lunafold writes that command for you when you
  connect the server. You sign in to your provider's tool, and that tool keeps the sign-in, not Lunafold.
- **At home,** one of your computers wakes the machine over your network.

Lunafold tells you whether stopping saves money at your provider:

| Provider | While the server is stopped |
| --- | --- |
| AWS, Google Cloud | They stop billing its computing time |
| Hetzner, DigitalOcean | They bill until you delete the server |

Lunafold never creates, resizes or deletes a server.

## See what runs on a server

```sh
# beta: list the listening ports
lunafold ports
# beta: open port 3000 here
lunafold ports open 3000
```

The first command lists the ports that Claude's programs listen on. An open port works at `localhost:3000` on your
computer, for you only, through your hub. The hub is the part of Lunafold in your own Cloudflare account. The
server opens no port to the internet, and the web app lists its ports too.

## Today

- You connect one server, during setup only. You cannot add or change a server later.
- Your server is always on. Lunafold never starts or stops it, and it never stops by itself, so a session never
  waits for it to start.
- `lunafold machine` shows your server: its state, the Claude Code version there, and today's API cost.
- `lunafold machine start` and `lunafold machine stop` do not apply: they answer that the server is always on.

```sh
# show your server
lunafold machine
```

## Next

- [Connect a server](https://lunafold-snowy.vercel.app/docs/machines.md): what a server needs, and how to connect it.
- [What it costs](https://lunafold-snowy.vercel.app/docs/hosting.md): who bills what.
