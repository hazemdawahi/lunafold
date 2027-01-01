# whole-folder.md: a server holds the whole folder, after a yes

Implemented by B1 (`router/src/control/whole-folder.ts`), A3 (`runtime/node`, `runtime/runner`, `runtime/cli`), A1
(`app/internal/sync/apply.go`) and C2 (`setup/src/add/`). Sources: DECISIONS.md D-1360 to D-1367.

## 1. What a server gets, and the yes to it

A server gets what a computer gets: all projects and files of the linked folder.

- **A private project never comes to a server** (keep-here.md §5): one that never synced is not at the router either. Of one that
  synced before, the router still has the files, and it gives a server none of them, also a server that is added later. The
  server hears its name alone, and after "Sync again" it gets the whole project.
- **No `.env` value comes with it.** Each project's values need a yes of their own (values.md).
- What never syncs (state.md §10) stays where it is, as between two computers.

The list of projects in server-projects.md is asleep: `contract.ServerProjectLists` is false, and that one name wakes it.
A server that has a list from before drops it with its yes, and the rest of the folder comes as a first copy (state.md
§8.1). What lay there and differs stays beside it as a conflict copy.

**The yes.** A server that somebody else could read holds everything, so the person is asked once, with the sizes, before it
gets any file (trust.md §17). The sizes come from `folder` in `GET /v1/status`: `projects` are those
that are there, without the worktrees of one and without the linked folder itself; `bytes` are the sizes of all files.
Private projects are in neither number.

The router keeps the yes with the server: when it was said, and by which computer. It comes with the signed list of machines
that names the server with `files` `all` (trust.md §3, §17), and `npx lunafold add` takes this way alone. A hub without a
list has two more:

| Way | For |
|---|---|
| `wholeFolder: true` in the request for a code with `via: "ssh"` (auth.md §3.1) | a new server: the server that this code lets in has the yes from its first `hello` |
| `POST /v1/devices/{id}/whole-folder`, from a computer or with an admin token | a server that the router has already. The router then ends the server's connection with `1001`, and the `welcome` of the next one says the yes |

No page and no server can say it, since only the add knows which machine it speaks with. Said again it changes nothing.
With a list both are closed: a code makes no device (trust.md §10.2), and the route answers `403 forbidden`, details
`{reason: "list"}`, for a server that waits.
The yes ends when an admin's code gives the server a new token (auth.md §3): another machine can be behind it.
A server that a provider makes for the hub (the local one of the tests, and Fly) has the yes from the start.

## 2. A server that waits

A server without the yes waits. It can be one from before there was a yes, whatever it holds, or one that came in with a
line that was pasted (auth.md §3.1).

**The router** gives it nothing of the folder but the names in the lists of machines, also when its program is older than this rule:

- **Routes.** `GET /v1/health`, `/v1/settings`, `/v1/mode`, `/v1/devices`, `/v1/machine`, `/v1/trust` and, on a hub without a
  list, `POST /v1/devices/{id}/rotate-token` answer. `/v1/trust` gives a server that a list names all lists, since it has to know who was removed, and each is signed as a
  whole. So it reads the names of the machines, and the roots of the projects whose `.env` values a server gets: no file and no text of one. A
  device that no list names gets `{"lists":[]}`, as from a hub without a list; `add` brings it its list over SSH. Every other route answers `403 forbidden`, details `{reason: "waits_for_yes"}`,
  a route that comes later too.
- **The device WebSocket.** The server may say how it is (`device.status`, `presence.*`, `device.poweroff_state`) and how a
  command from before ended (`job.ended`). Any other request gets the error above. It hears of nothing that has a
  file, a name of one, a value or a command in it, and of a new list (`trust.changed`). Its `welcome` has no `wholeFolder` and no `kept`.
- **Commands.** `PUT /v1/devices/{id}/jobs/{jobId}` answers `409 machine_unavailable`, details `{deviceId, reason:
  "waits_for_yes", address?}`. No tunnel to it opens.
- `401` comes first, before every answer above. With a list it takes nothing from the server (§4).

**The server** reads `wholeFolder` in its `welcome`. Without it no file sync starts, it asks for no value and it starts no
command. It changes nothing on its disk. So what a command wrote there, and nobody has yet, stays where it is, and goes
up after the yes as any new file. The runner is well meanwhile: `starting`, with `routerConnected`.

**Everybody sees it.** The server's `Device` has `waitsForYes`, with the `address` that it was added at. A server
reads no address. The words are `{server} waits for your yes. To give it, with its address: npx lunafold add user@server`.
That add asks for the folder and signs it, also for a server that is on the list already (trust.md §17).
They stand in `lunafold machines`, `lunafold status` and on the web app's page of the server, and a command for the
server ends with them. **An address that the hub has is never in a command that a person types or copies** (D-1609): a hub
that somebody took over would name a server of its own there. It is for the eye only, beside the server's name.

## 3. Room

All or nothing. A first copy larger than `machineSpaceMaxPercent` of the free room is not begun (state.md §8.1). Counted is
what comes (D-1666): no private project, also one that the hub had before it became private, and on the server nothing that is on
its disk already, as after a first copy that was cut.

- **Before the install** the add compares `folder.bytes` with the free room that the look found, and ends with both numbers
  (`no_room`, machine.md §6.7). A server that has files of Lunafold already is not measured there: nobody knows how much
  of the folder it has.
- **On the server** the same rule stops the first copy with `space_too_large` and `insufficient_storage`, details
  `{spaceBytes, freeBytes, limitName}`, where `spaceBytes` is what is still missing there. The router shows the two numbers as `fileSync.noRoom` of the `Device`. The words are
  `{server} has too little room: your projects are {size}, and it has {free} free, of which Lunafold fills at most 40 %.`
  Somebody who makes room there does nothing else: the server looks every `rootLookIntervalMs` and takes the folder (D-1653).
- **A disk that gets full later** loses nothing: what does not fit waits, and is tried again. The server names
  the first file that waits and how many there are (`unsafe_path` with the rule `disk_full`, state.md §8).

## 4. A server that was removed

A server is removed by a signed list without it (trust.md §18). The hub ends its token in the same transaction. From then on
the server gets nothing new: no file, no command and no `.env` value. That holds for a server that was off at that moment and
comes back a day later with its old key. When it gets that list, it empties the `.env` values that Lunafold wrote there
(values.md §12.5). **A `401` alone takes nothing away,** nor does any other word of the hub (trust.md §3.5).

On a hub without a list `DELETE /v1/devices/{id}` ends the token, and the server empties its values at `401` with `reason:
revoked` (values.md §6.4). With a list that route is closed for everybody (auth.md §13.2).

**What nobody can promise:** the files that the server had can stay on its disk. A machine that is off, or that somebody
changed, may never hear that it was removed, and then its values stay too. After you remove a machine that you do not
trust any more, change the secrets that it had: passwords, keys and tokens in `.env` files and in the projects.
