# Sessions

> **Status.** Works today in the early version. The beta adds picking the machine, projects and parallel sessions.

Start a session, follow it from your phone, and continue it on another machine.

## Start a session

In a folder you linked, start Claude Code like this, or choose **New session** on your phone:

```sh
# takes the same arguments as claude
lunafold claude
```

Today a mode picks the machine: see [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

## Follow it from your phone

Open your hub's address, sign in with your passkey, and add it to your Home Screen.

- Read the chat, send prompts, answer the agent, and allow or deny its tool calls.
- While the session is open in a terminal, type there: prompts from your phone wait until you close it.
- On another phone, sign in with a setup link from **Passkeys**.

## Pick the machine (beta)

Pick the project, agent, model and machine as you start. To move a session, tap its machine at the top.

- The session stays on its machine until you pick another.
- A move waits for the agent's current step to end, then syncs everything, unless you choose right away.
- To keep working with your laptop closed, start the session on a server.
- If your laptop sleeps with a session on it, the session waits. Your phone offers to continue it on a server.

```sh
# beta: pick a machine by its name
lunafold use build-box
```

## Projects and parallel sessions (beta)

- Lunafold finds every git repository in your linked folder, and every folder where a session ran.
- A session started outside your folder asks once to add it.
- A server gets only the projects you use there, and Claude sets each one up.
- Several sessions can work on one project together. Each extra one works in its own copy and git branch.
- Lunafold runs the project's checks, shows you the changes, and merges after your OK.

## Details

Change these two timers in the web app's settings:

- **Wait for an answer**, 1 hour: then the agent's open question is cancelled, and the session waits for your prompt.
- **Longest cloud turn**, 4 hours: then a reply on a server is cancelled.

## Next

- [Add your machines (beta)](https://lunafold-snowy.vercel.app/docs/machines.md): a server keeps working while your laptop sleeps.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what each machine gets.
