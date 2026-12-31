# Use it from your agent

Let Claude Code, Codex or T3 Code run commands on your other machines, after one line from you.

## Add the tools

Type the line for your agent once on each computer. The full path matters: an app doesn't always find the short name.

| On a Mac, Linux or WSL2 | Type this once |
| --- | --- |
| Claude Code | `claude mcp add --scope user lunafold -- ~/.lunafold/bin/lunafold mcp` |
| Codex | `codex mcp add lunafold -- ~/.lunafold/bin/lunafold mcp` |

| On Windows, in PowerShell | Type this once |
| --- | --- |
| Claude Code | `claude mcp add --scope user lunafold -- "$HOME\.lunafold\bin\lunafold.exe" mcp` |
| Codex | `codex mcp add lunafold -- "$HOME\.lunafold\bin\lunafold.exe" mcp` |

Then start your agent anew in your synced folder, and ask "Which machines do I have?" It names the ones that
`lunafold machines` lists. In WSL2, set up Lunafold and your agent there, both in the same terminal.

## T3 Code

Its Claude and Codex threads load the tools that those agents have. So the lines above are enough. A thread with "New worktree"
can lie outside your synced folder, and from there no command starts.

## Who says yes

| Agent | Before it starts a command on another machine |
| --- | --- |
| Claude Code | It asks you every time, also when it skips its other questions |
| Codex | It asks you, unless you turned off both its approvals and its sandbox. Then it starts without a question |
| T3 Code | A Claude thread asks you. A Codex thread in "Full access", the default there, starts without a question |

Do you want to be asked every time? Leave Codex's approvals on, and answer "Allow", not "for this session" or "Always allow". In
T3 Code, choose "Supervised". An agent can also type `lunafold run` itself: then its own rules for commands decide.

## Without an agent

Lunafold needs no AI. The same four things work in a terminal. Use them in a script too: nobody can say yes there, so `claude -p`
and a normal `codex exec` start nothing.

| You want to | Command |
| --- | --- |
| See your machines | `lunafold machines` |
| Start a command | `lunafold run gpu-box -- npm test` |
| See your jobs | `lunafold jobs` |
| End one | `lunafold jobs stop "npm test"` |

## Details

To take the tools away, type `claude mcp remove --scope user lunafold` or `codex mcp remove lunafold`. Do it too when you
uninstall Lunafold: the line then leads nowhere.

## Next

- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): files, results and what ends a job.
- [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): what your agent should know about Lunafold.
