# Reliability and known gaps

> **Status.** Works today in the early version, tested with one Mac and one server. The beta closes the known gaps.

When two machines change the same file, Lunafold keeps both versions, and earlier versions stay in your hub for
30 days. Your hub is the part of Lunafold in your own Cloudflare account. Your `CLAUDE.md` files, memory, plans and
tasks follow the same conflict rules as your files. The conversation has rules of its own.

## What you can count on

Tests show these today, on one Mac with a test server, a stand-in for Claude Code and a simulated lid close:

- **No half-written files.** A cut upload or download never leaves half a file, in your hub or on disk. A cut upload
  goes on where it stopped.
- **No silent overwrite.** When two machines change the same file, the first change keeps the name. The other
  becomes a conflict copy beside it. If one machine edits a file while another deletes or renames it, the edit wins.
- **A network drop is only a delay.** The session stays where it is, and the chat arrives once and in order. Back
  online, a computer downloads what it missed and uploads what you changed.
- **Closing the lid in the middle of a reply.** In Auto mode, Lunafold has up to 20 seconds to upload your changes
  and the conversation. The reply then continues on your server, and late files upload when your computer wakes.
- **A crash.** In Auto mode, when your computer crashes or loses the network in the middle of a reply, your server
  takes over after about a minute. You lose about the last 1 to 2 seconds of work.
- **When that computer comes back,** the session stays on the server. The computer's own copy of the conversation is
  saved aside in your hub, with a warning, and its later file changes become conflict copies.
- **If Lunafold stops on your server,** the session continues when Lunafold runs there again. Conversation that the
  server had not uploaded is lost.
- **After a compaction,** the other machine resumes the same compacted conversation.
- **A mass delete waits for you.** When more than 50 files, and more than 30% of a workspace's files, are deleted
  within 10 minutes, Lunafold holds the delete. Decide in the web app, or with the commands that `lunafold status`
  prints. Unanswered for 7 days, the delete is dropped, and the files come back.

The crash case is tested for sessions that Lunafold runs itself, such as one started from the web app. For a session
open in a terminal, one case is tested: a power loss after a sleep. Two rules are in the code but not tested yet:

- When your server is offline, an awake computer runs the session in Auto mode. Otherwise the session pauses.
- When the workspace folder is missing or empty, Lunafold syncs no deletes and pauses. A disk plugged in again may
  be taken for a new folder: files changed elsewhere then become conflict copies, and files deleted elsewhere come
  back.

## Rules to follow today

Each rule works around a known gap: keep it until that gap is closed.

1. **Commit on one machine at a time.** When two machines commit on the same branch at once, one branch pointer
   replaces the other, with no warning.
2. **Start Claude with `lunafold claude`.** A plain `claude`, one you start with `claude` instead, can go on after its
   session moved. For some seconds after your computer wakes, and while it cannot reach your hub, it can run
   commands and change files. Those late changes upload as normal versions, with no conflict copy.
3. **Check a file in the web app before you rely on it.** `lunafold status` can read `idle (0 up, 0 down)` while
   files still move or syncing is paused. The web app shows what your hub holds.
4. **Delete a folder in the web app or a file app only while no other machine adds or changes files in it.** Such
   a delete also removes a file that another machine added or changed a moment before, everywhere. Restore that file
   from Recently deleted, in the web app. If such a delete is held and you confirm it, it also removes files written
   into its folders while it waited. A folder delete on a machine keeps those files, and warns you.
5. **Keep folders that Lunafold cannot read out of the workspace,** such as a database's folder that another user
   owns. Such a folder makes Lunafold's scans fail, and the last upload before a handoff too, while the status reads
   `idle`. On a server, it also stops watching for changes. A `.lunafoldignore` line for the folder ends the failed
   scans, but changes on that server then upload only once an hour.
6. **After a long network cut, check your files.** When a computer is cut off for more than 45 seconds during a
   session, your hand edits become conflict copies, and files you deleted come back. Keep the versions you want.
7. **Make each server with its own install.** A server cloned from a snapshot of a connected server has the same
   identity. The two then take a running reply from each other without end.
8. **Restart the background service after a refused connection.** In a company network that inspects connections,
   one refusal stops that machine's sync. Run `lunafold daemon stop`, then `lunafold daemon start`. Running sessions
   move when the service stops, as when you close the lid.

These gaps have no workaround yet:

- Updating Lunafold on your server replaces its container, and files that it had not uploaded are lost.
- After "switch now", a server that cannot reach your hub can go on with its reply for some seconds.
- A terminal that takes over a session right after another machine ran it uploads the conversation only when it
  gives the session up. If that upload fails, for example because the battery died, the next machine continues
  without the terminal's turns.

## Conflict copies, git and the conversation

- **A conflict copy** sits beside the original, with the machine and the time in UTC in its name:
  `report (conflict from MacBook 2026-12-16 143005).xlsx`. The web app lists them under Conflict copies. To resolve
  one, keep the version you want: delete the copy, or move it over the original.
- **Inside `.git`** there are no conflict copies: the machine that last ran a session in that repository wins.
- **The conversation** is never merged. A copy that changed on two machines is saved aside in your hub, and you get
  a warning.
- **Your Claude Code setup** goes one way, and your computer's copy wins. What Claude changes in its own setup on a
  server stays there, without history, until your computer's copy changes. Permission rules are the exception: see
  [Security](https://lunafold-snowy.vercel.app/docs/security.md).

## File history and restore

Every change is a version in your hub, and so is a delete. Earlier versions stay 30 days, up to the newest 500
versions of a file. To restore one, open the file's History in the web app, or Recently deleted for a deleted file
or folder. A restore is a new version, so you can undo it. Restore covers workspace files, `CLAUDE.md` files
included, but not the conversation, Claude's memory or Claude's plans.

## In the beta

- **The known gaps close.** The plan closes them before the beta.
- **Parallel sessions** each work in their own copy: [Projects and parallel sessions (beta)](https://lunafold-snowy.vercel.app/docs/projects.md).
- **Your Claude Code setup** from any of your computers reaches your other computers, merged.

## Details

- **One more gap:** a prompt sent from the web app can show twice when its machine dies. No work is lost.
- **Not tested yet:** two computers or servers, a real sleep, the real Claude Code, git commands, and terminal
  sessions apart from one case (a sleep, then a power loss). Nor hours offline (only about 70 seconds), history
  older than 30 days, a link slower than 300 kB/s per connection, or a real power cut.
- **After a real power cut,** a machine may still roll back or delete a file it had just downloaded. That change
  then reaches your other machines. Lunafold forces each folder it changed to disk before it saves its records, but
  no test shows yet what a real disk keeps. On a Mac, forcing to disk does not empty the drive's own cache.
- The full report is [docs/chaos/REPORT.md](https://github.com/hazemdawahi/lunafold/blob/main/docs/chaos/REPORT.md).

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to do when a session pauses or sync stops.
- [Close the lid and come back](https://lunafold-snowy.vercel.app/docs/handoff.md): what a handoff does, step by step.
