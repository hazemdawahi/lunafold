# Tests that break things on purpose

More than 70 tests cut the power, drop the network or kill a program in the middle of work. Then they check that no
file, no message and no reply got lost or came twice. GitHub runs them
[at every change](https://github.com/hazemdawahi/lunafold/actions/workflows/ci.yml) with Lunafold as you get it. Those
about sessions that Lunafold starts itself, which is off for now, run
[every night](https://github.com/hazemdawahi/lunafold/actions/workflows/nightly.yml).

| What breaks | What has to hold | Tests |
| --- | --- | --- |
| The network drops for a moment, for minutes, or goes silent, in the middle of a reply | The reply goes on, and no message runs twice | [typed](../../e2e/chaos/typed.test.ts), [network](../../e2e/chaos/network.test.ts) |
| The connection breaks during an upload or a download | Nobody ever sees half a file, and the transfer ends | [links](../../e2e/chaos/links.test.ts), [files](../../e2e/chaos/files.test.ts) |
| The laptop sleeps or loses power during a reply, a sync or a move | The session goes on, and every file arrives | [typed](../../e2e/chaos/typed.test.ts), [links](../../e2e/chaos/links.test.ts), [power](../../e2e/chaos/power.test.ts) |
| A line is slow, cut or dead, or the laptop stands still or loses its power, while a command starts or runs on another machine | It runs once, with all of its files, and its results come home once | [slow](../../e2e/chaos/jobs-line.test.ts), [slow there](../../e2e/chaos/jobs-line-down.test.ts), [start](../../e2e/chaos/jobs-line-start.test.ts), [run](../../e2e/chaos/jobs-line-run.test.ts), [run, laptop](../../e2e/chaos/jobs-line-run-laptop.test.ts), [dead](../../e2e/chaos/jobs-line-dead.test.ts), [frozen](../../e2e/chaos/jobs-frozen.test.ts) |
| The hub is killed, again and again, while files and a reply arrive | Each file and each message is there once | [links](../../e2e/chaos/links.test.ts), [typed](../../e2e/chaos/typed.test.ts) |
| The hub is killed right after it called a file saved, and no computer is on | The file is there | [right after](../../e2e/chaos/right-after.test.ts) |
| A server stops or starts, and in that moment the hub, your computer, the server or the line goes away | It stops once and starts once, every file is there, and its card says what is true | [server power](../../e2e/chaos/server-power.test.ts) |
| Lunafold itself is killed while it sends or receives a big file | The file arrives once, and whole | [files](../../e2e/chaos/files.test.ts) |
| A new computer is killed twenty times while your work comes back, and its line is cut | It ends with everything, whole, and never says more than is there | [new computer](../../e2e/chaos/new-computer.test.ts) |
| Two machines and a phone change, rename or delete the same file | Every version stays | [files](../../e2e/chaos/files.test.ts), [folders](../../e2e/chaos/folders.test.ts) |
| An agent deletes more than 50 files at once | They stay until you say yes, and you can bring them back | [files](../../e2e/chaos/files.test.ts) |
| A program is killed while a project stops to sync, or starts again | Nothing of the project goes up any more, or every file is everywhere: never something between | [keep here](../../e2e/chaos/keep-here.test.ts) |
| A machine stands still, and wakes up after another one took over its session | It stops, and the session goes on at one place | [sessions](../../e2e/chaos/sessions.test.ts), [terminal](../../e2e/chaos/terminal.test.ts) |
| A machine loses its connection while you pick another one | Only one of them runs the session at any time | [one machine](../../e2e/chaos/one-machine.test.ts) |
| Two machines commit on one branch while they can't see each other | Both commits stay | [git](../../e2e/chaos/git.test.ts) |
| A project gets another name or is deleted on one machine while you commit in it on another | The commit stays, in a whole repository | [git](../../e2e/chaos/git.test.ts) |
| Claude's sign-in ends while four sessions use it | You sign in once, and all of them go on | [sign-in](../../e2e/chaos/sign-in.test.ts) |
| A machine dies while a session runs in Auto mode or Bypass permissions | The session keeps the mode you picked, and asks again when your yes ended | [modes](../../e2e/chaos/modes.test.ts) |

## What they don't show

They run the real programs, but with a hub on the test machine and a stand-in for the agent. The real Claude Code,
Cloudflare's servers and a laptop lid that really closes are not part of them.

## Run them yourself

```sh
make chaos
```

It takes about 75 minutes. `make chaos SESSIONS=on` runs those about Lunafold's own sessions. [REPORT.md](REPORT.md) and
the four reports beside it say how each fault is made, and which bugs these tests found.
