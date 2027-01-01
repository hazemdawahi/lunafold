# Connect a server

A Linux server gets your folder and runs your commands, even while your laptop is closed.

## You need

- A Linux server, x86 or ARM, that you reach over SSH. You connect as root, or as a user who can use `sudo`.
- Docker on it. If it's missing, the command below tells you what to do. **A rented GPU that is itself a container, often called a
  pod, doesn't work.** Rent a whole machine (a VM).
- Enough disk space: your folder can use at most 40% of what's free there. If it doesn't fit, nothing syncs to the server, and
  Lunafold tells you.

## Connect it

1. On one of your computers, run the command with your server's address:

   ```sh
   npx lunafold add user@server
   ```

   For another port or key, add the server to `~/.ssh/config`, and use its name from there.

2. Read what the server gets: **every project in your folder**, except your [private ones](https://lunafold-snowy.vercel.app/docs/what-syncs.md#keep-a-project-private).
   Lunafold shows how big your folder is, and how much space the server has. Continue only if you trust this server with all of it.
   Confirm with your fingerprint, your PIN or your Lunafold password.
3. Wait until it says that the server is connected. Your files keep syncing after that.

Then try a command from a project's folder. Use the name that `lunafold machines` shows, such as gpu-box:

```sh
lunafold run gpu-box -- ls
```

## What your commands can do there

They run in Lunafold's own container, as a user without admin rights. Python, Node.js, Git and a C compiler are there.

- **Packages:** install them once for your project, as in `lunafold run gpu-box -- npm ci`. They stay there for the next command.
- **Python packages** need a virtual environment in your project, since plain `pip install` is refused there. Run this once. When
  it's done, `python` uses them:

  ```sh
  lunafold run gpu-box -- "uv venv && uv pip install -r requirements.txt"
  ```

- **A graphics card** works if Docker on that server can already use it. Lunafold doesn't install drivers.
- **What Git ignores,** such as a checkpoint, stays only on that server until you [name it as a result](https://lunafold-snowy.vercel.app/docs/jobs.md#get-the-results).
- **Not possible:** `apt install`, Docker, system services, and programs or files of the server outside the container.

## Know this first

- Whoever is root on that server, or can use Docker there, can read everything that Lunafold puts on it.
- The values of your [`.env` files](https://lunafold-snowy.vercel.app/docs/env-files.md) don't sync to a server until you approve that separately.
- The server opens no port for Lunafold. For a new version of Lunafold there, run the same `add` command again.
- Lunafold never starts, stops, resizes or deletes a server. You do that at your provider, who also bills you for it.

## Next

- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): start one, close your laptop, and get the results back.
- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): when you no longer need the server.
