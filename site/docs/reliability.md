# Reliability

> **Status.** Early version (0.1.3 for Macs, built from source): what this page calls proven was tested with one Mac and one server, for ordinary files, and the section "Known gaps" lists what does not hold yet. Beta: the known gaps closed, and the same cases tested on real machines, with several computers and servers, on Linux and on Windows through WSL2.

This page answers what happens to your files and your conversation when two sides change the same file, the network
drops, the lid closes in the middle of a reply or a machine is offline: what is proven, and which gaps are known.

The names on this page: a workspace is a folder you linked with Lunafold, and a session is one conversation with
Claude. A computer is a machine you work at, and a server is a Linux machine with Docker that you connected. The hub
is the part of Lunafold that runs in your own Cloudflare account and stores what is synced.

## What is proven

An audit on December 19, 2026 checked the six promises below. The core holds, and tests prove it for one Mac and one
server: a file is never half written, the hub never takes a change made from an old version without keeping the other
one, and it never accepts a session's conversation from two places. Nothing is proven for two computers or two servers.

| Promise | What holds for one Mac and one server | What does not hold yet, or is untested |
| --- | --- | --- |
| No silent overwrite | True for ordinary workspace files, and tested. Every change names the version it was based on, and when two changes collide, both are kept | Inside a git repository, at the delete of a whole folder, for a file app that saves by rename, and for Claude's setup files on a server |
| File history | Your hub keeps an earlier version for 30 days after it was replaced or deleted, up to the newest 500 versions of one file | Restore in the web app does not reach every kept version. No test has a history older than 30 days |
| Interrupted transfers | True at the core, and tested with killed processes and cut links. No half-written file appears at a path, nothing half uploaded is listed, and a cut upload goes on at its last stored piece | A large upload on a slow link, and an update of a server. After a real power cut a machine can delete or roll back a file that it had just downloaded, on every machine: the code allows it, and what a real disk does is not shown yet. A transfer longer than two minutes is untested |
| One place at a time | True for what is stored, and tested. One machine at a time holds a session, and the hub refuses the session's conversation from any other machine | Not true for what programs do: a second Claude can still act for some time |
| Sync status | Warnings reach the web app within seconds, and that is tested | The state and the two counts that `lunafold status` prints are wrong in daily use |
| Recovery after being offline | The core holds. A machine that returns downloads first, every change is checked against the version it was based on, and a lost race keeps both versions | Edits by hand after a session was cut off, a machine with a full disk, and a network that refuses the connection. Tested for about 70 seconds offline, never for hours or weeks |

Your `CLAUDE.md` files and Claude's context are synced too. Project `CLAUDE.md` files, memory, plans and tasks follow
the first promise, the conversation follows the fourth, and your Claude Code setup goes one way, from your computer.

## What happens when something goes wrong

A "side" is a machine, the web app or a file app. The last column says whether Lunafold's chaos tests, which break
things on purpose, covered the case. "No" means the rule is in the code and no chaos test covers the case yet.

