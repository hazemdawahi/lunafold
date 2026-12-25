# Use another agent

Add an agent once, and all your machines have it. Start a session with it, or let it go on with one that you have.

## Add it

1. In the web app, open **Settings**, then **Agents**. Search for yours, such as OpenCode, Goose or Cline.
2. Tap **Add**, and confirm with your face, fingerprint or screen lock. Lunafold installs it on each of your machines.
3. Tap **Sign in** next to a machine. The maker's own sign-in opens on your computer.

That's all: no file to edit and no command to type. A machine that is off gets the agent when it's on again.

For a server, the sign-in opens on the computer you added it from. Did you add it with a line from your phone? Then the
app shows you a line to paste on the server.

## Work with it

- **Start a session:** choose **New session**, and pick it next to **Agent**.
- **Go on with a session:** tap the agent at the top, and pick another one. It gets
  [your files and the conversation](https://lunafold-snowy.vercel.app/docs/agents.md#what-goes-along).
- **Change the machine:** tap the machine, as always. Most agents move between two replies, not in the middle of one.

## Add one that isn't in the list

It has to speak the [Agent Client Protocol](https://agentclientprotocol.com). Save a file with its command on your
computer, such as `~/.lunafold/agents/acme.json`:

```json
{
  "name": "Acme Agent",
  "command": ["acme", "acp"],
  "modesThatAsk": ["ask"]
}
```

`modesThatAsk` names the modes in which it asks you before a change. It runs on that computer only.

## Details

- An agent is a program. It can read your files and the sign-ins of your other agents, like every program that you run.
- Many of them load files from your project without asking. So Lunafold asks you once per project, before their first start.
- To remove an agent, open its page in **Agents**. You can still read its sessions, and its own settings stay.

## Next

- [Agents](https://lunafold-snowy.vercel.app/docs/agents.md): how the big ones differ, and what goes along when you switch.
- [Sessions](https://lunafold-snowy.vercel.app/docs/sessions.md): start one, and follow it from your phone.
