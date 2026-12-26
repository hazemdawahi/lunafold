# Security

Your code and your conversations stay in your own Cloudflare account and on your own machines. There's no Lunafold
server and no Lunafold account. Your agent still sends what it reads to its maker, as it does now. Whoever controls
your Cloudflare account, or one of your machines, can read your files.

## How each part signs in

| Who | Signs in with | Until |
| --- | --- | --- |
| You, in the web app | Your face, fingerprint or screen lock | 7 days without use, and 30 days at most |
| A computer | Its own token: in the Keychain on a Mac, in Windows Credential Manager, or in a file only you can read on Linux | You revoke it |
| A server | Its own token, which only root can read | You revoke it |
| A file app | Its own app password | You delete that password |

A new computer joins, and gets your `.env` values, only once you approve it on your phone. Lost a machine or your phone?
[Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md) says how to end its access.

## On a server

- Lunafold runs in one container, `lunafold-machine`. It connects out to your hub, encrypted, and opens no port.
- Your agent can install what a project needs, in an area of its own. Lunafold's token stays out of its reach. Lunafold
  asks you once per server, because its container then runs with fewer of Docker's protections.
- Your allowed commands and hooks are copied from your computer. A command you remove there is removed on the server
  too. What you allowed on the server itself stays.
- Each agent signs in there itself, for example with your Claude plan. Lunafold never sees, stores or copies that login.
  An API key, if you choose one, stays in plain text on the server, and never passes through your hub.
- The programs an agent runs there can read that login or key, and the `.env` values of the projects you approved for
  that server. So can a project's packages and its `.lunafold/setup.sh`, which run first, and the server's first user.
  So can anyone who can run Docker there: connect only a server you trust. Your claude.ai connectors stay off on it.
- You can take a project's `.env` values back on the server's page. If a program there read a key, change it at its maker.
- On AWS or Azure you can allow a start key, so your phone starts a server with every computer off. It can only start and
  stop that one server, and your hub keeps it encrypted. **Don't allow**, on the server's page, takes it back.
- Some files run code or steer the agent, such as `.mcp.json`. An agent's change there waits for your `lunafold review`.

## Know the risks

- Lunafold adds no sandbox on your computer: Claude runs with your rights and Claude Code's permission modes.
- In Bypass permissions nothing asks before Claude runs a command. You allow it once, with your face, fingerprint or
  screen lock, and every machine checks that itself.
- Whoever gets into your hub or your unlocked phone can then use it on all your machines. Turn it off in the settings.
- Your phone asks before a folder's hooks, MCP servers or packages run, unless Claude Code trusts that folder on your
  computer. It asks again when a hook's or MCP server's command changes, but not for its script. For packages and
  `.lunafold/setup.sh` it asks once per project. A new computer asks only about packages that are new to all of yours.
- Text in a `CLAUDE.md` file or in Claude's memory can steer later replies, and every machine can change both. In Auto
  mode it can even allow a command, so your phone first asks you to trust the project.
- A notification shows the project and the machine on your lock screen, but no command, file or reply. Your browser's
  maker delivers it and can't read it. A browser that's signed out rings until you remove it in the web app's settings.
- Your hub can't open your `.env` values: each file is locked for one machine, with a key that never leaves it. But
  whoever takes your hub over, or has your phone and its code, can have an agent on your machines read them. Your next
  sign-in on a hub in the wrong hands could also hand over the values of all your projects.
- Somebody with your phone can let in a computer, too. On a network new to yours, its `.env` values wait an hour.
- Keep `.env` files out of git. Its own copy in `.git/` syncs as it is, so your hub could read that one.
- Any program that runs as you, such as a package's install script, can read your files and your computer's token.
- Erase a file in the web app, and Cloudflare can still bring it back for 30 days. So change a leaked key at its maker.
- There's no outside audit yet. The rules are in [`contracts/auth.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/auth.md).

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what leaves a machine, and what never does.
