# Modes

> **Status.** Early version (0.1.3 for Macs, built from source): the three modes, the handoff when your computer sleeps and Switch to laptop work with one Mac and one server. Beta: the same on a Linux PC and on a Windows PC through WSL2, a pick among several servers with pause and resume, and a handoff that shows what it is waiting for.

This page answers on which machine a session runs, when a session moves to another machine, and how you bring a
session back.

The names on this page: a session is one conversation with Claude. A computer is a machine you work at, and a
server is a Linux machine with Docker that you connected. A handoff is a session moving to another machine. The web
app is the page that your own hub serves, which you open on your phone.

## The three modes

A mode says which machine runs your sessions. One mode applies to all your sessions, and the mode never changes by
itself.

| Mode | Where sessions run | When your computer sleeps |
| --- | --- | --- |
| Auto (default) | On your computer while your computer is awake, on your server while your computer sleeps | A running session moves to the server |
| Laptop | Always on your computer | Sessions pause, and continue when your computer wakes |
| Cloud | Always on your server, even while your computer is awake | Nothing moves |

```sh
# print the current mode
lunafold mode
# set the mode
lunafold mode auto
lunafold mode laptop
lunafold mode cloud
```

You can also change the mode in the web app. A change to Laptop or to Cloud moves running sessions at once: a
running reply stops and continues on the other machine. If you choose Laptop while your computer sleeps, the reply
stops on the server and continues when your computer wakes. A change to Auto stops no running reply. In Cloud mode,
a prompt that you type into Claude Code in a terminal on your computer is blocked with a message.

## Auto mode, step by step

1. **You close the lid.** The same happens when your computer sleeps or shuts down, or when you log out. Lunafold
   has up to 20 seconds to upload the workspace's changes, your `CLAUDE.md` files among them, and the conversation
   with Claude's context. Then your computer gives the session up, and the server downloads what was uploaded and
   resumes the session where it was last saved. A reply that was cut off is continued on the server.
2. **The server works.** You follow the session in the [web app](https://lunafold-snowy.vercel.app/docs/access.md). You send prompts and answer Claude's
   questions in the web app.
3. **You open the lid.** The session stays on the server, because Claude may still be working there. A running
   reply goes on, and prompts that you send meanwhile run on the server.
4. **You choose Switch to laptop.** If Claude is in the middle of a reply, you choose one of two ways: switch when
   the reply ends, or switch now. With "now", the reply stops on the server and continues on your computer.

Three cases differ from these steps:

- **An idle session.** A session is idle while Claude is not replying. A session that is idle when you close the
  lid does not move. If you then send a prompt from the web app, the session runs on the server.
- **A server that cannot run the session.** When the server is offline, a daily limit is reached or Claude is not
  signed in on the server, an awake computer runs the session instead. With no server connected, sessions pause
  while your computer sleeps.
- **A computer that vanishes.** When your computer crashes or loses the network, the server takes over after about
  a minute. [Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md) has the details.

A server you connected never stops by itself. A machine that the early version created at Fly.io stops after
10 idle minutes, and its sessions then follow Auto mode again. The Fly.io path is being switched off.

## Switch to laptop

"Laptop" in this name means your computer. The switch needs your computer awake and connected, and a mode other than
Cloud. You can switch in three places:

| Where | How |
| --- | --- |
| Web app | Open the session and choose **Switch to laptop** |
| A `lunafold claude` terminal that has the session open | When your computer wakes, the terminal asks `Switch to laptop now? [y/N]`: y switches, Enter keeps the session on the server. While Claude is replying, the terminal offers 1 (when this reply ends), 2 (now) or Enter (keep the session on the server) |
| Command line | `lunafold bring-back <sessionId>` |

```sh
# list your sessions: id, state, where each one is, title
lunafold sessions
# switch when the current reply ends
lunafold bring-back <sessionId>
# stop the reply on the server and continue it on this computer
lunafold bring-back <sessionId> --now
# open the session in this terminal; asks to switch if it is on the server
lunafold claude --resume <sessionId>
# move every session to this computer
lunafold mode laptop
```

## Claude Code in a terminal

- **`lunafold claude`** runs Claude Code with the same arguments as `claude`. Lunafold can then stop Claude Code
  for a handoff and start Claude Code again in the same terminal when the session comes back. Start Claude this way.
- **Plain `claude`** works too, with a known gap. Lunafold follows the session through Claude Code's hooks but cannot
  interrupt or restart Claude Code. When the session has moved to another machine, the terminal says so and blocks
  new prompts, but not at once: for some seconds after your computer wakes, and while your computer cannot reach the
  hub, a plain `claude` can go on beside the other machine. Exit, then run `lunafold claude --resume <sessionId>`.
- **One place to type.** While a session is open in a terminal on your awake computer, you type prompts in that
  terminal. A prompt that you send to that session from the web app waits or is refused with a message.

## When a session pauses by itself

Two limits pause a session without a change of mode. You change both limits in the web app's settings, and
[costs and limits](https://lunafold-snowy.vercel.app/docs/hosting.md) lists every limit.

- **API spending on a server.** By default, sessions on a server pause for the rest of the day (UTC) once Claude's
  API spending on the server reaches $25. The limit counts only spending that is billed to an API key.
- **A question nobody answers.** A question or a permission request from Claude that nobody answers for 1 hour is
  cancelled, and the reply stops. The session continues with your next prompt.

## Planned for the beta

- **Several servers (beta).** You keep several servers connected, pick one for a session or as the default, and
  pause or resume a server. [Machines](https://lunafold-snowy.vercel.app/docs/machines.md) has the details.
- **Linux and Windows computers (beta).** Windows gives WSL2 no warning before the PC sleeps, so a sleeping Windows
  PC is handled like a computer that went away: the server takes over after a short wait.
- **A handoff that explains itself (beta).** A handoff shows what it is waiting for, and the session goes back to
  your computer after a time limit.

## Next

- [Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md): what happens when a handoff is interrupted.
- [Access](https://lunafold-snowy.vercel.app/docs/access.md): follow and steer a session from your phone.
