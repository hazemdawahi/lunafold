# Sessions

A session is one conversation with your agent. Change its machine or its agent at any time: your files and the whole
conversation stay.

## Start a session

On your phone or any computer, choose **New session**. Pick the project, the agent, its model and the machine, then say
what you want.

Or start one in a terminal, in your linked folder. It takes the same arguments as `claude`:

```sh
lunafold claude
```

A terminal can also pick the machine for new sessions, by its name: `lunafold use gpu-box`.

## Change the machine

Tap the machine at the top of the session, then the one you want, such as gpu-box.

![The list of machines on a phone: MacBook Air, My PC with an RTX 4090, and gpu-box with an H100, which is picked.](https://lunafold-snowy.vercel.app/docs/img/sessions.webp "A machine with a graphics card shows its name.")

- A session stays where you put it: nothing moves by itself.
- A move waits for the agent's current step to end, then syncs and moves. You can also move right away.
- To keep your agent working with the laptop closed, move the session to a server first, or start it there.
- If your laptop sleeps, a session on it waits. Your phone offers to continue it on a server, with one tap.

## Change the agent

Tap the agent at the top of the session, and pick another one. It gets the conversation and your files.
[Agents](https://lunafold-snowy.vercel.app/docs/agents.md) says which ones work, and what goes along.

## Follow it from your phone

- [Your phone rings](https://lunafold-snowy.vercel.app/docs/setup.md#let-your-phone-ring) when the agent needs you, and when a reply of more than 5 minutes
  ends. It also rings a minute after your computer falls asleep in the middle of a reply.
- It stays silent if you answer within 6 seconds, or touched the session on a screen in the last 2 minutes. For a
  `claude` you typed in a terminal, it rings once nobody has used that computer for 2 minutes.
- Send prompts, answer the agent, and allow or deny its tool calls.
- Claude asks before it edits a file or runs a command. To change that, tap the session's permission mode.
- In Auto mode a second model checks each action. In Bypass permissions nothing asks. The first time you pick one of
  the two, confirm with your face, fingerprint or screen lock. After that they're one tap on every machine.
- In the web app's settings, pick the mode new sessions start in, or turn those two off again.
- A folder can hold commands of its own, such as hooks. The first session there lists them: tap **Trust with passkey**.
- When a tool wants a password or a token, your phone shows a field for it. Never type one into the conversation.

## Several sessions at once

- Each git repository in your folder is a project, and so is each folder where a session ran. Rename or move it freely.
- A session started outside your folder asks once whether to add it.
- Several sessions can work on one project together. Each extra one works in its own copy and git branch.
- When the project's checks pass, Lunafold merges that work into your branch. One tap undoes it. The first merge waits
  for your OK. So does a change to the tests, the checks or the build.

## Next

- [Jobs keep running](https://lunafold-snowy.vercel.app/docs/jobs.md): tests, renders and training outlast the agent.
- [Add your machines](https://lunafold-snowy.vercel.app/docs/machines.md): another computer, or a server.
