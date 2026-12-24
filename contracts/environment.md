# A project's environment: what it needs, and how a machine gets it

Implemented by: A3 (`app/internal/projectenv/`). Decisions: DECISIONS.md §80. No message, route or stored shape of the
protocol is part of it, so there is no schema.

**Not switched on.** Nothing calls this code yet. Tool setup (agents.md §5) stays as it is.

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

**The caller** gives the volume, the user, the environment, and says whether a session of this project runs
(`Machine.Busy`). It calls Make only for a folder that the owner trusts, since packages run code, and only when the
project's files have arrived.

- **Every program runs as the agents' user,** never as root. This process itself writes only to
  `<LUNAFOLD_DATA>/state/project/` and `<LUNAFOLD_DATA>/logs/project/`. It makes, changes and deletes nothing in a folder
  that the user can write to: a program of that user does.
- **What a program sees:** the environment of tool setup (agents.md §5, `toolEnv`), so no credential and no value of the
  project, with the tools of §4 on its `PATH`. What the user can read on the disk it can read too, like the agent.
- **Its end:** each has a time limit and a process group of its own, which ends with it. Output goes to a log of at most
  `logMaxBytes`. A failure is shown as one line of at most `projectWordsMax` characters, without the user and the password of
  an address.
- **An install that only waits** is ended: on Linux, when its group writes nothing and uses less than `projectIdleCpuMs`
  of a processor for `projectIdleMs`. The server that it asks took its connection and says nothing, so no other unit of
  the same manager begins in this call.
- **Room:** a step is refused when what it may need would leave less than `diskReservePercent` of a disk free, and it is
  ended when the disk falls to that while it runs. The words have the numbers. When room lacks, the managers' caches are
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
it. A download that is cut, or brings nothing for `projectFetchIdleMs`, goes on where it stopped, until
`projectFetchTries` tries in a row brought nothing. A failure leaves nothing.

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
too), the system and the chip, and whether the folder is `made` or still `making`.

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
- **An install that fails** with nothing from before is taken away again, by the agents' user, with its record.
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

They stand in `app/internal/projectenv/machine/numbers.go` until something calls this code; then they move to config.md §9.

| Name | Value |
|---|---|
| `projectUnitsMax`, `projectServicesMax` | 8, 8 |
| `projectFolderDepth`, `projectFolderEntriesMax` | 2, 10000 |
| `projectFileReadMaxBytes`, `projectLockReadMaxBytes` (a lock file, looked through while packages are installed) | 2097152, 67108864 |
| `projectYamlLineMaxBytes`, `projectAskedMaxBytes` | 16384, 256 |
| `projectNamesMax`, `projectNamesShownMax` (in one sentence) | 100, 10 |
| `projectNameLookupsMax`, `projectComposeServicesMax`, `projectRequirementsMax` | 2000, 500, 32 |
| `projectToolLimitMs`, `projectPackagesLimitMs`, `projectSetupLimitMs` | 600000, 1800000, 1800000 |
| `projectAskLimitMs`, `projectCleanLimitMs` (taking away what failed) | 60000, 600000 |
| `projectSetupTriesMax` | 3 |
| `projectKillGraceMs` | 2000 |
| `projectIdleMs`, `projectIdleCpuMs` | 180000, 50 |
| `projectAnswerMaxBytes` (of a program that is asked), `projectTailBytes` (where the reason of a failure is looked for) | 16777216, 65536 |
| `projectWordsMax` | 300 |
| `projectRoomCheckMs` | 1000 |
| `projectToolRoomBytes`, `projectPackagesRoomBytes`, `projectServiceRoomBytes` | 1073741824, 1073741824, 268435456 |
| `projectArchiveMaxBytes`, `projectArchiveUnpackedBytes`, `projectListMaxBytes` (a maker's list of versions) | 536870912, 2147483648, 33554432 |
| `projectFetchIdleMs`, `projectFetchTries` | 30000, 4 |
| `projectServiceStartMs`, `projectServiceAskMs`, `projectServicesStopMs` | 60000, 5000, 5000 |
| `postgresSharedBuffers`, `redisDatabaseMax` | 32MB, 9999 |
| `projectPython`, `projectPythonOldest` | 3.13, 3.10 |
| `projectPnpm`, `projectPnpmLock6`, `projectPnpmLock5` | 10.34.10, 8.15.9, 7.33.5 |
| `projectYarnClassic`, `projectYarn` | 1.22.22, 4.19.0 |
| `projectYarnLock4`, `projectYarnLock5`, `projectYarnLock6`, `projectYarnLock8`, `projectYarnLock9` | 3.0.2, 3.1.1, 3.8.7, 4.13.0, 4.14.1 |
| `projectBun`, `projectPoetry`, `projectPoetryLock1`, `projectPipenv` | 1.5.0, 2.5.3, 1.8.5, 2024.4.1 |
| `projectPackaging`, `projectSetuptools` | 26.3, 82 |
