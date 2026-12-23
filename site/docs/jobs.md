# Jobs keep running

Tests, renders, builds and AI training go on without the agent that started them, and the result waits for you. A job
belongs to your workspace, not to the agent.

![A session with Codex. It needs 40 GB, so it runs on gpu-box and not on the PC. Its job python train.py has run for 2 h 07 min.](https://lunafold-snowy.vercel.app/docs/img/jobs.webp "A training on gpu-box. Your laptop can be closed.")

## Start one and leave

1. Start a session on the machine that should do the work, or [move one there](https://lunafold-snowy.vercel.app/docs/sessions.md#change-the-machine). Pick one
   that stays on, such as a server or a desktop.
2. Ask in plain words: "Run all the tests", "Render the video" or "Train on the full dataset".
3. Do something else. Start another session, [switch the agent](https://lunafold-snowy.vercel.app/docs/agents.md), close the laptop or go to sleep.

[Your phone rings](https://lunafold-snowy.vercel.app/docs/setup.md#let-your-phone-ring) when a job of more than 5 minutes ends.

## Read the result later

- **Ask any agent** in that session: "What failed?" It reads what the job printed, so nothing has to run twice.
- **Open the files.** A video or a report that the job wrote is in your project, and syncs like every other file.
- **Look at the job.** The web app shows each machine's jobs, also while they run.

## What ends a job

It ends when it's done, when you stop it, or when its machine turns off. It goes on when:

- the agent finishes its reply, or reaches its usage limit
- you switch the agent, or close the session
- you move the session to another machine: the job stays where it runs
- you close your laptop, and the job runs on another machine.

## When a machine restarts

Lunafold asks the agent to go on with the work, so you don't have to. Tests and builds start again. A training continues
from its last checkpoint. Where running twice could do harm, such as in a database, the agent looks first at what's done.

## Details

- A job on your laptop stands still while the laptop sleeps.
- Before you stop a server that still runs a job, Lunafold asks you.
- What a job printed is deleted after some days. To keep it, ask for a file in your project.

## Next

- [Examples](https://lunafold-snowy.vercel.app/docs/examples.md): tests, a render, AI training and an iPhone app, step by step.
- [Add your machines](https://lunafold-snowy.vercel.app/docs/machines.md): a server that stays on while your laptop sleeps.
