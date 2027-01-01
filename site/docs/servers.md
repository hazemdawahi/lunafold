# Connect a server

A Linux server gets your folder and runs your commands, also while your laptop is closed.

## You need

- A Linux server, x86 or ARM, that you reach over SSH. You connect as root, or as a user who can use `sudo`.
- Docker on it. If it's missing, the command below says what to do. **A rented GPU that is itself a container, often called a
  pod, doesn't work.** Rent a whole machine (a VM).
- Enough room: your folder may take at most 40% of the disk space that's free there. If it doesn't fit, the server takes
  nothing and says so.

## Connect it

1. On one of your computers, run the command with your server's address:

   ```sh
   npx lunafold add user@server
   ```

   Another port or key? Put it into `~/.ssh/config`, and use the name from there.

2. Read what the server gets: **every project in your folder**, except your [private ones](https://lunafold-snowy.vercel.app/docs/what-syncs.md#keep-a-project-private).
   Lunafold says how big your folder is, and how much room the server has. Go on only if you trust this server with all of
   it. Confirm with your fingerprint, your PIN or your Lunafold password.
3. Wait until it says that the server is connected. The files keep coming after that.

Then try a command, from a project's folder. Use the name that `lunafold machines` shows, such as gpu-box:

```sh
lunafold run gpu-box -- ls
```

## What your commands can do there

They run in Lunafold's own container, as a user without admin rights. Python, Node.js, Git and a C compiler are there.

- **Packages:** install them for your project, as in `lunafold run gpu-box -- npm ci`. They stay there for the next command.
- **Python packages** need an environment of your project, since `pip install` alone is refused there. Run this once. When it
  has ended, `python` uses them:

  ```sh
  lunafold run gpu-box -- "uv venv && uv pip install -r requirements.txt"
  ```

- **A graphics card** works if Docker on that server can use it already. Lunafold installs no driver.
- **What Git ignores,** such as a checkpoint, stays only on that server until you [name it as a result](https://lunafold-snowy.vercel.app/docs/jobs.md#get-the-results).
- **Not possible:** `apt install`, Docker, system services, and programs or files of the server outside the container.

## Know this first

- Whoever is root on that server, or can use Docker there, can read everything that Lunafold puts on it.
- The values of your [`.env` files](https://lunafold-snowy.vercel.app/docs/env-files.md) don't come along. The server gets them only after a yes of their own.
- The server opens no port for Lunafold. For a new version of Lunafold there, run the same `add` command again.
- Lunafold never starts, stops, resizes or deletes a server. You do that at your provider, who also sends the bill.

## Next

- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): start one, close the laptop, and get the results.
- [Remove a machine](https://lunafold-snowy.vercel.app/docs/remove-a-machine.md): when you give the server back.
