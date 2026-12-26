# Add your machines

Add a computer or a server with one command, then pick it for any session.

| Every machine | One command |
| --- | --- |
| Set up this computer | `npx lunafold init` |
| Add another computer | `npx lunafold join my-workspace` |
| Connect any server | `npx lunafold add user@server` |

![The page Machines. MacBook Air builds the demo page, My PC with an RTX 4090 prepares the test data, and gpu-box with an H100 trains the search model.](https://lunafold-snowy.vercel.app/docs/img/machines.webp "Three machines at work: a laptop, a desktop and a rented server.")

## Another computer

1. On the new computer, with Node.js 22.19 or later, run the second command. Put your workspace's name for
   `my-workspace`: your phone and your first computer show the whole line, ready to copy.
2. Sign in to Cloudflare. To skip this step, tap **Use this line** on your phone, and run the line that it shows.
3. On your phone, type the number that the computer shows, and confirm with your face, fingerprint or screen lock.

Then it gets everything, also when your old one is off: `lunafold back` counts it, and names what waits for you. [Your
projects get ready](https://lunafold-snowy.vercel.app/docs/environments.md) by themselves, the last one first. An agent uses the graphics card that is there.

## A server

Any Linux server works, at any provider or at home, on x86 or ARM. On your computer, run `npx lunafold add user@server`.
It goes over SSH, with your key or a password. It also adds a Mac that you reach over SSH, such as a rented one.

No SSH? Paste the line that your phone shows into the server's console, or use it as the startup script of a new one.
Your phone then asks you to compare one word, so that only your server gets in.

- **Your agent there** signs in itself. Claude uses your Claude plan: once the server is ready, its own sign-in opens in
  your terminal. Open its link, sign in, and paste the code. Prefer an API key? Add `--key` to the command. After a
  startup script, or when your phone says that the sign-in ends, run `lunafold agent login claude --on user@server`.
- **Docker:** on Ubuntu and Debian, Lunafold installs it after one yes. Elsewhere it shows you how, and goes on once
  Docker runs. Connect as root, or as a user who can use `sudo`.
- **A GPU?** Use the server right away: its card gets ready meanwhile, in about five minutes, driver included. Its page
  then says "RTX 4090, ready", or why not. A server in use never restarts by itself: tap **Restart now** when it suits
  you. This works on Ubuntu 22.04, 24.04 and 26.04, with NVIDIA cards from the RTX 20 series on. A card that already
  works is used as it is, AMD too. Elsewhere, install NVIDIA's driver and Container Toolkit first. RunPod pods don't work.
- **Size:** 2 CPUs and 4 GB of memory for most projects, 8 CPUs and 16 GB for big builds.

## Stop and start a server

- **Stop** it in the app or with `lunafold stop gpu-box`. A running reply ends first, everything syncs, and sessions wait.
- **Start** it the same way. A computer that's on does it with your provider's tool, such as `aws`: stay signed in there.
  At AWS, Google Cloud and Azure, Stop needs that computer too.
- **Where?** At AWS, Google Cloud, Azure, Hetzner, DigitalOcean, and at home with a network cable and a Mac to wake it.
- **Every computer off?** On AWS or Azure, your phone can start and stop it with a key that can do nothing else.
- **Stop when idle** is off by default. It stops a server where nothing has run for a time you choose.
- **The bill:** AWS, Google Cloud and Azure then bill only its disks and any fixed address. Hetzner and DigitalOcean
  bill until you delete it.

## Open an app that runs on a server

Run `lunafold ports open 3000`, and the app opens at `localhost:3000` on your computer. The internet can't reach it.

## Next

- [Sessions](https://lunafold-snowy.vercel.app/docs/sessions.md): pick the machine for each session.
- [Jobs keep running](https://lunafold-snowy.vercel.app/docs/jobs.md): what a machine that stays on is good for.
