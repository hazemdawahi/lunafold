# Projects and parallel sessions (beta)

> **Status.** Planned for the beta, early 2027. Today: one linked folder, and every session works in it.

Link one folder, such as `~/dev`, and Lunafold finds every project in it by itself. Several sessions can work on
one project at once, each in its own copy.

## One folder, many projects

You set up each computer once. You link the folder that holds your projects, such as `~/dev`, or a single
repository. That folder is your workspace. It stays in sync on your machines, with your `CLAUDE.md` files and
Claude's context.

Lunafold finds the projects in it by itself: every git repository, and every folder where you started a session.
Nothing is set up per project. You can link more folders later:

```sh
# beta: link one more folder
lunafold link
```

## Start a session

A session is one conversation with Claude. It works on the folder that you start it in, as Claude Code does.

- **In a terminal:** start Claude in the project's folder.
- **On your phone:** **New session** asks which project. A project's page has **New session here**.
- **Outside every linked folder:** a new session offers to link its folder.
- **At the top of the linked folder:** a new session asks which project you mean.

The web app shows each linked folder, then its projects, then their sessions, each with the machine it runs on.

## Several sessions on one project

Several sessions can work on one project at the same time, even on different machines.

1. Start each session as usual. The first one works in the project's folder itself.
2. Lunafold gives every other session its own copy of the project, on its own git branch. So no session changes the
   files that another session works on.
3. When a session is done, Lunafold brings its copy up to date with the project, and runs the project's checks.
4. Lunafold shows you the changes and the results of the checks. It merges them into the project after your OK.

## What a server gets

Your computers keep the whole folder. A server gets only the projects that you use there, with the `CLAUDE.md`
files above them. A server is a Linux machine with Docker that you connected.

The first time a project runs on a server, Claude makes it ready. It installs what the project needs, starts its
database, and puts in the secrets that you approved for that server. It writes the steps into the project, so the
next server is ready with one tap.

## Today

- Setup links one folder, and you cannot link another folder later.
- Every session works in that folder. To start another one, run `lunafold claude` in a second terminal, or choose
  **New session** in the web app.
- Nothing keeps sessions apart: they change the same files. When two machines change the same file, Lunafold keeps
  both versions. The second one becomes a conflict copy beside the first.
- Commit on one machine at a time. When two machines commit on one branch at once, one commit can drop off the
  branch with no warning.
- Your server gets the whole folder, with its `CLAUDE.md` files and Claude's context.
- A session pauses on your server when the folder is larger than 40% of the server's free disk space. Free some
  space there, then choose **Retry** in the web app.

## Next

- [Manage your servers (beta)](https://lunafold-snowy.vercel.app/docs/manage-servers.md): choose, pause, stop and start your servers.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what each machine gets, and what happens to secrets.
