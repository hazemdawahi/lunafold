# The nightly run

`.github/workflows/nightly.yml` runs what is too slow or too rough for every push: once a night on `main`, and by hand.
Each lane is a job of its own on a machine that GitHub throws away afterwards. A lane has no secret and can only read
the repository. It runs the same harness as `make e2e` ([harness.md](harness.md)), so it never meets the real Claude
Code, an account or a server.

| Lane | On your computer | What it proves |
|---|---|---|
| `chaos-mac-1` to `-3` | `make chaos` on a Mac | The whole chaos suite holds on a Mac too, where the released laptops are. Every push runs it on Linux |
| `clock` | `make lane-clock` | A device whose clock is two days wrong, or jumps while a reply runs, loses no file and no message. The newest text stays, and a session never has two holders |
| `full` | `make lane-full` | On a full disk, what has no room waits and says why, and no file is half written. On a full router, what each side makes waits on its disk, and a session goes on where it is. Once there is room, nothing is missing |
| `last-release` | `make lane-last-release` | The newest release works beside this tree as the laptop, as the router and as the server. An installation goes through an update, the router first, and loses nothing |
| `real` | `make lane-real` | The scripts for [real machines](real-machines.md) do what that page says, against stand-ins |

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

Two faults have no mark, because they show only by chance. Neither loses anything:

- Big files that arrive together on a nearly full disk can all run out of room, although some of them would fit.
  Lunafold asks for them again until there is room.
- A computer that is killed while it writes a conversation can leave a `.lunafold-tmp-*` file in the agent's `projects/`
  folder. The step "nothing half is left" of `chaos/new-computer.test.ts` is then red.

## Add a lane

One line in the matrix of `nightly.yml`, one target in the `Makefile`, one row above, and a test in `e2e/lanes/`. What
the test picks by chance comes from `chance(...)` in `e2e/lanes/lib/lane.ts`, so that a red night can be run again.
