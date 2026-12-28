# A project's environment: what it needs, and how a machine gets it

Implemented by: A3 (`app/internal/projectenv/`, `app/internal/runtime/engine/ready.go`,
`app/internal/runtime/runner/project.go`; for a computer `app/internal/runtime/homebrew/` and
`app/internal/runtime/daemon/ready.go`), C1 (the image). Decisions: DECISIONS.md §80, §90 and §99. What of it is on the
wire stands elsewhere: the group `setup` of a `TrustItem` and the key of its lines (stream.md §7.5, §8.4), `git` of the
tool manifest (agents.md §5), and `ready` of a `RestoreReport` (stream.md §7.6).

§2 to §7 are what a machine can do for a project, §10 is when it does it, and §11 is what a person's own computer does of
it. The Go constant `contract.ProjectReady` switches all of §10 on or off, and `contract.ComputerReady` does the same for
§11. Both are on. Tool setup (agents.md §5) stays as it is.

## 1. Goal and promises

A normal web, Python or Go project runs on a server the first time: the versions it asks for, its packages, and a
database at the very address that the project already has. Lunafold reads that from the project's own files, without an
agent, a question or admin rights. What it cannot do it says in one sentence, and the agent goes on from there.

1. **Nothing that syncs changes.** No file of the project is made, changed or deleted, but for what file sync leaves out
   (state.md §10) or git ignores.
2. **What Lunafold did not make stays.** It never deletes or rewrites a `node_modules`, a `.venv`, a tool or a database
   of somebody else.
3. **A database on another machine is never touched.** Lunafold connects to `127.0.0.1` and `::1` only.
4. **No migration, no seed, no script of the project** runs, but the install scripts of its packages and its
   `.lunafold/setup.sh`. What a manager loads as a part of itself, `.pnpmfile.cjs` and yarn's plugins, runs with it.

| Word | Meaning |
|---|---|
| Unit | one folder whose packages are installed as one: a package, a workspace, a module |
| Tool | Node, Python, Go, or the program that installs a unit's packages |
| Service | a database that answers at an address of the project |
| Step | one thing that is made ready, with a name for the person: "Node 22", "Packages (npm)", "Postgres" |

## 2. Reading a project (`needs.Look`)

Look reads through an `os.Root`, so no link leads out of the project. It never waits on a pipe, reads files up to
`projectFileReadMaxBytes`, and starts nothing. It fails only when the project's folder cannot be read or its caller ends
it: any other file or folder that it cannot read is said in `Other`, and the rest goes on.

**Where.** The project's folder and the folders `projectFolderDepth` levels below it, at most `projectFolderEntriesMax`
names in each and as many folders in all. Left out, with everything below: folders that begin with a dot; `node_modules`,
`venv`, `__pycache__`, `vendor`, `third_party`, `dist`, `build`, `out`, `target`; `docs`, `example`, `examples`,
`fixtures`, `templates`, `test`, `testdata`, `tests`; and a folder that is a project of its own (state.md §17.1), which is
named in `Other`.

**What is a unit.** A folder with a `package.json` (Node); with a `uv.lock`, `poetry.lock`, `Pipfile.lock`, `Pipfile`,
`pyproject.toml` that has a `[project]` or `[tool.poetry]`, `setup.py` or requirements file (Python); with a `go.work` or
`go.mod` (Go). A folder below a unit of the same language is one of three:

- **A part of it,** when the workspace takes it in: by the patterns of npm, yarn, bun, pnpm or uv, or the `use` of a
  `go.work`. A lock file in such a folder is said and not used.
- **A unit of its own,** when it has a lock file. A `go.mod` needs none for that.
- **Left,** in one sentence, when it has none.

A `package.json`, `pyproject.toml` or `go.work` that cannot be read is no unit, and what lies below it without a lock file
(in Go: every module) counts as its part. There are at most `projectUnitsMax` units, the project's folder first, then by
depth and name; the others are named in `Other`.

### 2.1 The version

The first file that names one wins; the unit's own folder comes before each folder above it, up to the project's.

| Language | In this order |
|---|---|
| Node | `.nvmrc`, `.node-version`, `.tool-versions` (`nodejs`, `node`), `mise.toml` and `.mise.toml` (`[tools]` `node`), `package.json`: `volta.node`, `devEngines.runtime`, `engines.node` |
| Python | `.python-version` (first line), `.tool-versions`, `mise.toml`, `pyproject.toml` (`requires-python`, then `[tool.poetry.dependencies]` `python`), `Pipfile` (`python_full_version`, `python_version`), `setup.py` (`python_requires` as a plain string) |
| Go | in `go.work`, else `go.mod`: the higher of `toolchain` and `go`. It is a least version |

**The Python of a Dockerfile** is a hint, which counts inside the asked range only (§4): the first `FROM` of a Python
image in the nearest `Dockerfile*`, `*.Dockerfile`, `Containerfile` or `docker/Dockerfile`, or the version in a
`runtime.txt`.

