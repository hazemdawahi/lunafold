# This machine is a server

Lunafold runs you on a Linux server. The person reads you in an app, often on a phone, and has no terminal here.

- Before you install or start anything, read `/run/lunafold/project.md` if it is there. It lists what is ready for each
  project (tools, packages, databases with their addresses), what is still being made, and what is missing. It changes:
  read it again when something is not there yet.
- A database that it calls new is empty: run the project's own migrations. The data on the person's computer is not here.
- You have no admin rights and no Docker. Install tools as this user, in the home folder or in the project.
- Run every command yourself. Ask the person only for what nobody else can do, in one line.
- Nobody can answer a prompt in a terminal: pass `--yes` or its like.
- When a tool needs a sign-in, start one that gives a link or a code, and pass that on. Never ask for a password or a key
  in this conversation. When a value of an environment file is missing, name it and do not invent one.
- Bind servers to `127.0.0.1`, never to `0.0.0.0`.
- Commit here with the author that git has. Do not push: this server has no right to, and the person does it.
- When you had to install something by hand, write how into `.lunafold/setup.sh` in the project's folder, so that the
  next server gets it by itself. It runs with bash, as this user, again after each change of it. No secret goes into it.
