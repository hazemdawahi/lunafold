# Continue on another machine

> **Status.** Works today in the early version, with one Mac and one server. The beta adds the choice of machine
> for each session.

Continue a session on another machine: your files, your `CLAUDE.md` files and Claude's context are already there,
so Claude goes on where it was. A session is one conversation with Claude. A handoff is a session moving to another
machine.

## You choose where it runs (beta)

- **It stays where you start it.** When you start a session, you pick the machine: one of your computers or
  servers. The session stays there until you pick another. Nothing moves by itself.
- **While your computer sleeps.** To keep Claude working, start the session on a server: a Linux machine with
  Docker that you connected. A session on a computer that sleeps waits, and goes on when the computer wakes.
- **Continue somewhere else.** Pick another machine for the session, in the web app or in a terminal. Unless you
  choose right away, Lunafold waits for the end of Claude's current step. It saves and syncs everything, then moves
  the session.
- **A computer that wakes** never takes a session back by itself.
- **One tap to continue.** When your computer sleeps with a session on it, your phone offers to continue it on a
  server. Nothing moves until you tap.
- **Never stuck.** The web app shows what a handoff waits for. If a move does not finish within a time limit, it
  stops, and the session goes back to your computer.
- **Every computer.** A handoff also works from a Linux PC, and from a Windows PC through WSL2.

## Today, in the early version

Today one mode decides where all your sessions run, and Auto is the default. A session runs on your computer while
it is awake. When your computer sleeps, a running session moves to your server, and stays there until you switch it
back. Without a server, your sessions pause while your computer sleeps: see [Connect a server](https://lunafold-snowy.vercel.app/docs/machines.md).

In your linked folder, start Claude Code with `lunafold claude`, which takes the same arguments as `claude`.
Lunafold can then stop Claude for a handoff, and start it again when the session comes back.

```sh
# set Auto mode, if it is not set
lunafold mode auto
# in your linked folder: start Claude
lunafold claude
```

### Close the lid

1. Close the lid while Claude works. Sleep, shutdown and logging out work the same way.
2. On your phone, open the web app and the session. The chat shows "Moved to the cloud machine": that is your
   server.
3. Follow Claude there: read the chat, answer its questions and send prompts.

Your computer has up to 20 seconds to upload what changed: your files, your `CLAUDE.md` files, and the conversation
with Claude's context. Your server then downloads it, and continues the session where it was last saved. A reply
that was cut off continues on the server.

If 20 seconds are not enough, the server starts from what arrived. The rest uploads when your computer wakes, as
new versions or as conflict copies. A conflict copy is a second file beside the first, so that you keep both.

A session does not move in these cases:

- **An idle session stays.** A session is idle while Claude is not replying. If you send it a prompt from the web
  app, it then runs on your server.
- **Laptop mode.** Your sessions pause until your computer wakes.
- **Cloud mode.** Your sessions already run on your server, so nothing moves.
- **The server cannot run Claude.** The session pauses until your computer wakes, or until the server can run it.
  This happens when the server is offline, when Claude is not signed in there, or when the day's limit on API
  spending is reached.

### Open the lid and switch back

When you open the lid, the session stays on your server, in case Claude is still working. A running reply goes on
there, and new prompts run there too. To bring the session back, choose **Switch to laptop**: "laptop" means your
computer.

1. In the web app, open the session and choose **Switch to laptop**.
2. While Claude replies, choose **Switch when this reply ends** or **Stop and switch now**. With "now", the reply
   stops on the server and continues on your computer.

A `lunafold claude` terminal that has the session open also asks you, when your computer wakes:
`Switch to laptop now? [y/N]`. Type `y` to switch, or press Enter to keep the session on the server. While Claude
replies, it offers `1` for when this reply ends, and `2` for now.

From any terminal on your computer:

```sh
# list your sessions with their ids
lunafold sessions
# switch when the reply ends
lunafold bring-back <sessionId>
# stop the reply, continue it here
lunafold bring-back <sessionId> --now
```

To switch, your computer must be awake and connected. In Cloud mode, change to Auto first, with
`lunafold mode auto`.

### If your computer crashes

In Auto mode, when your computer crashes or loses the network during a reply, your server takes over after about a
minute. It continues from what your computer uploaded last. When your computer comes back, the session stays on the
server. The files that your computer changed after it lost the session become conflict copies.

### Claude in a terminal

- **A plain `claude` works too, with a gap.** A plain `claude` is one you start with `claude`, not with
  `lunafold claude`: a handoff cannot interrupt it. After its session moved, it can keep changing files for some
  seconds after your computer wakes. It also goes on while your computer cannot reach your hub, the part of
  Lunafold in your Cloudflare account. Then it says that the session moved, and blocks new prompts. Exit it, then
  run `lunafold claude --resume <sessionId>`. In the beta, it stops as soon as its session moves.
- **One place to type.** While a session is open in a terminal on your awake computer, type your prompts there. A
  prompt from the web app waits until that terminal closes, or is refused with a message.
- **"Lunafold cannot drive".** When the web app says this, a plain `claude` has the session open. Close it, then
  run `lunafold claude --resume <sessionId>`.

## Next

- [Choose where sessions run](https://lunafold-snowy.vercel.app/docs/modes.md): which machine runs a session.
- [Follow Claude from your phone](https://lunafold-snowy.vercel.app/docs/access.md): read, answer and steer a session.
