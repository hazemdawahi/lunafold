# The nightly run

`.github/workflows/nightly.yml` runs what is too slow or too rough for every push: once a night on `main`, and by hand.
Each lane is a job of its own on a machine that GitHub throws away afterwards. A lane has no secret and can only read
the repository. It runs the same harness as `make e2e` ([harness.md](harness.md)), so it never meets the real Claude
Code, an account or a server.

A test runs in one of three positions ([harness.md](harness.md), "The positions"). Every push tests Lunafold as people get
it. The night runs what is left: the same on a Mac, what sleeps in this version (contracts/launch.md), and all that needs
`LUNAFOLD_SESSIONS=on`, sessions that Lunafold starts itself. `ASLEEP_ONLY` and `ON_ONLY` in `e2e/src/position.ts` are the
files that run at night alone. So code that nobody can reach yet does not break unseen. The separate way for very large
files, which people do not get either, has lanes of its own.

| Lane | On your computer | What it proves |
|---|---|---|
| `e2e-sessions`, `e2e-sessions-server`, `e2e-sessions-computers` | `make e2e-part SESSIONS=on` | The end to end tests with sessions that Lunafold starts itself: the page and the phone, the agent and its sign-in, a move there and back, and what a computer or a server gets with them |
| `e2e-asleep` to `e2e-asleep-server` | `make e2e-part SESSIONS=awake` | What sleeps in this version: an agent's conversations and settings on two computers, projects that get ready, stop and start of a server, its ports, and file apps |
| `new-computer-mac` | `make e2e-part SESSIONS=awake E2E_TESTS=test/new-computer-ready.test.ts` on a Mac | A new Mac whose tools come from Homebrew, and one whose disk gets full in the middle. `e2e-asleep-ready` runs the other cases of this file on Linux |
| `chaos-mac` | `make chaos` on a Mac | The whole chaos suite holds on a Mac too, where the released laptops are. Every push runs it on Linux |
| `chaos-asleep-server-1` to `chaos-asleep-typed-2` | `make chaos SESSIONS=awake` | The chaos suite for what sleeps: a fault in each step of a server's stop and start, and typed conversations |
| `chaos-storm` | `make chaos LUNAFOLD_STORM_ROUNDS=4 CHAOS_TESTS=stress/typed-storm.test.ts` | Four rounds of the storm of which every push plays one: two computers, a server and the hub, with commands that run while kills, sleeps and dead lines fall on them |
| `chaos-mac-asleep` | `make chaos SESSIONS=awake` on a Mac | The same on a Mac |
| `chaos-network-1` to `chaos-rest` | `make chaos SESSIONS=on` | The chaos suite with sessions that Lunafold starts itself: their replies, moves, modes and sign-in, and the storm with them |
| `chaos-mac-1` to `-3` | `make chaos SESSIONS=on` on a Mac | The same on a Mac, in three parts |
| `image` | `LUNAFOLD_TEST_SESSIONS=on make machine-image-test` | The server image with such sessions: what an agent gets, its software from npm, and the agents that the owner adds |
| `own-server`, `own-server-late-paths`, `add-server` | `LUNAFOLD_TEST_SESSIONS=on make machine-server-test` | The same installs as on every push, with Claude's sign-in on the server and a session that runs there |
| `big-files`, `big-files-commands`, `big-files-sessions` | `make e2e-part BIG_FILES=on` | The end to end tests of the separate way for very large files, awake for them: what git ignores goes straight between a computer and a server, also for a command there. The third one has our own sessions beside it |
| `big-files-chaos`, `big-files-chaos-sessions`, `big-files-mac`, `big-files-mac-sessions` | `make chaos BIG_FILES=on` | The chaos suite of that way and of ordinary files beside it, on Linux and on a Mac |
| `own-server-big-files` | `LUNAFOLD_TEST_BIG_FILES=on make machine-server-test` | The key of that way on a real SSH server, 2 GiB there and back, and a container that is replaced in the middle |
| `clock` | `make lane-clock` | In both positions: a device whose clock is two days wrong, or jumps while a reply runs, loses no file and no message. The newest text stays, and a session never has two holders |
| `full` | `make lane-full` | On a full disk, what has no room waits and says why, and no file is half written. On a full router, what each side makes waits on its disk, and a session goes on where it is. Once there is room, nothing is missing |
| `last-release` | `make lane-last-release` | The newest release works beside this tree as the laptop and as the server. From its router today's server takes nothing until that is updated and the owner said yes. An installation goes through an update, the router first, and loses nothing |
| `real` | `make lane-real` | The scripts for [real machines](real-machines.md) do what that page says, against stand-ins |
| `ordinary` | `make ordinary` | Ordinary files, as somebody uses Lunafold who has neither an agent nor Git: on two computers, on a new one while the old one is off, and at the two limits |
| `list-storm` | `make lane-list-storm` | A server that holds only some of the projects keeps every text, in ten minutes of random stories. No server has such a list today: its code sleeps |
| `hostile` | `make hostile` | A hub in the wrong hands: it changes, invents, repeats and hides files, commands, values and machines, and no real program takes any of it. What still gets through stands in `e2e/hostile/red.ts`, and the lane is red as soon as that list is not true |
| `hostile-asleep` | `make hostile SESSIONS=awake` | The same hub starts and stops a server that costs money, or asks for a key that can. The start and stop of servers sleeps in this version, so nobody gets it today. All three attacks get through while it is awake, and stand in `e2e/hostile/red.ts` |

`lane-full` makes a small disk for itself: a disk image on a Mac, a memory disk on Linux, which needs `sudo` without a
password. It takes the disk away at its end. `lane-last-release` builds the newest `v*` tag, so the clone needs its tags
(`git fetch --tags`). The lanes use the ports and the variables of `make e2e`: run one at a time.

## When a night is red

1. Read the log of the red job: `gh run view <run> --log-failed`. It names the test and what it waited for.
2. Get the logs of the failed test, which are kept for 7 days: `gh run download <run>`. They are what the router, the
   laptop and the server wrote.
3. Run it again as it was: `gh run rerun <run> --failed` takes the same commit and the same seed. On your computer,
   `LUNAFOLD_LANE_SEED=<seed> make lane-clock` makes the same choices; the seed is in the name of the logs.
4. Repair the fault, and give it a fixed test that runs on every push. `gh workflow run nightly.yml --ref <branch>` runs
   the lanes on your branch.

Is a lane red only on your own Mac, because a file never arrived? Look at the process `fseventsd` in Activity Monitor.
When it uses a whole processor, macOS tells programs of changed files late or never. Restart the Mac, and run the lane
again.

GitHub notifies the person who last changed the schedule. When it is busy, a run starts later than its time. It stops
the schedule after 60 days without activity in the repository.

## Known faults

A fault that waits for its repair is marked with `known(...)`: the test as it has to hold, and the words with which it
fails today. The night stays green while it fails in exactly this way. It turns red when it fails in another, and when
it holds, so the repair also takes the mark off. `grep -rn "known(" e2e/lanes e2e/chaos` lists them.

One fault has no mark, because it shows only by chance. It loses nothing: big files that arrive together on a nearly full
disk can all run out of room, although some of them would fit. Lunafold asks for them again until there is room.

## Add a lane

One line in the matrix of `nightly.yml`, one target in the `Makefile`, one row above, and a test in `e2e/lanes/`.
`e2e/test/unit/position.test.ts` is red until a lane runs the new file in each of its positions. What the test picks by
chance comes from `chance(...)` in `e2e/lanes/lib/lane.ts`, so that a red night can be run again.