`Fits` reads npm's ranges (`^`, `~`, `x`, `*`, comparisons, a hyphen, spaces, `||`) and Python's (`>=`, `<=`, `<`, `>`,
`==` with and without `.*`, `!=`, `~=`, commas; Poetry's `^` and `~`), of at most `projectAskedMaxBytes`. A bare `22` or
`3.12` fits every version that begins so. One that it cannot read counts as none, and that is said.

### 2.2 The manager

- **Node:** `packageManager` (an exact version with its hash, or a range), `devEngines.packageManager`, `volta`, then the
  lock file: `pnpm-lock.yaml`, `yarn.lock`, `bun.lock` or `bun.lockb`, `package-lock.json` or `npm-shrinkwrap.json`. With
  several lock files and nothing that names a manager the first of this list wins, and the others are said. Without any
  of these: a `pnpm-workspace.yaml` (pnpm), a `bunfig.toml` (bun), the first of pnpm, yarn and bun that a script calls,
  the manager in `engines`, else npm.
- **Its version** can also stand in `engines.<manager>`, and for yarn in the name of the file that `yarnPath` gives. That
  file itself never runs.
- **Python:** `uv.lock`, `poetry.lock` (its first line has poetry's version), `Pipfile.lock`, `requirements.txt` (with
  `requirements-dev.txt` or `dev-requirements.txt` beside it), the first of `requirements/{dev,local,base}.txt`,
  `pyproject.toml` (uv for a `[project]`; poetry when only `[tool.poetry]` has the packages), `Pipfile`, `setup.py`.
- A lock file of a manager other than the one that is named is not used: the unit then counts as one without a lock.

### 2.3 Services

For each kind of service the first of these sources that names an address counts, and ends the search for that kind:

1. **The environment files on this machine,** through `get`: `.env.development.local`, `.env.local`, `.env.development`,
   `.env`, in the project's folder, in each unit's and in every other folder that has one. A file whose values this
   machine cannot read gives none.
2. **A port that the Compose file publishes to this machine.** The file is the first of `compose.yaml`, `compose.yml`,
   `docker-compose.yaml`, `docker-compose.yml` in the project's folder, else in the first folder that has one, with its
   `.override` beside it. The one for development beside these (`compose.dev.yaml`, `docker-compose.local.yml` and their
   like) counts for the kinds that they give no port. The address is `127.0.0.1` at that port, with user, password and
   database from its `environment`, its `env_file` inside the project or its `--requirepass`, else the image's defaults.
3. **The example files** in any folder: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`, else the only one with
   another such name (`env.example`, `.env.local.example`, `example.env`). Several of those count as none, which is said.
   An `app.env` counts as one too.
4. **A Postgres or Redis of the Compose file without a port on this machine:** it gets its usual port, and that is said.

A service that only source 3 or 4 names is marked (`Service.Guessed`). A server starts it all the same, a person's own
computer leaves it out (§11.7).

- **Names.** Every name in the example files and in the Compose files, and the usual ones: `DATABASE_URL` and its like,
  `PGHOST` and its group, `POSTGRES_*`, `DB_*`, `REDIS_URL`, `REDIS_*`. A value counts when it is an address
  (`postgres`, `postgresql`, each also with a driver such as `+asyncpg`; `redis`, `rediss`, `mysql`, `mariadb`, `mongodb`)
  or one of a group that has a host or a port (`HOST`, `PORT`, `ADDR`, `ADDRESS`). `${NAME}` and `${NAME:-word}` are
  filled from the same source. `get` gives a value as it stands in the file, so Look does that itself.
- **Only `localhost`, `127.0.0.1`, `::1`, `0.0.0.0` and `::` get a service** (promise 3). A `host` or `hostaddr` in the
  address's query counts as its host. An address elsewhere is left alone, said without its value, and ends the search.
- **Two do not end it,** and are said: a host that is the name of a Compose service, which does not answer here, and an
  address that cannot be read.
- **One for each different address,** at most `projectServicesMax`. An address in parts takes the user, password and
  database that it lacks from the Compose service at its port, and adds nothing beside a whole address at that port. Two
  Redis addresses at one port are one service, unless both have a password and these differ. The Compose file gives the
  version and the extensions (`pgvector/pgvector`, `postgis/postgis`, `timescale/timescaledb`) also when the address came
  from another source.
- An address that asks for TLS (`rediss`, `sslmode=require`) gets its service and a sentence, since there is no TLS here.
- MySQL, MariaDB and MongoDB are found and named, and not started.
- **Compose files are read by a small reader** for `services`, `image`, `build`, `ports`, `environment`, `env_file` and
  `command`. Anchors, `extends`, `include` and anything else that it does not know make the service "not read", in words.
  It never guesses. TOML files are read the same way, for the keys of §2.1, §2.2 and §5.

### 2.4 The rest

- **`Missing`:** the names in the example files that no environment file has, at most `projectNamesMax`, each with whether
  the example gives it a value. Those without one come first: they are what the person has to give. Only names of
  letters, digits and `_`, and none of an `app.env`, whose values are the project's own.
- **`Other`:** one sentence each, for the agent: a language or manager that Lunafold does not install (Rust, Ruby, PHP, Java,
  PDM, conda), a service that it does not start, a Supabase of the project's own, a `.devcontainer`, Python files without a
  list of packages, a client of Postgres without an address, a file that it could not read. A name from the project
  stands in it only when it matches `[A-Za-z0-9._/-]{1,64}`: the agent reads these sentences.
- **No value** of an environment file or an address is in an error, a log, `Missing` or `Other`. `Secret` prints as
  "(hidden)".
- **A project cannot make Look slow:** it looks up at most `projectNameLookupsMax` names, and reads at most
  `projectComposeServicesMax` services, `projectRequirementsMax` requirements files and no YAML with a line longer than
  `projectYamlLineMaxBytes`.

## 3. The machine (`projectenv.Make`)

Steps run one after the other: the tools and the packages of each unit, the services, then `.lunafold/setup.sh`. A step
that fails stops no other one; only what needs it is left out. For a project without any of this, Make does nothing and
makes no folder.

**The caller** gives the volume, the user, the environment, and says whether something of this project runs
(`Machine.Busy`, §10.2). It calls Make only for a folder that the owner trusts, since packages run code, and only when the
project's files have arrived.

- **Every program runs as the agents' user,** never as root. This process itself writes only to
  `<LUNAFOLD_DATA>/state/project/` and `<LUNAFOLD_DATA>/logs/project/`. It makes, changes and deletes nothing in a folder
  that the user can write to: a program of that user does.
- **What a program sees:** the environment of tool setup (agents.md §5, `toolEnv`), so no credential and no value of the
  project, with the tools of §4 on its `PATH`. What the user can read on the disk it can read too, like the agent.
- **Its end:** each has a time limit and a process group of its own, which ends with it. Output goes to a log of at most
  `logMaxBytes`. A failure is shown as one line of at most `projectWordsMax` characters, without the user and the password of
  an address. A line that the program wrote stands in quotation marks (`it said "404 Not Found"`), since a script of the
  project can write any line, and the owner and the agent read it.
- **An install or a `setup.sh` that only waits** is ended: on Linux, when its group writes nothing and uses less than `projectIdleCpuMs`
  of a processor for `projectIdleMs`. The server that it asks took its connection and says nothing, so no other unit of
  the same manager begins in this call.
- **Room:** a step is refused when what it may need would take a disk's reserve (data.md §5.5), and it is ended when the
  disk falls to that while it runs. The words have the numbers. When room lacks, the managers' caches are
  emptied first, unless an install works with them now; not Go's, whose packages are used from there. What needs no room
  works on a full disk too: a question to a program (`Machine.Ask`), a database that has its data, and the end of the
  services.
- **One at a time:** a lock for each tool, each unit, each project and each port, across the processes on a volume.

### 3.1 Where things are

| Path | Owner | What |
|---|---|---|
| `<LUNAFOLD_DATA>/tools/<name>/<version>/` | agents' user | a tool |
| `<LUNAFOLD_DATA>/tools/cache/<manager>/` | agents' user | the managers' stores and caches |
| `<LUNAFOLD_DATA>/tools/script-shell` | agents' user | what starts an install script (§5) |
| `<LUNAFOLD_DATA>/services/<kind>-<port>/` | agents' user, 0700 | a database's data |
| `<LUNAFOLD_DATA>/state/project/` | root 0700 | records (§6) and locks |
| `<LUNAFOLD_DATA>/logs/project/` | root 0700 | a log for each kind of step |

### 3.2 What the agent gets

`Result.Path`: the `.venv/bin` of the project's folder, or of the only Python unit, then the tools of the project's folder,
then those of the other units, one version of each. Another unit's other version is named in `NotDone` with its path.
`Result.Env`: the places of the stores, because pnpm refuses a `node_modules` that came from another store. The agent's own
program is started by its absolute path with the image's Node, never by this `PATH`.

## 4. Tools

One rule for the version: **the image's own when it fits, else one that is there already, else the newest release that
fits**, for Node a long term support release first. So a new release never changes a project that runs.

**Python** has an order of its own inside the asked range: the one of the unit's `.venv`, the one of its Dockerfile,
`projectPython`, one that is there, the newest. So the tools of other projects do not change which one a project gets.
When the packages do not install because one of them was never built for that Python, the next older one is tried in the
same step, down to `projectPythonOldest`. The step's name then has it: "Packages (pip, Python 3.12)".

| Tool | From | Checked with |
|---|---|---|
| Node | `https://nodejs.org/dist/`, `index.json` for the list. `lts/*` is any release with long term support; `lts/<name>` is read from the list; `node`, `latest` and `stable` are the image's own | `SHASUMS256.txt` of the same folder |
| Go | `https://go.dev/dl/?mode=json`. A newer one that `go.mod` asks for Go fetches itself (`GOTOOLCHAIN=auto`) | the list's SHA-256; Go's own checksum database |
| Python | `uv python install`, always, also when the image's own would fit: Debian's Python has no headers, and a `.venv` must outlive the image. An exact version that uv lacks becomes the newest one of its minor version | uv's own list |
| pnpm, yarn, bun | the npm registry, at the exact version that the project names. Else the pin of §9 for the lock file's format when it is in the asked range, else one that is there, else the newest in the range; yarn stays in the family of its lock file (1, or 2 and later). bun, and pnpm from 12 on, are a program for each system in a package of its own | the registry's `integrity`, and the hash of `packageManager` when it has one (yarn from 2 on: the hash of its one file) |
| npm | the one of the Node that is used | |
| poetry, pipenv | `uv tool install` into the folder of §3.1, poetry at the version that wrote its lock file. One that does not say it is from before 1.4: `projectPoetryLock1`. poetry reads its own `packaging` with the project's Python, so it gets one older than `projectPackaging`, unless that poetry wants a newer one. pipenv is `projectPipenv`, which works in projects with Python 3.8 to 3.14 | uv |

An archive is fetched, checked, and its names and links are looked at (no `..`, no absolute path, no link out of the
folder, at most `projectArchiveUnpackedBytes`) before the agents' user unpacks it to a name beside the place and renames
it. Before the rename its files are on their disk. No other volume is flushed for that: on a Mac, whose `sync` takes all
of them and waits for one that does not answer, each file is flushed by itself. A download that is cut, or brings nothing
for `projectFetchIdleMs`, goes on where it stopped, until `projectFetchTries` tries in a row brought nothing. A failure
leaves nothing.

## 5. Packages

A lock file is followed and never written. One that does not fit the project's own file is a failure in words. So is a
unit that is left to the agent: the words say why. An install that a broken connection ended runs once more, since npm and
yarn 1 give up at the first one; what came until then is in the manager's store.

| Manager | With a lock file | Without |
|---|---|---|
| npm | `npm ci` | `npm install --no-package-lock` |
| pnpm | `pnpm install --frozen-lockfile` | `pnpm install --no-lockfile`; 12 and later: left to the agent, since it cannot build a package then |
| yarn 1 | `yarn install --frozen-lockfile --ignore-scripts` | `yarn install --no-lockfile --ignore-scripts` |
| yarn 2 and later | `yarn install --immutable --mode=skip-build` (2: `--skip-builds`) | left to the agent: it has no form without a lock file |
| bun | `bun install --frozen-lockfile --ignore-scripts` | `bun install --no-save --ignore-scripts` |
| uv | `uv sync --locked` | `uv pip install -r pyproject.toml`, with the group `dev` when there is one, into `.venv` |
| pip | | `uv pip install -r <file>` for each file of `Reads` that no other one takes in, in one call, into `.venv` |
| poetry | `poetry install`, with the `.venv` in the project | left to the agent |
| pipenv | `pipenv verify`, since `sync` takes a stale lock file without a word, then `pipenv sync --dev`, with the `.venv` in the project | left to the agent |
| Go | `go mod download` on copies of its files, since it writes sums that are missing; nothing when there is a `vendor/modules.txt` | the same |

- **Install scripts run through a shell of Lunafold's** (promise 4). Every Node manager runs the project's own
  `preinstall`, `install`, `postinstall` and `prepare` in a plain install, and so does a rebuild. So npm and pnpm get
  `--script-shell=<LUNAFOLD_DATA>/tools/script-shell`, a small file that starts a script only in a folder below a
  `node_modules` or in the managers' store. yarn and bun install without scripts, and then
  `npm rebuild --prefix <folder>` builds with the same shell. A project with such a script of its own, in any package of the
  workspace, gets the sentence that names the command; husky's needs none.
- **What the project's manager would not build stays unbuilt.** npm, and pnpm before 11, see to that themselves. For the
  others the shell leaves it out: pnpm's `allowBuilds`; yarn 1's `ignore-scripts` in `.yarnrc`; yarn 2's `enableScripts` and
  `dependenciesMeta.<name>.built`; bun's `trustedDependencies`, else its own list, and `ignoreScripts`. An optional package
  that cannot be built stops nothing.
- **A package's script gets no way to the project.** `INIT_CWD`, by which it would find the folder to write into, is `/`.
  Only `@prisma/client` gets the unit's folder, since it makes its client from the project's schema; not when the schema's
  `output` is a place that git shows.
- **This folder, and no other one.** npm gets `--prefix`, and pnpm `--ignore-workspace` in a unit without a
  `pnpm-workspace.yaml`. yarn 1, bun and uv look for a workspace above the folder, also outside the project: a unit that
  one takes in is left to the agent. So is a workspace with a package outside its own folder, by a pattern or a link,
  because the managers empty that one's `node_modules` too.
- **Packages that lie in the project itself** (Python). Their build may run code of the project, or write `*.egg-info`
  and `build/` beside the sources. So one is installed only when its build does neither (hatchling, uv_build,
  flit_core, poetry-core and pdm-backend without a hook), or when it is setuptools without a `setup.py` and git ignores
  what it writes. Else uv gets `--no-install-local` and poetry `--no-root` or `--no-directory`, with the sentence that
  names `uv pip install -e .`. pip, pipenv, and uv without a lock file cannot leave it out: the unit is left to the agent.
- **A `.venv` has pip in it** (`uv venv --seed`), so a `pip install` of a README works in it. Up to Python 3.11 it also
  has a setuptools older than `projectSetuptools`, as `python -m venv` gives one: packages of that time use its
  `pkg_resources` without naming it. A uv project gets none, as with uv itself.
- **A file that a manager must write beside the project's own** (yarn's `.yarn/install-state.gz`) is written only where
  `git check-ignore` says that git ignores it; else the unit is left to the agent. So is every `nodeLinker` of yarn but
  `node-modules`: Plug'n'Play writes `.pnp.cjs`. And so is a `yarn.lock` older than the yarn that the project names: that
  yarn would renew the lock file, and write into `.yarnrc.yml`.
- Every Node command gets `CI=true`, `HUSKY=0` and `YARN_IGNORE_PATH=1`: no question, no change to `.git/config`, and no
  yarn out of the project. npm gets the arguments of machine.md §1.2, `--no-audit` and `--no-fund`.

## 6. A folder that Lunafold made