| What goes wrong | What happens to your work | Tested |
| --- | --- | --- |
| Two sides change the same ordinary file | The change that reaches the hub first keeps the file's name. The other change is saved beside it as a conflict copy. Both stay in the history | Yes |
| One side edits a file while another side deletes or renames that file | The edit survives. The delete stays in the history, and a renamed file keeps its content. The delete of the whole folder is a known gap | Yes |
| The network drops for a few seconds | Only a delay. The session stays on the same machine, and the chat arrives once and in order | Yes |
| An upload or a download is cut off by a network failure or a crash | No half-written file appears, in the hub or on disk. After the reconnect or the restart, an upload goes on at its last stored piece, and a download starts again | Yes |
| You close the lid in the middle of a reply, in Auto mode | Lunafold has up to 20 seconds to upload the changes and the conversation. The reply stops on your computer and continues on the server | Yes, with a simulated sleep |
| Those 20 seconds are not enough | The server starts from what was uploaded. Files that did not make it are marked as possibly out of date for the handoff. They upload when your computer wakes, as normal versions or as conflict copies | Partly: by killing the upload, not yet with a real sleep |
| You close the lid in Laptop mode | The session pauses, and continues on your computer when your computer wakes | Yes |
| You open the lid while the server is replying | Nothing is interrupted. The session stays on the server until you choose Switch to laptop, in the web app or in your terminal | Yes |
| Claude compacts the conversation, then the session moves | The other machine resumes with the same compacted context | Yes |
| Your computer crashes or loses the network in the middle of a reply, in Auto mode | After 60 seconds the hub gives the session to the server, which continues from what was uploaded. For a session that Lunafold started itself, that is everything except about the last 1 to 2 seconds of work before the failure and what was being sent at that moment, and a computer that only lost the network stops the reply by itself after 45 seconds. For a session that is open in a terminal, the two gaps on terminals under "Known gaps" apply | Yes, for a session that Lunafold started itself. Not for a session that is open in a terminal |
| That computer comes back | The session stays on the server. Conversation that only that computer has is kept aside as a conflict branch, which is a separate copy in your hub. Files that the computer changed after it lost the session become conflict copies | Yes, for a session that Lunafold started itself |
| Lunafold on the server dies in the middle of a reply | The session continues on the server when Lunafold runs there again. Conversation that the server had not uploaded is not part of the session | Yes |
| The server is offline | In Auto mode an awake computer runs the session. With no computer awake, the session pauses until the server reconnects or your computer wakes. Lunafold never starts or stops your server | No |
| Your computer was offline for a while | On reconnect your computer downloads what it missed and uploads what you changed. A file that changed on both sides becomes a conflict copy | Yes, for about 70 seconds offline |
| Many files are deleted at once | A delete of more files than the larger of 50 and 30% of the workspace's files, within 10 minutes, is held back. Nothing is deleted on your other machines until you decide, in the web app or with `lunafold sync confirm` and `lunafold sync reject` ([troubleshooting](https://lunafold-snowy.vercel.app/docs/troubleshooting.md#read-lunafold-status)). A held delete that nobody answers for 7 days is dropped, and the files come back | Yes |
| The workspace folder is missing or suddenly empty, for example on an unplugged disk | Lunafold syncs no deletes and pauses that workspace until the folder is back. Not settled yet: a disk that is plugged in again may be taken for a new folder. Local files that changed elsewhere then become conflict copies, and files that were deleted elsewhere come back | No |
| A second copy of Lunafold, or a machine that woke up late, tries to run the same session | The hub accepts the conversation from one machine only. In the tests the other copy stopped at once. "Known gaps" says when a second Claude goes on for some time: a plain `claude` in a terminal, and two machines on one reply | Yes, for a session that Lunafold started itself |

## What the tests covered

The chaos tests ran with one Mac and one server: the real Lunafold programs, started as local processes on a Mac,
with a stand-in for Claude Code and a simulated lid close. Each test broke one thing at a proven moment. The test
then checked that every write survived and that the chat showed every turn once and in order. The tests found one
gap themselves: a prompt that you send from the web app can show twice in the chat when the machine that ran the
prompt dies at the wrong moment and another machine takes over. No work is lost in that case.

