# launch.md: what this version has, and what sleeps

Implemented by B1 (`router/src/control/launch.ts`), A3 (`runtime/cli`, `runtime/daemon`, `runtime/runner`,
`runtime/wsclient`), B2 and C2. Sources: DECISIONS.md D-1390 to D-1399; config.md §3 ("Sessions of our own").

Lunafold keeps one folder the same on a person's computers and servers, and runs commands on them. Some features of
these contracts are built and not in this version: they **sleep**. Their code, their tests and their contracts stay. No
door leads to them: no route, message, command, flag, setting, step of setup or button. Everything that these contracts
say about a sleeping feature holds only while it is awake.

## 1. The features that sleep

| Feature | What it is | Contracts |
|---|---|---|
| `sessions` | Lunafold's own sessions: a page writes to an agent, its sign-in, its permissions | config.md §3, stream.md §8, agents.md §2 |
| `agent_state` | what belongs to an agent in a person's own window: conversations, memory, skills, plugins, settings, hooks, the lists of tools, npm packages and git's author that travel with them, and the agents' own files in a project that git ignores | state.md §13 to §16, agents.md §4 and §5 |
| `power` | a server or computer is stopped, started, restarted or woken, and the start keys | power.md, machine.md §2 |
| `ports` | a server's port on a computer | stream.md §7.8 and §12 |
| `file_apps` | WebDAV and app passwords | webdav.md, auth.md §7 |
| `page_files` | a page changes a file: edit, upload, new, rename, move, delete, restore, choose one of two versions, erase | files-api.md §7 and §8 |
| `push` | notifications on a phone | push.md |
| `ready` | projects and computers get ready by themselves: packages, languages, databases, setup scripts | environment.md §2 to §11 |
| `gpu_driver` | what is installed or changed on a server itself: Docker, a graphics card's driver, NVIDIA's Container Toolkit and Docker's settings for the card | machine.md §6.4 and §7 |
| `copies` | own copies of a project | copies.md |
| `fly` | a server that Lunafold rents at Fly.io | machine.md §3 |
| `budgets` | limits for run time and for what an API costs in a day | config.md §6 |

The list is `SLEEPING` in `contracts/ts/src/launch.ts` and `Features` in `app/internal/contract/launch.go`. Two more things
have a switch of their own and stand in their own contracts: the separate way for big files (data-moves.md) and a server
with a list of projects (server-projects.md).

A Docker that runs, and a card that containers can use, are used as before. Where one is missing, Lunafold names the
step that the person does, and changes nothing (machine.md §6.4 and §7.2). `.venv/bin` of a project and `~/.local/bin` stay on the `PATH`
of a command on a server: they belong to the command, not to `ready`.

## 2. Awake, for tests

`LUNAFOLD_AWAKE` names what is awake: names of §1 with commas between them, or `all`. `sessions` is never woken by it,
also not by `all`: it has `LUNAFOLD_SESSIONS`. A name that nobody knows wakes nothing.

- **It is for tests and no setting.** Setup never writes it, and no screen, command or route changes it.
- **The program, setup and `install.sh`** read it and `LUNAFOLD_SESSIONS` from their own environment, and only with
  `LUNAFOLD_TEST_HOOKS=1` beside them. So a file of a project that sets one of them alone wakes nothing.
- **The router** has both as variables that the test harness gives to `wrangler dev`. A router that somebody deploys by
  hand with one of them has those routes and screens again. Its devices still have nothing of it.
- **Nobody follows another one's word.** A device wakes nothing because a router says so, and a router nothing because a
  device names a capability.
- **The page** follows its router, which serves it: `DeploymentStatus.awake` (files-api.md §14.1) names what is awake
  beside sessions. It is absent in this version.

## 3. The refusal

Whoever asks for a sleeping feature gets the error `not_supported` with the message "Not in this version." and
`details` `{ "reason": "not_in_this_version", "feature": "<name of §1>" }`. A program reads `reason`, a person the
message. Sessions of our own keep the answer that they have (files-api.md §2.1).

- **The router** answers so after the check of who asks: without a credential it stays `401`, and for one who may not
  use the route anyway the plain `forbidden`. Nothing is written. `/dav` answers `501` with the message as plain text, and
  asks nobody for a password.
- **A device** answers such a message from any router with `error`, before anything on it changes. One without an `id`
  is dropped. It names no capability of a sleeping feature.
- **A router leaves out** the capabilities of a sleeping feature that a device of another version names, stores and
  sends no message of one, and lets none that an earlier version left in an outbox out.
- **`lunafold <command>`** prints the message on stderr and ends with status 1. The command stands in no help. So does an
  option of a sleeping feature; `npx lunafold` ends with the status of a wrong command line. `lunafold hook` says nothing
  and ends with status 0: an agent's settings from an earlier version may still name it, and must not fail.
- **What only shows or takes back an access stays**: an app password, a push address and a start key can be deleted, and a
  lock can be ended.

## 4. Messages

Every message that is not here is in this version (stream.md §5, §6). `sessions` has the lists of stream.md §5.1. With a list of machines
a machine refuses a few more, such as `folder.keep` and those of the separate way for big files: trust.md §6.1 has them.