`node_modules` and `.venv` each have a **record** on the volume, by the unit's own folder on the disk, whichever folder
around it is the project, and a **mark**: the file `.lunafold` in the folder, with the random id of the record. The record holds a
digest of the unit's `Reads`, the manager and the tool with their versions (the major one; of Python and Go the minor one
too), the system and the chip, and whether the folder is `made` or still `making`. Of a `package.json` and a
`pyproject.toml` only what an install reads is in the digest: the packages, how they resolve, and the scripts that an
install runs. So a new `dev` script or a linter's setting makes nothing again.

| The folder | The record | Lunafold |
|---|---|---|
| is not there | any | makes it |
| has the record's mark | `made`, same digest | leaves it: the step is `there` |
| has the record's mark, and a manager brought it up to date | `made`, another digest | leaves it, and takes the new digest: the agent added a package |
| has the record's mark | `made`, another digest | makes it again when `Busy` says no; else it says so and leaves it |
| has the record's mark, or no end of its own | `making` | makes it afresh when `Busy` says no: this machine stopped in the middle |
| anything else, a link too | any | leaves it, whatever is in it, and drops the record |

- **Up to date:** its manager ended after the mark was written, and not before the unit's files came to this machine. The
  time is the one at which a file changed here, since file sync gives a file the time of its change elsewhere.
- **An end of its own** is the file that a manager writes last: `.package-lock.json`, `.modules.yaml`, `.yarn-integrity`,
  `.yarn-state.yml` in `node_modules`. npm and yarn take the mark away with the rest while they install. So a folder of
  theirs without it is Lunafold's, until such a file is there that is younger than the record's last sign of life, which
  comes each second of an install. The other managers keep the mark: a folder without it is somebody else's.
- **When it is made again** the old folder lies beside it as `.lunafold-tmp-<name>`, a name that never syncs (state.md
  §10.2), until the new one is good. A failure brings it back, in words. A stop in the middle leaves both, and the next
  call goes on from there.
- **An install that fails** with nothing from before is taken away again, by the agents' user, with its record. While
  `Busy` says yes nothing is taken away or brought back, and the record stays `making`: an agent that waits no longer can
  have installed the packages itself, and work with them.
- A `node_modules` below the unit's folder (of a workspace's package) that is not from this record counts as somebody
  else's for the whole unit.
- A folder that git would show gets a `.gitignore` with `*` in it, beside the mark.
- Go's packages lie in the cache of §3.1, not in the project. The record is there, the mark is not.
- **`.lunafold/setup.sh`** runs last, as the agents' user, in the project's folder, at most `projectSetupLimitMs`, with
  `Path` and `Env` of §3.2. One that ended well runs again only when its content changes. One that failed is tried again
  at the next call, `projectSetupTriesMax` times for one content. One that a stop or a full disk ended has not failed.

## 7. Services

An ordinary program of the agents' user, one for each port, on `127.0.0.1` and `::1` only. **The project's address works as
it stands**: port, user, password and database are the project's.

- **Postgres:** the image's own. `initdb` with `C.UTF-8`, English full text search as in Docker's image, and `trust` for the
  loopback addresses, so every password works. Its data is in `data/` and its socket in `run/` of its folder (§3.1).
  `shared_buffers` is `postgresSharedBuffers`, and there are no parallel workers, since a container's `/dev/shm` has 64
  MB. The user of the address becomes a role with all rights, as in Docker's image, and the database is made. Both only
  when they are missing. Nothing is dropped or changed. Postgres cuts a name to 63 bytes, here as in an address; one that
  it would cut inside a character is refused in words.
- **Redis:** with `requirepass` when the address has a password, which goes in through standard input; its user gets all
  rights. Every write is in the append only file before its answer, and the system brings that file to the disk
  (`appendfsync no`). A second project with another password on the port gets a sentence.
- **Found by asking.** It is up when a connection as the project's user works, not when a pid file is there. Whether a
  server of a folder lives is a lock that the server and its children hold, since after a hard stop the number in a pid
  file belongs to somebody else. A Postgres or Redis that somebody else started on the port and that lets the project in
  is taken as it is. Anything else on the port is said, and left alone.
- **It outlives the program that starts it:** it has a session of its own.
- **Two projects with one address** share the server, as on one computer. When both name the same database, it is said.
- **Another version** than the Compose file's, or an extension that is not here: it starts, and it is said. A data folder of
  another major version stays as it is, and it is said.
- **The end:** `Stop` ends all within `projectServicesStopMs`. A server that waits for a slow disk then ends when the disk
  answers, and `Stop` says so. After a hard stop the database's own recovery brings it back.
- A new database is empty: the step is `made`, else `there`. Migrations are the agent's.

## 8. What stays open

- Every program in the container is of one user. So each reaches every database there, and an agent can change a tool that
  the next project uses. It could do both before.
- A server without a way to the internet gets no tools and packages; what is there already works.
- The managers' addresses in the project's own files (`.npmrc`, an index in `pyproject.toml`) are followed. A private
  registry needs a login that Lunafold does not have: the install fails in words.
- `.npmrc` and `.yarnrc.yml` never sync (state.md §10.3), so a server lacks the settings in them. An install that needs
  `legacy-peer-deps` fails there in words, and yarn from 2 on is left to the agent.

## 9. Numbers

They stand in config.md §9, in the rows of `project`. The code reads them in `app/internal/projectenv/machine/numbers.go`.

## 10. When a machine does it (`contract.ProjectReady`)

Only a machine does any of this, and only one whose runner is root and whose provider is not `local`. A computer has rules
of its own (§11): there no message waits, a database starts only as §11.7 says, and no `.lunafold/setup.sh` runs.

**The project of a session** is the git repository that holds its folder (values.md §1), else the folder itself. The
space's own folder is a project only when it is a repository. A project for which `Look` finds no unit, no service and no
`.lunafold/setup.sh` changes nothing at all: no wait, no line, no item, the `PATH` as before.

### 10.1 The wait

- **A message stays in the router's queue until its agent gets it** (D-789). The holder looks at the project first. When
  that takes less than `projectReadyShowMs`, nothing else is different: one `turn.started`, then the message. When it
  takes longer, `turn.started` goes out with `waits` in place of `promptId`, so that the owner's words and the button that
  stops stand in the chat, and `session.prompt` is acked. At the end of the wait the same event (its key and its `ts`)
  goes out once more with `promptId`: now the router takes the message out of its queue, and the agent gets it. The
  limit of a turn (`turnMaxDurationS`) counts from there.
- **A cut reply that goes on** (handoff.md §11): the same before the agent is started, since that agent can go on by
  itself. The turn that follows does not wait again, and neither does one after a crash of the agent on the same machine.
- **Only in a trusted folder.** The holder looks at the folder's trust (agents.md §3.9) once more. In a folder with
  something that nobody trusted nothing is made. A reply that moved there goes on without a wait, as before. Files can
  come in the wait: the work looks again (§10.4), and after a wait that the chat showed the holder does too. What is new
  gets the line that a moved reply gives it (agents.md §3.9 item 4), and the next message asks.
- **It ends** when the project is ready, when `projectReadyWaitMs` is over, when the owner stops the reply, or when the
  session leaves. The holder looks for the last two every `projectReadyPollMs`. The work itself goes on in every case: it
  belongs to the project, not to the session. It ends with the runner, and with a stop of the server (§10.2).
- **When the owner stops the reply in the wait,** it ends as `cancelled` and its message leaves the queue. The agent hears
  nothing of it. The router does the same when the holder goes away before it said so (modes.md §5.5). The first message
  of a session that was made here is the one exception: without a file nobody could go on with that session. So its agent
  gets the message, and `session/cancel` once its file holds it, at most `acpCancelWaitMs` later. A cut reply that waits
  ends too: nobody goes on with it.
- **A session that leaves in the wait** (a move, a stop of the server, a lost lease, a crash of the runner, no power) takes
  nothing along. Its agent gets nothing, the release says `needed: false`, and the next holder gets the message from the
  queue, once.
- **A new session has no file before its first message,** and no agent goes on with a session without one. When it
  leaves in the wait, the holder gives its agent the message, and `session/cancel` as soon as the file holds it. The
  file then ends with the agent's note that its reply was stopped, and no agent goes on with the message by itself: the
  owner can still take it out of the queue, change it or stop it (D-966). The next holder finds it in the file, waits
  for the project as with any message, and then asks its agent to go on (handoff.md §11 rule 7). When another agent goes
  on instead, the message goes to that one like any that waits (handoff.md §13, D-981). Where nobody could do
  that (the agent or the machine ended), the session ends with `session_not_found`, and "Try again" starts another one
  with the same words (files-api.md §10.7).
- **A basic agent** (agent-profiles.md §3) is no such case: its record is Lunafold's own and is there from the start. Its
  agent hears nothing of a message that is stopped or leaves in the wait. The one exception is the first message of a
  change of the agent that the owner stops: the conversation comes along with it, so the agent gets both, and then
  `session/cancel`.
- **The new session of a change of the agent** (handoff.md §13) leaves nothing in that case. Its agent hears nothing, and
  the router starts another one with the same message once there is a device for it. When the change has no message, the
  device waits for the project before it tells the agent to go on, and sends no `turn.started` until then. The time that
  a new agent has to answer stands still in both waits.
- **A stop of the server** (power.md §11) does not wait for a message that only waits for its project. The router takes the
  lease back at once (`lease.revoke`, `stop`, `now`), and the message goes to an agent after the next start. A cut reply
  that waits is one that runs there: the stop waits until it went on and ended (modes.md §8.1).
- **An agent that ends in the wait** is replaced by the next one, which gets the message.
- A failure of this part never fails a message or a start.

### 10.2 Once for a project

- One job for each project, whoever asks: a second session waits for the same one. At most `projectJobsMax` jobs run
  at the same time, and a second one only on a machine with `projectJobMemoryBytes` of memory for each. The others wait.
- **A long job holds nobody back twice.** A message waits until `projectReadyWaitMs` after the begin of the job. One that
  comes later goes to the agent at once, and the note (§10.6) says what still runs.
- **The files first.** A job begins with the newest files of the space. On a server that never had all of them it begins
  also when nothing is there yet to make ready, and the line names the files ("Its files, Node 22").
- **`Busy`** (§3) says yes while an agent of a session that does not wait works in the project, or a program has its
  working folder there, such as a dev server or a training that an agent left running. What a waiting agent had started
  before its first message is a part of that agent and does not count. Nor does an agent that got no message since it
  started: the sessions that come back together after a start would keep each other from the new packages. One that
  rests after a reply does count until its session gives the lease back (`leaseIdleReleaseMs`), since what it started
  can use the packages. The message of another session then goes to its agent with the old ones and without a line in
  the chat, and the note (§10.6) says that they are older than the project's files.
