# Use it from your agent

Let Claude Code, Codex or T3 Code run commands on your other machines, after you type one line.

## Add the tools

[Set up Lunafold](https://lunafold-snowy.vercel.app/docs/setup.md) first. Then type the line for your agent, once on each computer. Keep the whole path: an agent in an
app often doesn't find `lunafold` alone.

| Your agent | Type this once |
| --- | --- |
| Claude Code | `claude mcp add --scope user lunafold -- ~/.lunafold/bin/lunafold mcp` |
| Codex | `codex mcp add lunafold -- ~/.lunafold/bin/lunafold mcp` |
| Claude Code on Windows | `claude mcp add --scope user lunafold -- "$HOME\.lunafold\bin\lunafold.exe" mcp` |
| Codex on Windows | `codex mcp add lunafold -- "$HOME\.lunafold\bin\lunafold.exe" mcp` |

Restart your agent in your synced folder, and ask "Which machines do I have?" Say yes if it asks you first.

- **On Windows,** type it in PowerShell. If that refuses `claude` or `codex`, type `claude.cmd` or `codex.cmd`. In cmd, use the line
  that `lunafold help` prints.
- **In WSL2,** set up Lunafold and your agent there. `which claude` must not start with `/mnt/`.
- **"Already exists"?** The line is there from before. To change it, [take it away](#details) first.
- **Another agent?** Give it a command server with the same path and the one word `mcp`.

## Who says yes

| Agent | Before it starts a command on another machine |
| --- | --- |
| Claude Code | It asks you every time, also when it skips its other questions |
| Codex | It asks you, or lets a second AI decide. With approvals and sandbox both off, it starts without a question |
| T3 Code | A Claude thread asks you. A Codex thread starts without asking you in "Full access", the default, and in "Auto" |

Do you want to be asked every time?

- **In Codex,** put `approvals_reviewer = "user"` at the top of `~/.codex/config.toml`, leave approvals on, and answer only "Allow".
- **In T3 Code,** choose "Supervised" in the Permissions menu.

An agent can also type `lunafold run` itself, by its own rules for commands. One that skips its questions can end jobs unasked.

## T3 Code

The lines above are enough, on the machine where T3 Code runs its agents. A thread that is open already needs "Restart agent
session" from the command palette. In Settings, Worktrees, choose a place inside your synced folder: outside it, no command starts.

## Without an agent

Lunafold needs no AI. In a terminal or a script, type `lunafold run gpu-box -- npm test`: [more on that](https://lunafold-snowy.vercel.app/docs/jobs.md).
`claude -p` can't ask you in a script, so it starts nothing.

## Details

To take the tools away, type `claude mcp remove --scope user lunafold` or `codex mcp remove lunafold`. Do it when you uninstall
Lunafold too. On Windows, close your agent before you uninstall.

## Next

- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): files, results and what ends a job.
- [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): what your agent should know about Lunafold.