| Message | Direction | Feature |
|---|---|---|
| `session.create` | R→D | `sessions` |
| `lease.granted` | R→D | `sessions` |
| `session.prompt` | R→D | `sessions` |
| `session.set_mode` | R→D | `sessions` |
| `session.permission_response` | R→D | `sessions` |
| `session.elicitation_response` | R→D | `sessions` |
| `session.cancel` | R→D | `sessions` |
| `agent.sign_in` | R→D | `sessions` |
| `agent.sign_in_cancel` | R→D | `sessions` |
| `session.events` | D→R | `sessions` |
| `session.ephemeral` | D→R | `sessions` |
| `session.create_failed` | D→R | `sessions` |
| `session.trust_needed` | D→R | `sessions` |
| `session.subscribe` | V→R | `sessions` |
| `session.changed` | R→V | `sessions` |
| `lease.request` | D→R | `agent_state` |
| `lease.renew` | D→R | `agent_state` |
| `lease.release` | D→R | `agent_state` |
| `session.state` | D→R | `agent_state` |
| `session.register` | D→R | `agent_state` |
| `lease.revoke` | R→D | `agent_state` |
| `lease.revoke_cancel` | R→D | `agent_state` |
| `lease.lost` | R→D | `agent_state` |
| `session.upload_request` | R→D | `agent_state` |
| `machine.plans` | R→D | `power` |
| `machine.power` | R→D | `power` |
| `machine.power_result` | D→R | `power` |
| `machine.key` | R→D | `power` |
| `machine.key_result` | D→R | `power` |
| `device.poweroff` | R→D | `power` |
| `device.poweroff_state` | D→R | `power` |
| `device.drain` | R→D | `power` |
| `forwards.changed` | R→D | `ports` |
| `forward.listening` | D→R | `ports` |
| `presence.owner` | D→R | `push` |

While `agent_state` sleeps, a namespace `agt_*` is refused for every device, and no message names one.

## 5. Capabilities

| Capability | Feature |
|---|---|
| `acp` | `sessions` |
| `agent_mode` | `sessions` |
| `owner_yes` | `sessions` |
| `agents` | `sessions` |
| `prompt_injection` | `sessions` |
| `tui_hooks` | `agent_state` |
| `wrapper` | `agent_state` |
| `setup_sync` | `agent_state` |
| `power` | `power` |
| `ports` | `ports` |
| `forwards` | `ports` |

## 6. Routes

Every route that is not here is in this version (files-api.md §2). Those of `sessions` are in files-api.md §2.1. With a list of machines
auth.md §13.2 says who may use each of them, and which ones nobody may.

| Feature | Refused | For whom |
|---|---|---|
| `agent_state` | `GET /v1/sessions`, `GET` and `DELETE /v1/sessions/{id}` | everybody |
| `power` | `POST /v1/machine/start`, `/stop` and `/resize`, `GET /v1/machine/sizes`; `POST /v1/machines/{id}/start`, `/stop`, `/restart` and `/start-key`; `PUT /v1/devices/{id}/start-key` | everybody |
| `ports` | `GET /v1/ports`, `POST /v1/forwards`, `DELETE /v1/forwards/{id}` | everybody |
| `file_apps` | `POST /v1/app-passwords`, and `/dav` | everybody |
| `push` | `GET` and `PATCH /v1/push`, `POST /v1/push/addresses`, `POST /v1/push/test` | everybody |
| `page_files` | `POST /v1/ns/{ns}/commit`, `/restore`, `/purge`, `/locks` and `/locks/{lockId}/refresh`; `PUT /v1/blobs/{sha256}`, `POST /v1/blobs/batch` and `/missing` | a page; a device uses them as ever |

`PATCH /v1/settings` refuses these fields while their feature sleeps, and changes nothing then. Those that only `sessions`
reads do nothing, as in files-api.md §2.1.

| Setting | Feature |
|---|---|
| `sessionRecentDays` | `agent_state` |
| `olderWork` | `agent_state` |
| `webdavLockTimeoutDefaultS` | `file_apps` |
| `machineRegion` | `fly` |
| `machineDailyRunMaxS` | `budgets` |
| `apiSpendDailyMaxUsd` | `budgets` |

## 7. Commands

Every command and option that is not here is in this version.

| Command | Feature |
|---|---|
| `mode` | `sessions` |
| `sessions` | `sessions` |
| `agent` | `sessions` |
| `bring-back` | `sessions` |
| `hooks install` | `agent_state` |
| `hook` | `agent_state` |
| `start` | `power` |
| `stop <server>` | `power` |
| `at-home` | `power` |
| `machine` | `power` |
| `ports` | `ports` |
| `back --look` | `ready` |
| `back --off` | `ready` |
| `back --on` | `ready` |
| `copies` | `copies` |

`hooks uninstall` stays: it takes out what an earlier version wrote. So does `stop <job id>`. `lunafold claude` starts
`claude` itself with the same arguments, as in config.md §3.

Options of setup: `--adapter` of `init` and `--key` of `add` belong to `sessions`; `--fly-plan`, `--region` and
`--machine fly` to `fly`; `--gpu` of `add` to `gpu_driver`. `--no-gpu` stays: it leaves a card alone, and the next `add`
without it takes that back. Of `install.sh`, `--sign-in` belongs to `sessions`, `--install-docker` to `gpu_driver` and
`--at-home` to `power`. Its `--gpu` is in no help and installs nothing: setup's `add` passes it to take back an earlier
`--no-gpu`.
