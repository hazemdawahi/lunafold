# Real machines

Some things only a real machine can show: a laptop that sleeps, a phone that loses its connection, a limit at
Cloudflare. These eight runs test them. Each one is a promise, one command and a clear answer. For a command that runs on
another machine, start with [run 8](#8-one-hour-with-a-running-command). What our tests only play, and what a real machine
has shown, stands in [one table](#played-or-shown).

**Use only things made for the test:** a Cloudflare account, a folder and a server that hold nothing you need. Never
use the ones you work with.

## How every run works

You need a Mac, Linux or Windows computer with [Node.js](https://nodejs.org) 22.19 or later. Get the code once:

```sh
git clone https://github.com/hazemdawahi/lunafold.git && cd lunafold
```

1. Run the command without `--yes`. It tells you what it will do, and does nothing.
2. Run it again with `--yes`.
3. Read the last line:
   - `HOLDS`: the promise is kept.
   - `BROKEN`: the promise is not kept, and why.
   - `STOPPED`: the run could not start or go on, and why. That says nothing about the promise.

The numbers are then in a new file in `e2e/.state/results/`. It holds no account, address or key, so you can show it
to others. Its first lines are what [the table at the end](#results) asks for.

Runs 2 to 8 need Lunafold on the machines, [set up](../guide/early-version.md) with a folder made for the test. Without
`--yes`, runs 2 to 6 and 8 show which linked folder and which hub they would use. If you work in that folder, stop there. If
it is empty, a script leaves one small file in it: an empty one looks to Lunafold like an unplugged disk. Don't use the
hub of run 1 for them: that one is removed at the end.

## 1. The hub on Cloudflare's free plan

**Promise.** The hub holds 100,000 files and an hour of four busy sessions on Cloudflare's free plan. When a free day
is used up, everything waits, and goes on by itself the next day.

**You need**

- A Mac or a Linux computer with [Go](https://go.dev/dl/) 1.27.5.
- An empty Cloudflare account. No card is needed.
  - Do you have a Cloudflare sign-in that is older than a week? Open **Accounts** in the dashboard, choose
    **Create Account**, and name it `lunafold test`
    ([Cloudflare's guide](https://developers.cloudflare.com/fundamentals/account/create-account/)).
  - If not, [sign up](https://dash.cloudflare.com/sign-up) and confirm your email address. That account is named after
    your address, such as `you@example.com's Account`.

**Run it**, with the name of your test account:

```sh
node e2e/real/hub.ts --account "lunafold test" --yes
```

After a minute or two your browser opens. Sign in to Cloudflare and choose **Allow**. If the page lets you pick
accounts, pick only the test account. The page lists many rights: it is the usual sign-in of Cloudflare's own program,
wrangler. Nothing else is asked, and the clean up ends this sign-in. Does the test account have its own email address?
Then sign out of Cloudflare in your browser before you start.

Before it makes anything, the run checks that the account has this name, is on the free plan, and is empty. If not, it
stops and signs out. Then it makes one Worker there, named `lunafold-test-` and six letters or digits. With the same
name it makes a bucket if R2 is on, and the account's `workers.dev` name if there is none. It touches nothing else. The
sessions are pretended: no real agent runs.

**Time.** About 1 hour and 30 minutes. Keep the computer open and plugged in. Did it stop in the middle? Run the same
command again, and it goes on where it was.

A good time to start is 3 hours before midnight UTC. In winter that is 1 pm in California and 10 pm in Berlin. The
second command, below, waits for midnight UTC, because the free day ends then.

**It holds when** the last line says `HOLDS`. Then all entries are in the hub, and its daily copy and its daily cleanup
ended. The sessions ran each message once and lost no file. Now look into the file with the numbers:

- The hub's own count and Cloudflare's count should be close.
- "How long one free day is enough" says how many such hours fit into one day.

**Then use the free day up.** Start this on the same day:

```sh
node e2e/real/hub.ts past-limit --yes
```

It sends requests until Cloudflare refuses them, writes one more file on a test laptop, and waits until midnight UTC.
Nothing is charged: past its limits the free plan
[only refuses](https://developers.cloudflare.com/durable-objects/platform/pricing/). It holds when the laptop says
within 5 minutes that a file waits, and that file arrives by itself after midnight UTC.

**Clean up** before you delete the code, because the run keeps its notes there. This lists what the run made, asks once,
and removes all of it:

```sh
node e2e/real/hub.ts remove
```

Then the Worker with everything it stored, the bucket, the sign-in and the test's folder are gone. Your account stays,
as empty as before. The files with the numbers stay too.

**Try it first,** with small numbers, on your computer alone. It needs no account, takes about 6 minutes, and tells you
at the end how to remove it:

```sh
node e2e/real/hub.ts --local --files 2000 --hours 0.05 --yes
```

## 2. A Mac that sleeps

**Promise.** A closed lid loses nothing, and no session runs twice.

**You need**

- A MacBook with Lunafold and a folder for the test. Unplug other screens: with one, a closed MacBook stays awake.
- A server with Lunafold on it and the same folder. No graphics card is needed.

**Run it,** with the name that `lunafold machines` shows for your server. The Mac sleeps and wakes by itself, 20 times for
2 minutes and 5 times for 30:

```sh
node e2e/real/sleep.ts --server gpu-box --auto --yes
```

It asks for your Mac's password, because only an administrator can set the Mac's alarm. What the server holds it asks with
`lunafold run`, twice in each round or more often.

One night is about a session that Lunafold runs itself, which it does only for tests: with `LUNAFOLD_SESSIONS=on` at the
hub, on your machines and for this script. Without it the script says so and ends. Start a long reply in the test
folder, close the lid, and open it in the morning:

```sh
LUNAFOLD_SESSIONS=on node e2e/real/sleep.ts --server gpu-box --night --yes
```

**Time.** 3 hours and 35 minutes, and with those sessions one night.

**It holds when** each says `HOLDS`: after each wake, the Mac and the server soon had the same, newest files. After the
night, also look at the reply in the web app. It went on or ended once, and no part of it is there twice.

**Clean up.** Type yes at the end. If a run was broken, look at the folder `lunafold-sleep-test` first, then delete it.
The list of `lunafold jobs` keeps the small commands for 7 days. Then delete the server at your provider, if you rented it
for this.

## 3. A Linux laptop that sleeps

**Promise.** The same as on a Mac. Linux gives a program less time before it sleeps:
[5 seconds](https://www.freedesktop.org/software/systemd/man/latest/logind.conf.html).

**You need** a laptop with systemd and `rtcwake`, which most distributions have, and a server as in run 2.

**Run it** with the same commands as in run 2. The first one asks for your password through `sudo`.

**The time, the answer and the clean up** are the same as in run 2.

## 4. A Windows PC that sleeps

**Promise.** The same as on a Mac.

**You need** a laptop with Windows 11, and a server as in run 2.

**Run it** in PowerShell. You close and open the lid yourself, 5 times for 2 minutes and once for 30. Press Enter after
each time.

```powershell
node e2e/real/sleep.ts --server gpu-box --yes
```

For the night of run 2, set `$env:LUNAFOLD_SESSIONS = "on"` first and add `--night`.

**Time.** About 45 minutes beside the laptop, and with `--night` one night.

**The answer and the clean up** are the same as in run 2. This command also works on a Mac and on Linux, if you want to
close the lid with your own hands.

## 5. A training on a server with a GPU

**Promise.** A training that you started with `lunafold run` goes on, whatever happens around it: a closed lid, a lost
network, a closed window, a second command, an update.

**You need**

- A server with an NVIDIA card and Lunafold on it. At AWS, a `g4dn.xlarge` costs
  [about $0.53 an hour](https://aws.amazon.com/ec2/pricing/on-demand/) in US East, as of December 2026.
- A computer with Lunafold and the same linked folder.

For a first try, any server without a card is enough. Then add `--minutes 30`.

**Run it** on the computer:

```sh
node e2e/real/training.ts --yes
```

It tells you the command that starts the training on the server, and lists five things to do while it runs. The training
is pretended: it writes a line every 3 seconds, and a file of 8 MB every 10 minutes.

**Time.** 3 hours, and about 10 minutes of your own.

**It holds when** the last line says `HOLDS`. Then the training ran once, never stood still for more than 10 seconds,
and every file came home whole. The file with the numbers also names the card that the training saw.

**Clean up.** Type yes at the end. Then delete the server at your provider, with its disk: a server that is only stopped
can go on costing money for its disk.

## 6. An iPhone

**Promise.** A question of the agent rings once, and your answer counts once. Only a session that Lunafold runs itself
asks a phone, so this run needs a hub, a computer and a server with `LUNAFOLD_SESSIONS=on`. Without it the script says
so and ends.

**You need**

- An iPhone with mobile data, and the web app on its Home Screen, signed in. If your version has notifications, turn
  them on.
- A computer with Lunafold and the test folder.

**Run it** on the computer, with the phone in your hand:

```sh
LUNAFOLD_SESSIONS=on node e2e/real/phone.ts --yes
```

Three times the agent asks you in a bad moment. You walk out of your Wi-Fi, the phone is in flight mode, or it is
locked for a night. `--no-night` leaves out the night.

**Time.** Half an hour, and one night.

**It holds when** the last line says `HOLDS`, which means that each answer counted once, and you can tick all of these:

- [ ] Each question rang exactly once.
- [ ] After your answer the card with the question was closed, also on your other screens.
- [ ] After the flight mode, the web app showed the waiting question by itself.

**Clean up.** Type yes at the end.

## 7. A real agent

**Promise.** A real agent treats its conversation as Lunafold's own tests expect. The file of a conversation only
grows, and the agent ends within 5 seconds when it is asked to.

**You need** the agent, signed in, and a conversation made for the test. Find its file. Claude Code keeps it at
`~/.claude/projects/<folder>/<session id>.jsonl`. Other agents have a place of their own.

**Run it** three times, each time with the path of that file:

1. A session that goes on. Start this, resume the session in another terminal, and press Enter here:

   ```sh
   node e2e/real/transcript.ts <file> --yes
   ```

2. A terminal that is closed. Start the same command again, close the window in which the agent runs, and press Enter.
3. A stop. Find the number of the agent's process, for example with `pgrep -l claude` for Claude Code. That lists every
   session on the computer: without `--yes`, the script says in which terminal and since when this one runs.

   ```sh
   node e2e/real/transcript.ts <file> --stop <number> --yes
   ```

**Time.** About 20 minutes for one agent.

**It holds when** all three say `HOLDS`. The files with the numbers say which kinds of lines the agent wrote, and when.
They never say what the conversation is about.

**Clean up.** Nothing: the script only reads the file. Delete the conversation in the agent if you like.

## 8. One hour with a running command

**Promise.** A command that you started on another machine goes on, whatever happens around it. You find it again from any of
your computers, and its results come home.

**You need**

- A laptop with a lid: the script runs here. Unplug other screens.
- A server with Lunafold on it. No graphics card is needed.
- A Windows PC with Lunafold, which runs commands and restarts once. Leave out `--pc` if you have none.
- Another computer with Lunafold that reads and stops. It can be the same PC.
- A phone with a hotspot, and about 25 MB of its data.

All of them share one folder, best an empty one made for this test. Where Lunafold links your own work already, the script
adds folders named `lunafold-hour-test-...` there, and touches and removes only those. Every machine is on, and
`lunafold machines` lists it.

**Run it** on the laptop, with the names of your own machines:

```sh
node e2e/real/hour.ts --server gpu-box --pc "My PC" --second "My PC" --yes
```

It uses only the machines that you name, and asks before each step. It says what to do, and it looks for itself whether that
happened. A step that you leave out with Enter, that did not happen, or that began when the command was over already, is "not
shown" in the result:

| Step | You do | It looks for |
|---|---|---|
| 1 | Close the lid right after the start, for 2 minutes | The laptop slept, and the command went on |
| 2 | Close the lid for 15 minutes. Read the command on the other computer meanwhile | The PC's command ended and its files are here. The other computer read a step from that time |
| 3 | Turn off the laptop's network for 10 minutes | The hub did not answer, and the command went on |
| 4 | Take the network from the server for 5 minutes | The hub lost the server, and the command went on |
| 5 | Stop a second command from the other computer | It is stopped, and the first one goes on |
| 6 | Connect the laptop to the phone's hotspot | The command read the whole new file of 20 MB |
| 7 | Restart the PC while it runs a command | The command is over, nothing starts it again, and its files are here |
| 8 | Nothing | The first command ran once, to its end, and never stood still for more than 10 seconds. Every file came home whole |

A start can need the laptop until the files are on the server. After 30 seconds the script looks with `lunafold jobs`, as you
would, and goes on when that says that you can close it. After 10 minutes the step counts as broken. After each step it notes
the line of `lunafold jobs`. In step 2 it shows two lines for the other computer: take a photo of them
before you close the lid. In step 4 it shows one line to type on a rented server, which gives the network back by itself. Only
when the server restarts meanwhile, you type `sudo docker network connect lunafold-machine_default lunafold-machine` there.

**Time.** About 1 hour and 15 minutes, and you stay near.

**It holds when** the last line says `HOLDS` and the line `Shown 11 of 11` stands above it, which says that no step was left
out. The file with the numbers has both. The script
cannot see two things, so it takes your word: that the slow line was your phone, and on which computer you typed.

**Clean up.** It stops what still runs, and removes its folders when you type yes. The list of `lunafold jobs` keeps the
commands for 7 days. Then delete the server at your provider, if you rented it for this.

**Try it first** without waiting: `--pace 6` makes a minute last six seconds. The result then says that it was only a try.

## Played or shown

A test that plays something is no proof of the real thing: a program that is ended or stands still is no closed lid, a proxy
is no hotel line, and GitHub's machine is no person's PC. "Shown" needs a line in [Results](#results). There is none yet.

| What happens while a command runs | Played at GitHub by | What that leaves open | Shown |
|---|---|---|---|
| The laptop's lid closes | Programs that are ended or stand still: `chaos/jobs-frozen`, `test/run-there` | The system sleeps, its clock jumps, its network card is off | no: run 8, steps 1 and 2 |
| The laptop's line is slow | A proxy with 100 KB a second: `chaos/jobs-line` | Lost packets and long ways, as on a phone | no: run 8, step 6 |
| The server's line is slow | The same proxy: `chaos/jobs-line-down` | The same | no, and no run asks for it |
| The laptop's line is cut | A proxy that lets nothing through: `chaos/jobs-line-start`, `chaos/jobs-line-run-laptop` | Another Wi-Fi, another address | no: run 8, step 3 |
| The server's line is cut | The same proxy: `chaos/jobs-line-run` | A real server and its provider's network | no: run 8, step 4 |
| A line is open but dead | A proxy that throws bytes away: `chaos/jobs-line-dead` | A real router that forgot the connection | no, and no run asks for it |
| Another computer reads and stops | More programs on one machine: `test/run-elsewhere` | Two real computers | no: run 8, steps 2 and 5 |
| The computer that started it is removed | The same: `test/run-elsewhere` | Two real computers | no, and no run asks for it |
| The server ends in the middle | All its programs are ended: `test/run-elsewhere` | A server without power | no, and no run asks for it |
| Lunafold is started again, or its program is replaced | The real launchd and systemd of GitHub's machines, with a copy of the same program: `service/service`. A newer build without them: `test/run-elsewhere` | A newer version that setup puts there, a log out, a restart, a person's own computer | no |
| A Windows PC runs the command | A real Windows of GitHub: `windows/jobs` | A person's PC, its virus scanner and its sleep | no: run 8, step 2 |
| The PC restarts | On Linux, with `sh` in the PC's place, its programs are ended: `real/test/hour` | Windows itself, which starts and Lunafold with it | no: run 8, step 7 |
| A graphics card trains | A stand-in for the card's programs: `test/demonstration` | A real card | no: run 5 |
| A real agent starts the command | The published Claude Code and Codex with a scripted model: `agents/tools` | A real model and an account, and other agents | no, and no run asks for it |

The names are files in `e2e/`, each with `.test.ts` behind it.

## Results

One line for each run, the newest at the top.

| Date | Run | Version | Machine | Result | Main numbers |
|---|---|---|---|---|---|
| none yet | | | | | |

## For developers

The scripts are in `e2e/real/`. The hub of run 1 is Lunafold's own, with a counter around it (`lib/test-hub.js`). In an
account without R2 it keeps the files itself, as a hub that setup makes there does.

The scripts' own tests run them against stand-ins on one computer: `wrangler dev`, a pretended Cloudflare, the laptop
and the server of the [harness](harness.md), and a process that stands still where a laptop would sleep. Run 8 is played from
its first step to its last (`real/test/hour.test.ts`). No test uses a real account or machine. They run every night ([nightly.md](nightly.md)), and on your computer with this:

```sh
make lane-real
```
