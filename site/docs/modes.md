# Choose where sessions run

> **Status.** Works today in the early version. The beta adds a choice among several servers.

A mode decides which machine runs your sessions: Auto, Laptop or Cloud. One mode applies to all your sessions, and
it never changes by itself. A session is one conversation with Claude.

## The three modes

| Mode | Where sessions run | When your computer sleeps |
| --- | --- | --- |
| Auto (default) | On your computer while it is awake, on your server while it sleeps | A running session moves to your server, and stays there until you switch it back |
| Laptop | Always on your computer | Sessions pause until your computer wakes |
| Cloud | Always on your server, even while your computer is awake | Nothing moves |

In these names, "Laptop" means your computer and "Cloud" means your server. A server is a Linux machine with Docker
that you connected.

## Change the mode

```sh
# print the mode
lunafold mode
# Auto: your computer while awake
lunafold mode auto
# Laptop: always your computer
lunafold mode laptop
# Cloud: always your server
lunafold mode cloud
```

In the web app, you change it on the **Status** tab, under "Where sessions run". What a change does to running
sessions:

- **To Laptop:** sessions that run on your server move to your computer now. A running reply stops, and continues
  after the move.
- **To Cloud:** sessions that run on your computer move to your server now. A running reply stops, and continues
  after the move.
- **To Laptop while your computer sleeps:** a running reply stops on your server, and continues when your computer
  wakes.
- **To Auto:** a running reply finishes where it is.

In Cloud mode, a prompt that you type into Claude Code in a terminal on your computer is blocked with a message.

## When a session pauses by itself

Two limits pause a session without a change of mode. Change both in the web app, under **More**, then
**Settings**.

- **API spending on a server.** By default, sessions on a server pause once Claude's API spending there reaches $25
  in a day. The day ends at 00:00 UTC, and only spending billed to an API key counts. The setting is **API spend**.
  [What it costs](https://lunafold-snowy.vercel.app/docs/hosting.md) says what happens at the limit.
- **A question nobody answers.** When nobody answers Claude's question or permission request for 1 hour, it is
  cancelled. The session then waits: send a prompt, or choose **Retry**. The setting is **Wait for an answer**.

## In the beta

- You keep several servers connected, and choose one for each session or as the default.
- You pause, stop and start each server. [Manage your servers (beta)](https://lunafold-snowy.vercel.app/docs/manage-servers.md) has the details.

## Next

- [Close the lid and come back](https://lunafold-snowy.vercel.app/docs/handoff.md): what Auto mode does when you close the lid.
- [What it costs](https://lunafold-snowy.vercel.app/docs/hosting.md): the daily limit on API spending.
