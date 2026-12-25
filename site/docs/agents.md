# Agents

Switch to another agent without explaining your project again. Lunafold works with Claude Code, Codex, OpenCode and
Antigravity CLI, which is Google's.

## Switch in the middle of a session

![The list of agents on a phone: Claude, which is picked, then Codex, OpenCode and Antigravity.](https://lunafold-snowy.vercel.app/docs/img/agents.webp "Claude is Claude Code here, and Antigravity is Antigravity CLI.")

1. Tap the agent at the top of the session, and pick another one.
2. Sign in, if that agent is new on this machine.
3. Write your next message, such as "Go on".

A reply that still runs ends first. You can switch back at any time: the first agent then reads what happened since.

## What goes along

- Your files, uncommitted changes too.
- The conversation, as text. A long one goes as a summary with your latest messages.
- The [jobs](https://lunafold-snowy.vercel.app/docs/jobs.md) that run, and what they printed.
- Your skills, and the MCP servers your project shares.

The first agent keeps its private thinking, its hooks and plugins, and the permissions you gave it. So the next one
asks you again.

## How they differ

| Agent | You sign in with | A session can change its machine |
| --- | --- | --- |
| Claude Code | Your Claude plan or an API key | At any time, also in the middle of a task |
| Codex | Your ChatGPT plan or an API key | At any time, also in the middle of a task |
| OpenCode | An Anthropic or OpenAI API key | Between two replies |
| Antigravity CLI | Your Google account | Between two replies |

You sign in once on each machine, on the maker's own page. On a server, you may have to paste a code from there.
Lunafold never sees or copies a login.

## Details

- The next agent's maker gets the conversation. Lunafold says so before the first switch.
- OpenCode and Antigravity CLI keep their own settings on each machine.
- Gemini CLI isn't in this table: since June 18, 2026, Google keeps it only for companies and API keys.
- Start a session in Lunafold if you want to move it. One that you typed as plain `codex`, `opencode` or `agy` stays on
  that computer.
- About 30 more are one tap away, such as Goose and Cline: [Use another agent](https://lunafold-snowy.vercel.app/docs/use-another-agent.md). They move between
  two replies, too.
- These names belong to their makers. Lunafold is an independent project.

## Next

- [Use another agent](https://lunafold-snowy.vercel.app/docs/use-another-agent.md): add one, sign in, and start.
- [Jobs keep running](https://lunafold-snowy.vercel.app/docs/jobs.md): what keeps running when an agent stops.