- **The second time costs nothing.** The runner keeps, for as long as it runs, what it found of a project that became
  ready: its needs, and size and time of the files that `Unit.Reads` names, of `.lunafold/setup.sh` and of the marks (§6).
  While all are the same and no step failed, only the services are asked whether they answer, and the hub whether it has
  everything (below). Files that change all the time are looked at `projectLooksMax` times for one message.
- **What failed** is tried again with the first message that comes `projectReadyWaitMs` later. That pause doubles with each
  further failure on the same files, up to `projectRetryMaxMs`: a registry that a server cannot reach does not hold every
  message back. It is not tried beside a reply, where the agent may install the same packages itself.
- After a start of the runner the first message of each project looks at everything again (§6: "leaves it"), and starts its
  databases. The runner ends them at its own stop, after its agents (`projectenv.Stop`), inside the stop's budget.
- **A stop of the server ends the jobs.** From the order `save` (power.md §10.3) no job begins, and those that run end: each
  program gets SIGTERM, and SIGKILL after `projectKillGraceMs`. The next job goes on from what they left (§6). A session
  that is still here waits on until it leaves, so no agent gets a message in a stop. With `back` the jobs begin again. The
  databases run until the runner ends. No stop asks about jobs or databases: they are Lunafold's own, and no programs that
  an agent left running (power.md §11.5).
- **Files that only another machine has** are said like a step that failed (§10.3), to the person and to the agent. A first
  copy goes whole or waits whole, and a session does not move without a part of its project (state.md §2.5, D-811), so a
  server has all of a project or nothing of it, but for three cases. The hub is full (`storage.full`): the newest changes
  stay on the machine where they were made. The project is the linked folder's own repository and something waits on
  another machine (`storage.waiting`): that can be one of its submodules. Or a cut reply came with `pendingPaths` in the
  project: its own session says so, and its agent hears the names with the reply (handoff.md §11 rule 8). A job asks the hub
  for the first two (`GET /v1/status`) while it works. A message that needs no job asks for them too, for
  `projectReadyShowMs` at most: a hub gets full long after the project was ready. No job brings such files, so none is
  tried again for them. Without an answer nothing is said.
- The programs get `oom_score_adj` `projectOomScoreAdj`, all but the databases: when memory runs out, an install ends, not
  the runner, an agent or a database.
- A machine does not stop for being idle while a job runs.

### 10.3 What the chat says

Two canonical `notice` events of the runner at most, for each wait (key in stream.md §8.4), and none when the wait took
less than `projectReadyShowMs`. `shop` is the name of the project's folder.

| When | `title` | `description` |
|---|---|---|
| the wait has lasted `projectReadyShowMs` | `Getting shop ready` | what the project needs: "Node 22, packages (npm), Postgres" |
| all is ready | `shop is ready` | "It took 41 s." |
| something failed | `shop is ready, but for one thing` ("but for 2 things") | the steps with their reason, at most `projectWordsMax` characters: "Postgres: not enough room ... The agent knows." Files that do not come are a step too: "Files: its files are still on the way to this server". So are those that only another machine has (§10.2): "Files: the hub is full, so the newest changes made on another machine can be missing here" |
| the message waits no longer, and the work goes on | `shop is still getting ready` | "It goes on beside the reply." |
| Stop, or the session leaves | nothing more | |

A failure is said once in a session for the same words, also when the wait was short. No push, no question, no warning.

### 10.4 The owner's yes

Making a project ready runs code from its folder: the install scripts of its packages, and `.lunafold/setup.sh`. So the
runner adds one item to what the machine lists for the folder (agents.md §3.9): group `setup`, named by the managers in the
order of the units, and `setup.sh` at the end when the project has one ("npm, uv, setup.sh"). Its digest is
`TrustDigest("setup", <the project's folder in the space>, "setup", <spaceId> + " " + <origin>)`. `<origin>` is the address of
the remote `origin` in `.git/config`, without a user and a password, "" without one.

- **It is listed only where the agent itself does not trust the folder.** With the agent's own trust, which came along
  from a computer, nothing is asked, also when the router holds a record of the folder without this item.
- **A new session asks for the whole of it.** Where the agent itself does not trust the folder, the runner makes the
  list when the newest files of the space are there, in a first copy too (stream.md §7.6, D-968). The files come one
  after the other there, and `.git/config`, which the digest reads, late: a yes to a part would not cover the rest.
- **It asks once for a project:** the digest has no list of packages, no script and no machine in it. A new lock file or
  another server asks nothing. Another repository in a folder of the same name asks again.
- It stands in the card that already asks for the folder and its values: one tap for all. The card names the script: "It
  installs its packages (npm) and runs its setup.sh."
- **A start is a yes to it** (jobs.md §13). The owner, or his agent for him, asked for a command in this project on this
  server. That command runs code of the same folder as the same user, in the same container, so there is nothing left to
  ask: the project's packages are installed and its `setup.sh` runs first, without this item. The tool says so
  (jobs.md §14). Nothing is written down for the folder, and the next session there asks as before.
- **What comes in the wait.** The job looks at the folder's trust once more when the files are there, before it runs
  anything of the project. When something is not trusted then, only the databases are made. The rest is said as not
  allowed yet, and the next message asks.
- A cut reply never waits for it. When the item was new there, the session goes back after that reply, as with values
  (agents.md §3.9 item 4), so that the next message asks.

### 10.5 The agent's `PATH`

An agent of a new session is started before its first message, so before the tools are there. Its `PATH` therefore names
places, not versions. In front of the `PATH` that it has today stand, in this order and only for what `Look` finds:

1. `<unit>/.venv/bin` of the project's folder, else of the only Python unit, whether it is there yet or not, but not when
   its path has a `:` in it;
2. for each tool of the units, managers first: `/run/lunafold/path/<project>/<tool>/bin` (`.bin` for pnpm, yarn and bun).
   `<project>` is the first 16 hex digits of SHA-256 of the project's path. `<tool>` is a link that the runner sets, when
   the tool is there, to the folder that holds the tool's own `bin`. It points to the whole tool, since a Python looks for
   its library beside its `bin`. Without a link the machine's own tool is found, later on the `PATH`.