The tests did not cover a second computer or a second server, sessions that are open in a terminal, a real sleep, the
real Claude Code, git commands in a synced folder, a real power cut (the tests kill a process instead), more than about
70 seconds offline, a file history older than 30 days, a slow link or a transfer longer than two minutes. For the beta,
the main cases run again on real machines, with two computers and several servers. [Full report](https://github.com/hazemdawahi/lunafold/blob/main/docs/chaos/REPORT.md).

## Known gaps

The audit found the gaps below by reading the code, and a second reader confirmed each one. No new test has reproduced
them yet, and the last one is still an open question. The plan is to close them before the public beta.

| Gap | What can happen today | Until it is closed |
| --- | --- | --- |
| Git commits on two machines | When two machines commit on the same branch at the same time, one machine's branch pointer replaces the other's. Nothing keeps the replaced one, and no warning is shown. The same holds for `HEAD`, the index and the reflogs | Commit on one machine at a time |
| The delete of a folder | The delete also removes a file that another machine added to the folder a moment before, on every machine, with no conflict copy and no warning. A held mass delete that you confirm also removes files that were written into its folders after it was held. The hub can also refuse the delete of a folder for good, for example of a folder with more than 10,000 entries, or a delete made just after another machine's change arrived. The changes that were sent together with that delete then never upload | Restore such a file by itself from the web app's list of recently deleted files, within 30 days. Restore of the folder does not bring that file back (see "Restore in the web app"). For a refused delete: none yet |
| Restore in the web app | Once your install is older than 30 days, Restore fails for most deleted files: each one whose last change is more than 30 days old. Restore of a deleted folder brings the folder back as it was when it was created: later files are missing, changed files are old, the folder can be empty, and the web app still says "Restored." A file that nobody changed for 30 days and that is overwritten today shows no earlier version | None in the web app. Your hub still keeps those versions for 30 days |
| A plain `claude` in a terminal | After its session moved to another machine, a plain `claude` can go on running commands and changing files beside that machine: for some seconds after your computer wakes, and for as long as your computer cannot reach the hub. Its late changes can upload as normal versions, with no conflict copy | Start Claude with `lunafold claude`: Lunafold interrupts that Claude when its session moves |
| Two machines on one reply | After "switch now", a server that cannot hear the hub goes on with its reply for up to 15 seconds, 23 at worst, beside the machine that took the session over. A server made from a disk copy of a connected server has the same identity, and the two take a running reply from each other every 30 seconds, without end | None yet for the first case. For the second: do not start a server from a disk copy of a connected server |
| The sync status | `lunafold status` can read `idle (0 up, 0 down)` during an upload, during a download, while syncing is paused and while the machine is behind. An upload that the hub refused for good reads `syncing (1 up, 0 down)` with no reason, and the sync engine's messages do not reach the log. The web app shows a machine's warnings, but not whether that machine is behind | Do not take `idle` as proof that everything is synced. Open the file in the web app, which shows what your hub holds |
| A folder that Lunafold cannot read | One such folder in a workspace, for example a database's data folder that belongs to another user, stops every full scan of the workspace and the last upload before a handoff, while the status reads `idle`. On Linux, which every server runs, Lunafold then also stops watching the workspace for changes | Keep such a folder outside the workspace. A line in `.lunafoldignore` that excludes the folder ends the failed scans, but on Linux the watching stays off, and changes then upload only once an hour |
| A large upload on a slow link | All pieces of one round of uploads share two minutes. On a slow link a large file never arrives, and any upload that takes longer reads `error` for most of the time while it works | None yet |
| An update of a server | An update replaces Lunafold's container on the server, and the workspace folders are inside it. Files that the server had not uploaded yet are lost for good | None yet |
| Cloudflare's free daily limits | A machine with a full disk, or with a folder it may not write to, asks the hub for the same data again and again, and can use up the day's limit. Sync then stops on every machine until 00:00 UTC, and a handoff in that time can hang or continue without the latest conversation | Keep free disk space on every machine. The Workers Paid plan has no daily limits |
| Two computers | Two computers that are connected at the same time write Claude's setup over each other about once a second, without end, and can use up the free plan's daily limit in about five hours | Connect one computer. The early version has no command that adds a second one |
| Edits by hand after a session was cut off | When a computer is cut off from the hub for more than 45 seconds during a session that Lunafold runs there, the files that you change by hand before it reconnects become conflict copies, new files exist only under conflict names, and files that you deleted come back | After the reconnect, keep the versions you want and delete again what came back |
| A network that refuses the connection | One refusal from a gateway between a machine and Cloudflare, for example in a company network that inspects connections, stops that machine's sync until its background service starts again | On your computer, log out and in again: that restarts the service |
| Not settled yet: the conversation of a session in a terminal | After its first sleep, a session that is open in a terminal may upload its conversation only when it next gives the session up, not while it runs. If that upload fails, for example because the battery died, the server continues from the conversation as it was at the first sleep. The audit read this in the code, and the test that settles it is not run yet | None yet |

## Conflict copies

A conflict copy sits in the same folder as the original and has a name like
`report (conflict from MacBook 2026-12-16 143005).xlsx`. The name holds the machine that made the change and the
time in UTC. The web app lists the conflict copies of a workspace. To resolve a conflict, keep the version you
want: delete the copy, or move the copy over the original. Three kinds of data follow other rules:

- **Inside `.git`** there are no conflict copies: the machine that last ran a session in that repository wins. The
  other machine's branch position is saved under `refs/lunafold/conflicts/` only when its own upload was refused. In
  the other order nothing keeps it yet, which is the first known gap.
- **The conversation** is never merged from two machines. A copy that diverged on another machine is kept aside in
  your hub as a conflict branch, and you get a warning.
- **Your Claude Code setup** goes one way, and your computer's version always wins. What Claude changes in its own
  setup files on a server stays on that server, is replaced when your computer's copy changes, and has no history.

## File history and restore

- **What is kept.** Every change to a workspace file is a new version in your hub, and a delete is recorded too. An
  earlier version is kept for 30 days after it was replaced or deleted, at most the newest 500 versions of one file.
  You can set 1 to 365 days in the web app's settings. Lowering the number deletes the older history within the
  hour, and the web app does not ask first. The current version of a file is always kept.
- **How to restore.** In the web app, open the file's history and choose Restore, or open the list of recently
  deleted files. Restore does not reach every kept version yet ("Known gaps"), and no `lunafold` command restores.
- **A restore is a new version.** The version that you replace stays in the history, so you can undo a restore.
- **What restore covers.** Workspace files, which includes the `CLAUDE.md` files in the workspace. The web app
  cannot restore the conversation, Claude's memory or Claude's plans.

## Next

- [Modes](https://lunafold-snowy.vercel.app/docs/modes.md): where a session runs, and how you switch a session back.
- [Troubleshooting](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to do when a session pauses or the sync stops.
