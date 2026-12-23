# Sessions

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Start a session, move it to another machine with a tap, and follow it from your phone.

## Start a session

On your phone, choose **New session**, then pick the project, agent, model and machine. Or start Claude Code in a
terminal, in your linked folder. It takes the same arguments as `claude`:

```sh
lunafold claude
```

A terminal can also pick the machine for new sessions, by its name:

```sh
lunafold use build-box
```

## Move it with a tap

Tap the machine at the top of the session, then **Move to build-box**, or any other machine.

- Nothing moves by itself.
- A move waits for the agent's current step to end, then syncs and moves. You can also move right away.
- To keep Claude working with your laptop closed, move the session to a server first, or start it there.
- If your laptop sleeps, a session on it waits. Your phone offers to continue it on a server, with one tap.

## Follow it from your phone

Open the web app at your hub's address, and sign in with your face, fingerprint or screen lock.

- [Your phone rings](https://lunafold-snowy.vercel.app/docs/setup.md#let-your-phone-ring) when a session needs you, and when a reply of more than 5 minutes
  ends. It also rings a minute after your computer falls asleep in the middle of a reply.
- It stays silent if you answer within 6 seconds, or touched the session on a screen in the last 2 minutes. For a
  `claude` you typed in a terminal, it rings once nobody has used that computer for 2 minutes.
- Send prompts, answer the agent, and allow or deny its tool calls.
- Claude asks before it edits a file or runs a command. To change that, tap the session's permission mode.
- In Auto mode a second model checks each action. In Bypass permissions nothing asks. The first time you pick one of
  the two, confirm with your face, fingerprint or screen lock. After that they're one tap on every machine.
- In the web app's settings, pick the mode new sessions start in, or turn those two off again.
- A folder can hold commands of its own, such as hooks. The first session there lists them: tap **Trust with passkey**.
- While the session is open in a terminal, type there: your phone can't send prompts until you close it.

## Projects and parallel sessions

- Every git repository in your linked folder is a project, and so is every folder where a session ran.
- A session started outside your folder asks once whether to add it.
- A server gets only [the projects you use there](https://lunafold-snowy.vercel.app/docs/what-syncs.md), and Claude sets each one up.
- Several sessions can work on one project together. Each extra one works in its own copy and git branch.
- Lunafold runs the project's checks, shows you the changes, and merges after your OK.

## Details

Claude's question waits 1 hour for your answer. After that it's cancelled, and the session waits for your prompt. A
reply on a server can run for 4 hours. Change both times in the web app's settings.

## Next

- [Add your machines](https://lunafold-snowy.vercel.app/docs/machines.md): a server keeps working while your laptop sleeps.