`Result.Env` cannot be known before either. What depends on the version alone (pnpm's store) is set for both forms that
pnpm reads, and the rest is the same for every version. Both go through `SpawnOptions.ExtraEnv`, which every adapter reads.
The look reads files of the project only, fetches nothing and starts nothing. When it fails the `PATH` stays as it is. So it
does for an agent that starts in a folder with something that nobody trusted, as a moved reply can (§10.1): a `.venv` can
come with the repository, and its programs would be the first that the agent finds.
The agent's own program starts by its absolute path with the image's Node.

### 10.6 What the agent is told

- **`/run/lunafold/project.md`**, written by the runner as root (0644, in a folder that only root changes), replaced as a
  whole when a job begins, takes a step or ends. For each project since the runner's start: its folder; the tools with
  their versions; the packages and their folder; each database by its kind, its port and the name and file that its
  address stands in, never by a user or a database, and for a new one that it began empty and needs the project's own
  migrations; what still runs; what Lunafold could not do, and what to do about it (`NotDone`, `Other`); the names of
  missing values (`Missing`). Never a value. A name of the project stands in it
  only when it matches `[A-Za-z0-9._/-]{1,64}`, else the text goes without it.
- **`/etc/claude-code/CLAUDE.md`** in the image, at most 25 lines, which Claude Code reads in every session on that
  machine. It says that this is a server and names the file above, to be read before anything is installed or started. No
  admin rights and no Docker. The agent runs commands itself, and asks only for what only the person can do, in one line;
  a tool's sign-in goes by link and code, and never a password or key in the conversation. Servers bind to `127.0.0.1`.
  Commit here, the person pushes. What had to be installed by hand goes into `.lunafold/setup.sh`. The runner puts the
  sentence about a graphics card behind these words, and takes only that away again (machine.md §7.12).
- **Any other agent** gets the text of that file with its first message on the server: one block in front of the owner's
  words, marked as meant for the agent (D-983). It gets it once for each session of its own, and again when the text
  changed, as with a new card. The conversation has none of it: the page does not show it, and a handover does not take
  it along. An agent of the list, or a person's own, could make its title of these words, so its title does not count.

### 10.7 `.lunafold/setup.sh`

It syncs like any file of the project, so a server can change it. **Only a machine ever runs it** (§6). The router lets a
device change it, a web session only after a fresh step-up, and an app password never (state.md §10.4). No program of
Lunafold's runs it on a computer, and none may before a computer holds a server's change to it for the owner's review: a
file that an agent wrote on a server must not run where the owner's keys are.

## 11. On a person's own computer (`contract.ComputerReady`)

A computer that joins (state.md §13.8) gets the owner's tools and makes his projects ready, by itself: the Node, Python
or Go that a project asks for, the packages of exactly the lock file that another computer of his installed, the
Postgres and Redis that ran for a project there, and on a Mac his Homebrew tools. Every computer writes down what the
next one needs (§11.1, §11.2). Six promises hold for all of it:

1. **Never as an administrator.** No `sudo`, no password. Lunafold does not install Homebrew either.
2. **No lock file that none of his computers installed,** before he looked at it.
3. **Nothing that a server wrote decides what comes, or runs,** before he looked at it. An install reads a copy that
   nothing else can change, and each file in it that a package manager or a package reads has, byte for byte, what a
   computer of his wrote (§11.3).
4. **What is there stays,** until he says otherwise. Nothing is upgraded or removed, and no shell profile is changed. A
   database of his is never touched, running or closed, and neither is a container that he made.
5. **The disk's reserve stays free** (data.md §5.5), also while an install runs.
6. **It can be stopped at any moment,** and a stop leaves no half folder.

A Linux computer gets projects ready and has no list of system packages. A Windows PC does neither yet: the parts of §3
to §6 are not built for it. Lunafold brings no database program and no Docker to a computer, and runs no
`.lunafold/setup.sh` there: a database runs in the Docker or the Homebrew that is there (§11.7).

**What no rule here can promise:** the install script of a package runs as the person, as it did on the computer that
has the package. It can read what he can read.

### 11.1 The list of a computer

Four optional fields of its tool list, `config/devices/<deviceId>/manifest.json` (agents.md §5, state.md §13.7):

| Field | What it has | Read from |
|---|---|---|
| `homebrew` | `formulae` and `casks` that the owner asked for, and `taps`, without Homebrew's own | Homebrew's folder on a Mac |
| `runtimes` | the Node, Python, Bun and Rust in the home folder, each with its version and its manager | the managers' folders |
| `installed` | the lock files that this computer installed | §11.2 |
| `databases` | the databases of projects that ran in Docker, and each project's Supabase | Docker, when it runs |

- **Names, versions and sizes, never a command,** a path of the home folder or a setting. The forms are in `agents.json`
  and `contract.ToolingManifest.Clean`. The writer and the reader both leave out what has another form and what is past
  `computerListNamesMax` or `computerRecordsMax`. A name begins with a letter or a digit and has no slash, so it cannot
  be an option or another tap. The reader builds each command itself.
- **Where Homebrew is:** `/opt/homebrew`, on an Intel Mac `/usr/local`, when `bin/brew` is there. No login shell and no
  `PATH` is asked. A computer without Homebrew has no `homebrew`, and neither has any Linux computer or Windows PC.
- **It is read from files alone,** so no list starts `brew`. A formula is a folder in `Cellar` whose newest version has
  an `INSTALL_RECEIPT.json` with `installed_on_request`, which also names its tap. A cask is a folder in `Caskroom` with
  the same in `.metadata/INSTALL_RECEIPT.json`; a receipt that does not say it counts as asked for. A tap is a folder
  `Library/Taps/<user>/homebrew-<name>`, on an Intel Mac below `/usr/local/Homebrew`. What cannot be read is left out.
  `started: true` stands at `postgresql`, `postgresql@N`, `redis` or `valkey` when `~/Library/LaunchAgents` has
  `homebrew.mxcl.<formula>.plist` or `sh.brew.<formula>.plist`: Homebrew starts it at each sign-in. That is asked every
  `computerListMs`, since no folder of Homebrew changes with it.
- **A database** is `{spaceId, files, service, kind, at}`: its Compose files as paths in the space in Compose's order,
  at most `databaseFilesMax`; its name in them; `postgres`, `redis`, `mysql`, `mongodb` or `supabase`; and when it was
  seen running last. For `supabase` the file is the project's `supabase/config.toml`, and there is no `service`. Never a
  port, an address, a user, a password, the name of a database or a volume, nor a digest of the settings, which a
  password could be guessed from. A reader leaves out an entry whose kind it does not know.
- **It is seen, not guessed:** every `computerListMs`, only when Docker's socket answers, `docker container ls -aq` and
  one `docker container inspect` for all. A container counts when it ran, its image is in the table of §11.7, its
  settings have a port of its kind on this computer, and its files, by Compose's own labels, lie in a project of the
  owner that syncs. Supabase is known by the label `com.supabase.cli.workdir`, one note for all its containers. A
  container that Lunafold started has no files in its labels: they come from `state/ready.json`.
- **No note** when Compose was called in a way that its files do not tell, since the next computer would get another
  name, password or volume: its working folder is not that of the first file, it was told another environment file
  (`/dev/null` is one too, but for a start by Lunafold), or the name of the project is neither the folder's own nor
  stands in the file or in the `.env` beside it.
- **A note stays** `computerProjectDays` after `at`, so a `docker compose down` in the evening takes nothing away.
- **The runtimes:** `versions/node/` of nvm (`NVM_DIR`, else `~/.nvm`); `node-versions/` of fnm (`FNM_DIR`, else its
  folder in `~/.local/share` or `~/Library/Application Support`); `~/.volta/tools/image/node/`; uv's Pythons;
  `~/.bun/bin/bun` and each `~/.rustup/toolchains/*/bin/rustc`, which are asked with `--version` when their file
  changed.
- **When:** at the start, and every `computerListMs` when the time of one of these folders changed. Only what changed is
  read again. `bytes` are the sizes of the files, rounded up to a whole megabyte (1,000,000), so a small change is no
  news. The list goes up with the class's other changes (state.md §13.7).
- **The runtimes are not installed on the next computer:** a project gets its own (§11.4). They are there to be read.

### 11.2 The proof of an install

`installed` has one entry for each lock file whose packages lie on this computer's disk, as the manager's own record
shows. **Without a proof there is no entry.** The computer looks at each unit (§2) of the projects in its spaces,
whoever installed it, when the file that the manager writes last has changed, and neither it nor the lock file was
written in the last `computerInstallQuietMs`, so no install runs. It reads only, but for uv.

| Manager | What it keeps | It proves the lock file when |
|---|---|---|
| npm | `node_modules/.package-lock.json` | each package in it is in the lock file with the same `version`, `resolved` and `integrity`. One that is missing is `optional`, and it is for another system, or no package that is there names it, or its own install failed: npm takes it away again then and says nothing. That is so when it has an install script and npm wrote the lock file in the same install, at most `computerInstallQuietMs` before its record |
| pnpm | `node_modules/.pnpm/lock.yaml`, a copy of the lock file | both have the same bytes, and `node_modules/.modules.yaml` names all three kinds of packages as included |
| yarn 1 | `node_modules/.yarn-integrity` | its `lockfileEntries` are the patterns of `yarn.lock` with the same addresses and sums, and its `flags` are empty |
| uv | nothing about the lock file | `uv.lock` did not change on this disk after the newest package came, and uv says two things offline: `uv sync --check --frozen --inexact` ends with 0, and an install into an empty folder (`--dry-run`) would download nothing. So its own store has each archive by the sum of the lock file. The uv is Lunafold's or the owner's own; without one there is no proof |
| yarn 2 and later | `.yarn-state.yml`, without sums; its settings are in `.yarnrc.yml`, which never syncs (state.md §10.3) | never: no other computer could install it the same way |
| Bun | nothing; its dry run says the same for a whole folder and a broken one | never |
| pip, Poetry, Pipenv | no lock file, or nothing about it | never |
| Go | the packages are not in the project, and Go checks each against `go.sum` | none is needed: a build fetches them |

Both questions to uv have `--no-install-local --no-python-downloads --no-config`, and `--index=` for each registry that
the lock file names, since uv finds an archive in its store only by a registry that it was told.

**No proof either:**

- an install without the development packages, of one part of a workspace, or from another lock file;
- a `node_modules` in which another manager wrote later;
- packages that came with the files: the index has a file in their folder;
- a server wrote a file that an install reads (`Unit.Reads`, §6), and it came to this disk after the install;
- packages that Lunafold installed here without the project's own part (§11.3). Those of a whole install of its own
  count as the owner's.

The fields: `lock` is the path in the space, `sha256` that of its bytes, `at` the time of the file that the manager
wrote last. `reads` is the SHA-256 of one line for each other file of `Unit.Reads`, by name: the name below the unit's
folder, a blank, the SHA-256 of what an install reads of it (§6) or `-` when it is not there, a line feed. `runtime` is
the Python of the `.venv`, for the others this computer's Node. `system` is this computer's, such as `darwin/arm64`.
`noScripts` is there and true when the owner switched the install scripts of packages off: with `ignore-scripts` in an
`.npmrc`, or when pnpm notes that it did not build some. `bytes` is the size of the `node_modules` folders or the
`.venv`.

**`seq`** is a commit after which no file that a server wrote was here at the install: the newest commit that this
computer had applied, or, when files of a server came to this disk after `at`, one less than the oldest of these. After
a whole install by Lunafold it is at most the commit whose files that install had.

**An entry stays** while its lock file is there, also when that has other bytes now, as after a switch of the branch,
until the next proof at the same path. Past `computerRecordsMax` the oldest installs go.

### 11.3 What may be installed by itself

A lock file pins packages and nothing else. What an install does is also decided by the project's other files: the
settings of its manager, patches, its own `preinstall`, `install`, `postinstall` and `prepare`, a `.pnpmfile.cjs`, and
each file that one of these calls. No list of names can have them all. So an install never works in the project's
folder. It works in a copy, and the daemon decides by the bytes of that copy.

**Whose bytes a file has.** The index has the writer of each entry (`deviceId`) and its commit (`version`), and for
bytes that the writer only moved, copied or touched also the device that made them (`bytesFrom`, state.md §3). A file is
**a server's** when one of the two is no computer of the owner: a server, an app password, the web app, or a device that
nobody knows. A change that he pulled with git on a computer is that computer's. No clock is compared. A version that
waits for his review is not on the disk and does not count. Names are compared as a disk does it: most Macs open a
server's `PNPM-WORKSPACE.YAML` as `pnpm-workspace.yaml`.

**The copy** is `~/.lunafold/ready/<random>/<name of the project's folder>`, for the person alone. The daemon makes it
of the index's entries: each file gets the entry's name as this disk has it, and must have the entry's bytes, or the
install waits for the next look. A file that never syncs, such as `.npmrc`, is this computer's own and comes from the
project's folder. The copy has an empty `.git`, so that a program in it finds no repository above it. There are two
kinds:

| | What it has | What runs |
|---|---|---|
| **The packages alone** | the files that the install reads, and no other. Each `package.json` keeps the fields that name packages and loses all scripts. What a package of the workspace gives as a program is an empty file, for its link | the packages' own install scripts |
| **The whole install** | every file of the project that the index has, but for `node_modules`, `.venv` and files over `computerCopyFileMaxBytes` | the manager's own command, with the project's own scripts |

**The packages come by themselves** when all of these are true:

1. An entry (§11.2) of another computer has the path, the `sha256` and the manager of the lock file, and the index was
   read up to its `seq` at least. Of several computers one is enough.
2. No file that the install reads is a link. A project whose folder is a link, or lies behind one, is left out here and
   in §11.1: the index has its files under other names.
3. No server changed one of them after `seq`. In a Node unit a server may have changed fields that no install reads:
   then the files still have the entry's `reads`. That is not enough for a version in `volta`, which `reads` leaves out,
   or for a file that never syncs.
4. A lock file that a server wrote before that install counts only on the entry's `system`: on another one the install
   takes packages that no computer of the owner had.
5. Each package has its checksum in the lock file, and for uv an archive that is ready (a wheel). A git address has
   none, and what must be built takes its tools from the registry as it is today.
6. For the packages alone: none of them is a folder, an archive or a patch of the project. uv leaves those out.

**The whole install runs by itself** when 1 to 5 are true and no file of the project was changed by a server after
`seq`. **Else the project waits,** and one line says for what (§11.6). While the index or the lists of the other
computers are still on their way, nothing is said.

**The owner's yes** (§11.6) is for the bytes that he was shown: the SHA-256 of what each install of the project reads,
its own scripts as they stand, and the name, bytes and mode of each file that a server wrote. It allows the whole
install of exactly these, also in place of packages that are there, and the copy is asked again before anything runs. It
is forgotten once the project is ready.

**A folder that is there** is one of these, by the manager's own record:

| It is | What happens |
|---|---|
| good, or nobody can say (Bun, pip) | nothing: it is ready |
| the same, and Lunafold left the project's own part out | the whole install runs in its place once it may, else that part waits |
| older than the lock file, or an install that did not end | it waits. While its owner's own install runs, nothing is said: so long as something was put into the folder in the last `computerInstallQuietMs` |
| gone, and was here once | it waits: the owner deleted it |
| with a file in it that a server wrote, or a link that a server made | it waits |
| a link of the owner's own | nothing: it is ready |

### 11.4 The same code as on a server

`projectenv.Make` does the work here too, by §2 to §6. `Machine.Computer` is the one option that makes the difference;
it is nil on a server.

| | On a server | With `Machine.Computer` |
|---|---|---|
| programs run | as the agents' user | as the person, each in a session of its own, so that none can ask at a terminal. The first `sudo` on their `PATH` only fails, since Touch ID asks without a terminal |
| what they see | §3 | `HOME`, `LANG`, the proxies, and the person's `PATH` without the folders that sync and without relative ones, with Homebrew's programs at its end; no `LUNAFOLD_*` and no key of an agent |
| `<LUNAFOLD_DATA>` | the volume | `~/.lunafold`; `node_modules/` and `.venv/` are in the project |
| stores and caches | in `tools/cache/`, emptied when room lacks | the managers' own, so that the person's own `pnpm install` goes on with the same folder; never emptied |
| uv | the image's | `projectUv`, fetched from its maker's release and checked with the SHA-256 in the code |
| services | §7 | never by `Make`; the daemon starts them by §11.7 |
| `setup.sh` | yes | never |
| which packages | every unit's | `Computer.Packages` says it once for each unit, and makes the copy: the packages alone or the whole install, and their size |
| where an install works | in the project | in the copy, and nothing of Lunafold asks git about the project |
| the command | §5, without the scripts of the project | what the owner would type: `npm ci`, `pnpm install --frozen-lockfile`, `yarn install --frozen-lockfile`, `uv sync --frozen`, and after his yes those of the other managers |
| Go | `go mod download` | the tool alone |
| a folder that is there | §6 | makes way only after the owner's yes, and only when it is still the one that he was asked about. The yes is for the folders in a workspace's packages too |

- **Into the project** come whole folders, each with one rename: first those of a workspace's packages, the unit's own
  last. When one cannot move, those before it go back. When the project is on another disk, the folder is copied beside
  its place first, under a name that never syncs (`.lunafold-tmp-…`, state.md §10.2). What the project's own scripts
  made elsewhere in the copy, such as a client from a schema, comes along where the project has nothing of that name.
  What they changed in its files stays behind.
- **A project's manager** (pnpm, Yarn, Bun, Poetry, Pipenv) comes only when its packages may come, or are there and no
  server wrote a file that their install reads.
- **`noScripts` of the entry** switches the packages' install scripts off here too.
- **uv** makes the `.venv` with `--relocatable`. What lies in the project itself comes with the whole install alone; the
  tools to build it are none that is newer than the entry's `at` (`UV_EXCLUDE_NEWER`).
- **When the project's own part fails,** the packages come without it, and a line says so. It is tried again when a file
  that the install reads changed, or after the owner's yes.
- **A version that no file names** is the newest release of the entry's `runtime`: its major version of Node, its minor
  version of Python.
- **A Mac without Apple's command line tools** has a `git`, a `python3` and a `cc` that only open a window. So while
  `xcode-select -p` finds none, programs get `DEVELOPER_DIR=/var/empty/lunafold`: those three then fail at once, in
  words. A package that has to be built fails with the line of §11.6, and is tried again once the tools are there.
- **The `PATH` of an agent that Lunafold starts here** gets the places of §10.5 in front, below
  `~/.lunafold/tools/path/`, for a project that this section makes ready, and Homebrew's programs at its end. A `.venv`
  is one of these places only when it is a folder and no file in it came with the project's files. No message waits.
  Relative entries of the person's own `PATH` stay in the agent's, as he has them. His terminals stay as they are:
  `lunafold back` shows the line for them.

### 11.5 On a computer that joined

- **Which computer.** One whose state was made at a router that had work already (`back.json` went from `new` to
  `coming`, state.md §13.8). Then `state/ready.json` begins. A computer without that file, as each one from before, only
  writes its list. `getReady: false` in config.json switches the installs off: `lunafold back --off` writes it and
  `lunafold back --on` takes it away.
- **Which projects.** Those with a session or a change of a file within `computerProjectDays` (git writes the files in
  `.git` at any time, so they do not count), the one used last first, as soon as all their files are here. A project in which
  a command of another computer waits (jobs.md §13.4) counts as used now, and the files that this command needs are enough.
- **What for.** The lists of all other computers are read together, those of removed ones too. Of two entries that allow
  the same, the one with `runtime` counts, then the newer one.
- **The environment files stay on the other computer** (values.md §4), and no copy has any. An install that wants a
  value of one fails, with its line.
- **What the project needs beside its packages** is said, when it is not here: Rust, Ruby, PHP or Java. When one of the
  lists of Homebrew brings it, it comes from there. Its databases are §11.7.

**The order.** Homebrew's `git` when git is not here; the project used last; its tools of Homebrew (`rust` and `rustup`
for Rust, `ruby`, `php` and `composer`, `openjdk`, `maven` and `gradle`, `postgresql`, `redis`, each also with an
`@version`); the other projects; the other formulae; the casks. A database is one of the installs of Homebrew's line:
those of the project used last come after its tools of Homebrew, those of the other projects before the other formulae.
One install at a time, on a computer with `computerInstallsCpus` processors or more and `computerInstallsMemory` or more
`computerInstallsMax`: then one of them is a project's and one is Homebrew's. npm tools (agents.md §5.1) take their turn
in the same line. All but the project used last run behind what the person does: `taskpolicy -b` on a Mac, `nice` on
Linux.

