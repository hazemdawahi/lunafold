# The list of agents: its nightly test, and how a new list comes in

The rules are in `contracts/agent-profiles.md` §11. This page says how the parts run.

## The test

`app/cmd/agent-check` does the same for every agent, with the code of the product and without an account: install,
install again (nothing may be installed a second time), start, `initialize`, `session/new`, stop, look for processes
left, remove. Each agent gets a new folder as its home. What fails is tried once more after 30 seconds, and a failure
names its step:

| Step | It fails when |
| --- | --- |
| `install` | a download is gone, has another hash, or its program is missing |
| `install again` | the second install does not find the first one complete |
| `start` | the agent ends, or does not answer `initialize` in time |
| `hello` | it speaks another version of ACP, or names another version of itself than the list |
| `session` | no session opens and it asks for no sign-in, it asks for one and names no way, or all its modes may ask nobody |
| `stop` | something that it started is still running five seconds after its end |
| `remove` | its copy cannot be deleted |

On Linux, `tools/agents/box.sh` gives each agent two containers: the first installs it and starts nothing, the second
starts it without a network. macOS and Windows run it straight on GitHub's machine, with a network, since that machine
is thrown away. On your own computer the program refuses to start an agent outside a container.

Goose opens no session before somebody chose its model. So the test gives it the settings of a model that is not there
(`standIns` in `main.go`).

## Every night

`.github/workflows/agents.yml` runs every night, by hand, and on a push to `test/agents*`: `pins` reads the registry and
starts no agent, one job for each of six systems tests the versions of this release and then the newer ones, `job` does
the real job (`tools/agents/realjob.sh`), and `list` makes the next list. Its table is the summary of the run, under the
notes of the refresh.

**Red** means that an agent of this release failed twice on a system that the list names for it, that the real job
failed with one, or that a job of ours broke. A new version that fails, or a registry that is down, does not make it
red.

## Taking the new list over

No job writes to the repository. You do, with one commit:

```sh
gh run download <run> --name agents --dir dist/agents
make agents
make contracts
```

`make agents` prints the notes and the table again and writes the list, Go's copy of it and the lockfiles
(`app/internal/agents/agentlist/locks/`). Read them before you commit: another place, another start or a new way to sign
in is somebody else's program on people's computers.

A note with **FAULT** or **NEW** waits for a person. The registry says something of an agent that nobody wrote into
`tools/agents/choices.json`: another package or address, another start, an older version, or an agent that is new. Until
somebody read it at the maker and wrote it there, the agent keeps its pin. The head of `refresh.mjs` lists the fields.

An agent that this release offers leaves a system only when it failed there on two days. For that, put the results of an
earlier night beside the new ones, before `make agents`:

```sh
gh run download <earlier run> --name agents --dir dist/agents-earlier
cp -R dist/agents-earlier/results dist/agents/before
```

Without a run of GitHub's, `make agents` reads the registry itself, and `make agents-check` tests the list of this
checkout in Docker, for Linux on this computer's processor. A second `make agents` then brings the results in. Delete
`dist/agents` to start again.