**A look** finds what is left. It comes every `computerLookMs` while files or lists are on their way, after each
install, when somebody asks with `lunafold back` (at most one in `computerLookMs`), after a change of the index, of a
list, of Homebrew's folder, of Apple's tools, of the room that something waits for, or of an environment file or Docker
while a database waits for it (at most one in `computerInstallQuietMs`), and else every `deviceStatusIdleIntervalMs`.

**Room.** An install needs its size on the other computer times `computerInstallRoomPercent`, or
`projectPackagesRoomBytes` when nobody knows it, beside the reserve. The free room is looked at every
`projectRoomCheckMs` while it runs. At the reserve it is ended and taken away. It waits, and goes on by itself once
there is room to begin. One that the room ended again in the middle waits for twice as much.

**A stop** (the daemon's end, `getReady: false`, the room) ends the program's process group: SIGTERM, then SIGKILL after
`projectKillGraceMs`. The project has nothing of it, since an install works in its copy. The copy is deleted, and
`~/.lunafold/ready/` is emptied at each start.

**A failure** is tried again after the hours of `npmRetryHours`, when a file that the install reads changed, and at once
after the owner's Enter. A program that sat still for `projectIdleMs` is ended, and the other projects of its manager
wait for the first of those hours too: it may have waited for the network, or for a question that nobody sees.

**Homebrew.** Once `bin/brew` is there, and Apple's tools are, Lunafold installs what is missing, one name at a time:

- `<brew> install --formula <name>`, `<brew> install --cask <name>`. With `HOMEBREW_NO_AUTO_UPDATE`,
  `HOMEBREW_NO_INSTALL_UPGRADE`, `HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK`, `HOMEBREW_NO_INSTALL_CLEANUP`,
  `HOMEBREW_NO_AUTOREMOVE`, `HOMEBREW_NO_ASK`, `HOMEBREW_NO_ENV_HINTS` and `HOMEBREW_NO_ANALYTICS` set to 1, no standard
  input, at most `homebrewInstallTimeoutMs`, and ended after `homebrewIdleMs` without a sign of work. The version is the
  one that Homebrew has today, and a version that is here stays.
- **Before each,** `<brew> install --dry-run` with the same words. When it says `Would upgrade`, nothing is installed:
  `HOMEBREW_NO_INSTALL_UPGRADE` holds for the tool alone and not for what it needs. When it says that something would be
  built from source, there is no finished build for this Mac, and the build can take hours. Both get a line.
- **Before a cask** it asks `<brew> info --json=v2 --cask`: only one that has an `app`, a `binary` or a `font`, and
  nothing beside that but `zap`, `uninstall`, manual pages and completions, is a plain app. One with a `pkg`, an
  installer or a script of its own wants the Mac's password, so it gets a line. So does one that needs another cask, and
  one that goes to a folder which is not the person's to write to. An app that is there already without Homebrew counts
  as here.
- **From another tap** nothing is installed: its formulae are code that nobody at Homebrew looked at. It gets a line.
- An agent that its maker installs is left out, by the commands and packages of its profile. A tool that was here and
  that the owner removed does not come back. A formula whose program he has from elsewhere on his `PATH`, such as a
  `node` of nvm, counts as here: Homebrew's could take its place in his terminal. One of macOS itself does not count.
- While Homebrew says that another of its programs is at work, Lunafold asks again after `computerInstallQuietMs`. When
  two tools in a row fail with the same words, the others wait for the first hour of `npmRetryHours`.

**Without Homebrew** there is one line with the command of Homebrew's own page, as it stands there. Once `bin/brew` is
there, the rest goes on by itself at the next look.

### 11.6 What the screens say

`Tools` counts Homebrew's tools beside the npm ones: those that are here, of those that come. An app that Homebrew was
not asked about yet counts among them until it is known to want the password. `Projects ready` counts the projects of
§11.5 that have at least one unit or a database: here is one whose every unit has its tools, its packages and its own
part, whose databases count as §11.7 says, and that lacks nothing else. `RestoreReport.ready` has the same count, and
`cannot` is true while there is a line of the table below. Everything is back once nothing of this comes by itself any
more; with such a line it is "everything that can come". In the page the counts are "4 of 6 projects ready" once all
projects are here.

Each line has one fix, and names the log where there is one. Nothing of it is a question, a warning or a push. The words
are in `app/internal/runtime/restore/notes.go`.

| When | Line | Its fix |
|---|---|---|
| no computer proved the lock file | `shop: its packages wait for your look. None of your computers is known to have installed exactly these.` | `lunafold back --look` |
| a server changed a file that decides | `shop: its packages wait for your look. package.json decides what an install does, and a server changed it.` | `lunafold back --look` |
| a package has no checksum | `shop: its packages wait for your look. yarn.lock has one without a checksum, so nobody can say that it is still the same.` | `lunafold back --look` |
| the packages are here, the own part waits | `shop: almost ready. The last step of its install runs code that an agent may have changed on a server, so it waits for your Enter.` | `lunafold back --look` |
| they were deleted | `shop: its packages were here and are gone. They come back when you say so.` | `lunafold back --look` |
| older than the lock file, or half | `shop: its packages are older than its files.` | `lunafold back --look` |
| an install failed | `shop: npm could not install its packages (it said "..."). The log: ~/.lunafold/logs/project/packages.log` | `lunafold back --look` |
| its own scripts failed | `shop: its packages are here, but its own install scripts failed (it said "..."). The log: ...` | `lunafold back --look` |
| the registry wants a sign-in (401, 403) | `shop: some of its packages are private. Sign in where they come from.` | `npm login --registry=https://<host>/`, when that host is in the lock file |
| a tool did not come | `shop: Node 22 did not come (...). It is tried again by itself.` | |
| no room | `shop: not enough room (...). It goes on when there is room.` | |
| a package has to be built, without Apple's tools | `shop: a package needs Apple's command line tools.` | `xcode-select --install` |
| it needs more | `shop: it also needs Ruby, which Lunafold does not bring to a computer.` | |
| Docker is not here, or closed | `shop: its Postgres starts by itself once Docker runs here. See it: lunafold back` | `open -a Docker` when Docker Desktop is here; on a Mac with Homebrew and without any Docker `brew install --cask docker-desktop && open -a Docker`, unless Homebrew's own lines have it; else none |
| this person may not use Docker; it has no Compose; the `.env` is not here | `... once you may use Docker here.` `... once Docker Compose is here.` `... once its .env is here.` | |
| the Compose file asks for more | `shop: its Postgres waits for you, since compose.yaml also mounts something from this computer.` | `Look at it first, then: cd ~/dev/shop && docker compose up -d db` |
| its container or its volume is here | `shop: its Postgres waits for you, since one is here already and does not run.` | `cd ~/dev/shop && docker compose up -d db` |
| another project has its name | `shop: its Postgres waits for you, since another project uses its name here.` | |
| Compose cannot read the file | `shop: its Postgres waits for you, since Docker cannot read compose.yaml.` | `To see it: cd ~/dev/shop && docker compose config -q`, which starts nothing |
| no file has its password | `shop: its Postgres waits for you, since its password is not here.` | |
| a kind that Lunafold does not start | `shop: its Supabase waits for you.` and, when Docker does not run, ` Start Docker first.` | `cd ~/dev/shop && supabase start`; `npx supabase start` when it is among the project's packages; else, when the program is not here and Homebrew's list has it, `brew install supabase/tap/supabase && ` in front. MySQL and MongoDB: `cd ~/dev/shop && docker compose up -d db` |
| its port is not free | `blog: its Postgres wants port 5432, which your own Postgres has here.` `... which another program has here.` | |
| its image did not come | `shop: its Postgres did not come (Docker said "..."). It is tried again by itself.` From the second time without the last sentence | from the second time `To see it: cd ~/dev/shop && docker compose up -d db` |
| it began and ended, or runs and says nothing | `shop: its Postgres did not start.` `shop: its Postgres does not answer.` | `To see it: cd ~/dev/shop && docker compose logs db` |
| Docker did not start it, or the start was interrupted | `shop: its Postgres did not start (Docker said "...").`, without the brackets when it was interrupted | `To see it: cd ~/dev/shop && docker compose up -d db` |
| no computer noted it, and nobody answers | `shop: it needs Postgres on port 5432, and nothing answers there.` | `cd ~/dev/shop && docker compose up -d db` when its Compose file has one |
| a formula did not start | `postgresql@17 did not start (Homebrew said "...").` | `brew services start postgresql@17` |
| no Homebrew | `38 of your tools come from Homebrew, which is not here.` | `/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"` |
| formulae or casks failed | `2 tools did not install. The log: ~/.lunafold/logs/project/homebrew.log` | `brew install jq ripgrep` |
| no finished build | `2 tools are not built for this Mac. Homebrew would build them here, which can take hours.` | `brew install jq ripgrep` |
| casks want the password | `2 apps want your Mac's password.` | `brew install --cask temurin zoom` |
| from another tap, and no line above has its install in front | `terraform comes from its maker, not from Homebrew.` | `brew install hashicorp/tap/terraform` |

- **Homebrew has at most one line of each kind,** with all its names in one command. Of more than two projects with the
  same line only their number is told, with the fix that they share, else `lunafold back --look`. The live screen of
  `lunafold back --watch` has at most three of these lines.
- **What a Compose file asks for** is one of: `also mounts something from this computer`, `builds its own image`, `uses
  an image that Lunafold does not know`, `gives it more rights`, `runs it with its own command`, `takes in another
  file`, `was changed on a server`, `has a setting that Lunafold does not know`. The file stands there by its own name.
- **A command never starts a server's file without a word.** Before each line whose command starts something from the
  project's files, these are asked as in step 4 of §11.7. When a server wrote one, the line is `shop: its Postgres waits
  for you, since compose.yaml was changed on a server.`, with `Look at it first, then: ` and the command of its kind,
  for Supabase too. While the index is not read, there is no such line.
- **A database's command** goes to the folder of the first Compose file, with `~` for the home folder and quotes where a
  shell needs them. `-f` is left out only for one file with one of the four names that Compose finds by itself. Two
  kinds of one project with the same line are `Postgres and Redis`. A project whose databases stop at different steps
  has one line, that of the first step of §11.7; `--look` lists each. No line has a password, a user or the name of a
  database, and nothing of a database's own log is ever quoted: it can have a password in it.
- **Quiet lines** come after the others. They wait for nobody, are not counted, and change no state; the page does not
  get them. `blog and shop use the same port. One of them can run at a time.` with `To change over: cd ~/dev/shop &&
  docker compose stop db && cd ~/dev/blog && docker compose up -d db`. And for `computerProjectDays` after the start, of
  a Postgres and of a Redis, `The database of shop started empty. Run its migrations, or bring the data from your other
  computer.`, of a formula `postgresql@18 started empty. Bring its data from your other computer if you need it.` Two
  projects are named, more are counted.
- **A fix is a command that can be copied:** `To see it: `, `To fix it: ` or, for one more tool, `To have it here too: `
  stands before it, for a database also `Look at it first, then: ` or `To change over: `, on its own line, nothing
  behind it, and it is never cut. Words of a program stand in quotation marks, at most `projectWordsMax` characters. A
  letter that no screen shows is written out (`<U+200B>`).
- **What runs now** has a line too: `Now: npm installs shop, 12 minutes.` Below it stands `To stop it: lunafold back
  --off`.
- **The line for a terminal** stands under the last project once its tools are here and the person's `PATH` finds none
  that fits: `For Node 22 of shop in this window, paste:` and `export PATH='...':"$PATH"`. In the folder of another
  project it is that one's.
- **After everything was back** `lunafold back` still says the lines that are left. `lunafold status` says how many: `1
  thing waits for you: lunafold back`.

**`lunafold back --look`** shows one thing after the other: why it waits or failed, the command, the own scripts as they
stand, where the packages come from when that is not the usual registry, and the names of the files that a server
changed, at most `projectNamesShownMax` and how many more, those that the install reads first. Enter runs it, `s` and
Enter goes on to the next one, `n` and Enter means "not on this computer", and Ctrl+C ends. What he does not want here
is not said again until something of it changes. His `n` also ends, for good, each database of that project that did not
start yet, or the start of that formula (§11.7): a Docker that he opens later changes nothing. When one of the project's
files changed since it was shown, nothing runs, and it is shown again. A command that wants a password, or that Lunafold
does not run, is only shown (`Run it yourself:`). In `lunafold back --watch` Enter opens the last session, as before.
Without a terminal `--look` only lists.

### 11.7 The databases of a project

On a computer that joined, the Postgres and the Redis that ran for a project on another computer of the owner start by
themselves: the way they ran there, once, empty, and for this computer alone. Of what ran in another way (Supabase,
MySQL, MongoDB, a Compose file that asks for more than a database) the owner gets one line with one command. Lunafold
opens, installs and updates no Docker, signs in at no database, brings no data along and runs no migrations. The other
programs of a Compose file are not said: his own `docker compose up -d` brings them.

**The yes** is the join, as for packages: he ran exactly this himself. No second question is asked.

**When.** New wishes are written only while the computer comes back: until one look had the lists of all computers and
every file of the projects in use, for at most `computerProjectDays` after the join, and never once `back.json` is
`done`. A session that cannot come does not hold that time open. In it each look writes one into `state/ready.json` for
each noted database of a project in use, whatever its kind, and not everything is back before a look had the lists. A
wish can wait for days, for Docker or for a `.env`. Once its database was up here, it is over for good: what the owner
stops or removes stays so, and nothing is said. A project that comes later starts nothing by itself.

**The way.** For each wish of a project in use, the one used last first. MySQL, MongoDB and Supabase have step 3 alone:
their container runs, or there is a line.

1. **The `.env`.** Another computer has one beside the first Compose file (`GET /v1/values`, values.md §10.5): it waits
   while that file is not on this disk, and while this one lacks a name of the other's that a file of the note has or
   that begins with `POSTGRES_`. With `${POSTGRES_PASSWORD:-postgres}` a database that starts earlier keeps the wrong
   password for good. No other file holds it up. Without an answer of the hub nothing starts in that look, and no line
   says so.
2. **Docker:** the first program of the `PATH`, else of its usual places. `docker context inspect` names its address,
   and only `unix://` is this computer. Each call after that has the address in `DOCKER_HOST`: a context that changes
   meanwhile sends none to another machine. `GET /_ping` over that socket says whether it runs: a socket that may not be
   opened is one line, every other failure is "does not run". Compose is asked for only when it runs, and is missing
   only when two looks say so: Docker's first start brings it, and changes the address. So each look asks anew.
3. **Its own container is here,** found by the folder and the service, whoever started it. It answers: it is up. It does
   not run, or says nothing for `projectServiceStartMs` after its start: a line.
4. **Compose reads** what Lunafold looked at first. Each file of the note is a plain file of the project, behind no
   link, that the index has and that no server wrote (§11.3). Its text is UTF-8 and has, outside of its comments, no
   `include`, `extends` or `label_file`, nor what could hide one from a search: a line end that is neither LF nor CR LF,
   a byte order mark in the middle, a key with `\x` or `\u` in it, an alias or a `?` for a key, a tag that begins with
   `!!`, `!name!` or `!<`, a `%TAG` line. Else a line, and nothing is read. Then `docker compose --profile '*'
   --project-directory <folder> -f <file> ... config --format json`, without git and OCI includes, with `HOME`, `PATH`
   and `DOCKER_HOST` alone in its environment, at most `databaseReadMs`. `<folder>` is always that of the first file, as
   Compose itself has it. One that ran out of time is asked again at the next looks, `databaseReadTries` times in all.
   Nothing that Compose says there is shown, kept or logged: its errors have values of the `.env` in them.

   An environment file (`env_file`) is named before it is opened: `--no-env-resolution` does that from Compose 5 on, and
   with an older one such a file is a line. Each one that any service names is a plain file of at most
   `jsonBodyMaxBytes`, since Compose opens them all. Those of the database, and of all services when one of its
   variables has no value of its own (`- POSTGRES_PASSWORD`), are asked like the files of the note, but one that never
   syncs is this computer's own, and one that is not here is no fault. Then the call without that option has their
   values too.

5. **Lunafold checks** the answer by the table below. What does not pass gets a line, never half of a start. A service
   that is gone from the files, or has no port on this computer any more, ends the wish without a line.
6. **The port.** Another project in use has it here, by its wish or in a container, running or not: this wish is over,
   and a quiet line says how to change over. It is the usual port of a kind that the owner has here himself, running or
   not: a line. Which kinds were here is written down once, before anything is installed. What another installer brought
   since then, and what Homebrew runs as a service without Lunafold, is looked for in each look and once more before
   each start. Any other container has the port in its settings, or somebody answers: a line.
7. **Its names.** Its container or its volume is here: that is the owner's, so a line. A container of its project's name
   from another folder, one of its container's name that is not its own, or a volume that Compose made for another
   project: a line without a command, since `up` could make the other project's container anew.
8. **The image** is fetched when it is not here, for at most `homebrewInstallTimeoutMs` and with `databaseRoomBytes` of
   room. It is tried again after the hours of `npmRetryHours`; an end because Docker closed is no failure. No sign of
   work is asked for: Docker's own program does it, and the one that waits for it looks idle.
9. **Steps 3, 6 and 7 once more,** and the files of step 4: he may have started his own meanwhile, or changed one.
10. **The start.** `begun` is on the disk before it. When it cannot be written, nothing starts, and no database is tried
    again for `computerInstallQuietMs`, as when another program has Homebrew's lock. `docker compose --project-directory
    <folder> --env-file /dev/null -f - up -d --no-deps --no-build --pull never --no-recreate <service>` with Lunafold's
    description on the standard input. Without `--env-file /dev/null` a name in the `.env` would win over the one that
    was checked, and without `--no-recreate` a container that he made in the last second would be made anew. There is
    one try. When it ends with an error, the container never ran and the description has `::1`, that container is
    removed by its ID, which Docker refuses for one that runs, and the same goes out once more without that address:
    some systems do not have it.
11. **The answer,** by the server's first bytes, at most `projectServiceStartMs`: a port that takes a connection proves
    nothing, since Docker's proxy does that while the database still starts. Then the container's state decides. When it
    ended or was restarted, it is stopped by its ID, only when this start made it, and there is a line: its log stays.
    When it runs, nothing is stopped, the line says that it does not answer, and each look asks again.

A stop of the daemon or of Docker after `begun` leaves one of three: the container answers, and it is up; it is there
and does not run, and the line has the command that starts it, not its log, which says nothing of that; or there is
none, and the steps begin again.

**Programs** run by §11.4, with the folder of Docker's real program first on the `PATH`, where its helpers lie. The log
`databases.log` has only the calls that change something: `pull`, `up`, the removal and the stop by an ID, and `brew
services start`.

**What Compose gets.** Compose's own answer says what the project's file means. Lunafold makes a small description of it,
with nothing but the following, and the file itself is never started. Each rule says what may pass.

| | Postgres | Redis |
|---|---|---|
| Images, of Docker's own library or exactly these | `postgres`, `pgvector/pgvector`, `postgis/postgis`, `timescale/timescaledb` | `redis`, `valkey/valkey` |
| Port in the container | 5432 | 6379 |
| Variables | `POSTGRES_USER` and `POSTGRES_DB`: 1 to 63 letters, digits, `_` and `-`, no `-` first. `POSTGRES_PASSWORD`: any without `'` and control characters. `POSTGRES_HOST_AUTH_METHOD`: `trust`, `scram-sha-256`, `md5` or `password`. `PGDATA`: below `/var/lib/postgresql`. The settings of the first start (below) | none |
| Its own program in `command` | `postgres` | `redis-server`, `valkey-server` |
| Options in `command` | as `-c x=y` or `--x=y`: `max_connections`, `shared_buffers`, `work_mem`, `maintenance_work_mem`, `effective_cache_size`, `statement_timeout`, `shared_preload_libraries`, `auto_explain.*`, `fsync`, `full_page_writes`, `synchronous_commit`, `wal_level`, `max_wal_size`, `max_wal_senders`, `max_replication_slots`, `log_statement`, `log_min_duration_statement`, `timezone` | as `--x y`: `requirepass`, `appendonly`, `appendfsync`, `save`, `maxmemory`, `maxmemory-policy`, `databases`, `loglevel`, `port` |

Noted, and only a line: `redis/redis-stack` and `redis/redis-stack-server` (Redis); `mysql` and `mariadb` (3306); `mongo`
and `mongodb/mongodb-community-server` (27017).

- **Taken over:** `image`, `command`, `container_name`, `environment` (the names above), `ports` (the one of its kind,
  from 1024 up), `volumes` with a name, `restart`, `user`, `shm_size`, `platform`, and the project's `name`. Their
  values are letters, digits and `_ . : / -`, of an image also `@`.
- **It listens on this computer alone:** on `127.0.0.1`, and on `::1` where there is one, whatever the file says. The
  owner's own `docker compose up -d` later brings the file's form back, and the rows stay.
- **The password** has no `'` and no control character, since the start script of an old image puts it into a text for a
  program that can start a shell.
- **The settings of the first start** go in, since that start writes them into the volume, where the owner's own `up`
  changes nothing any more: `TZ`, `LANG`, `LC_ALL`, `LC_COLLATE`, `LC_CTYPE`, `LC_MESSAGES`, `LC_MONETARY`,
  `LC_NUMERIC`, `LC_TIME`, and for TimescaleDB `TIMESCALEDB_TELEMETRY`, `NO_TS_TUNE`, `TS_TUNE_MEMORY`,
  `TS_TUNE_NUM_CPUS`, `TS_TUNE_MAX_CONNS` and `TS_TUNE_MAX_BG_WORKERS`. Their values are letters, digits and `_ . :
  / @ + -`, with no sign but `_` in front.
- **An option's name** is read as Postgres reads it: in small letters, `-` as `_`. Its value has letters, digits and `_
  . , : % + -`, that of `requirepass` anything but a line end. A word that begins with `-` is a name, never a value.
- **Left out without a word,** since his own `up` brings them back: `networks`, `healthcheck`, `expose`, `labels`,
  `depends_on`, `profiles`, `logging`, `hostname`, `stop_grace_period`, `stop_signal`, `pull_policy`, `deploy`,
  `mem_limit`, `cpus`, and every other variable. What is null or empty is passed over.
- **Everything else is a line,** also a key that nobody knows yet: a folder or a file of the computer as a volume, a
  volume with options, labels or `external` (`driver: local` alone is the usual one), `build`, `entrypoint`,
  `network_mode`, `privileged`, `devices`, `cap_add`, `security_opt`, `secrets`, `configs`, `extra_hosts`, `provider`,
  `post_start`; the variables `POSTGRES_INITDB_ARGS`, `POSTGRES_INITDB_WALDIR`, `POSTGRES_..._FILE` and
  `VALKEY_EXTRA_FLAGS`; and a Postgres with neither a password nor `trust`.
- **Why labels of a volume are a line:** Compose keeps a digest of a volume's name, driver, options and labels on the
  volume. With others in his file the owner's own `up` would ask to delete the volume and make it anew.
- **A service without a port on the computer** is no database here, and nothing is said.

**What a project of a stranger can reach:** one image of the table, on this computer alone, with a new volume, and only
where a computer of the owner noted that this service of this file ran there and no server wrote the file, nor an
environment file of that service. No folder, no other container, no name that another project has here and no port of
another program. The rules for names, values and options are strict because a container reaches the servers of its
computer, and because old images give some of them to a shell. It can choose the version, and take `databaseReadMs` and
Compose's memory `databaseReadTries` times for each version of its files.

**Homebrew, on a Mac.** A formula with `started` (§11.1) is started once, with `<brew> services start <formula>`,
whether a project names it or not, when Lunafold's own install brought it (§11.5) and a look had the lists of all
computers. Only when no database of its kind is the owner's own (step 6), no computer noted this kind in Docker for a
project that was used within `computerProjectDays`, here already or not, and nobody answers at its port: the line `port`
of its settings, else the usual one. Its wish is written before the install, in the same time as those of the projects.
One that is not started for such a reason stays closed for good, without a line. So does one that he installed himself
or said no to, and one that did not come within `computerProjectDays` after the join.

It starts empty. Lunafold signs in at no Postgres and makes no role and no database there, also when a project's address
names some: that file can be a server's, and a role that may do everything can start programs as the owner. They come
with his data.

**Ready.** A project's databases count when each was up here once:

- one with a note: its own container answered (Postgres, Redis) or runs (the others), its port is another project's, or
  the owner said `n`;
- a Postgres or Redis without a note that the project's files name at a port of this computer, on its own disk also in its
  `.env`, but for `Service.Guessed` (§2.3): something of that kind answered there. A MySQL, MongoDB or Supabase without a
  note is not said.

A program such as `docker` or `psql` on the `PATH` is no sign of a database.

**No test meets the owner's own.** Where Docker is looked for, and the way to a port, each stand in one variable. With
`LUNAFOLD_TEST_HOOKS=1`, and in the Go tests that make a daemon, there is no Docker but the stand-in that
`LUNAFOLD_TEST_DOCKER` names, and nobody is asked at the usual ports.
