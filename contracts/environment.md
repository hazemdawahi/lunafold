# A project's environment: what it needs, and how a machine gets it

Implemented by: A3 (`app/internal/projectenv/`, `app/internal/runtime/engine/ready.go`,
`app/internal/runtime/runner/project.go`), C1 (the image). Decisions: DECISIONS.md §80 and §99. What of it is on the wire
stands elsewhere: the group `setup` of a `TrustItem` and the key of its lines (stream.md §7.5, §8.4), and `git` of the
tool manifest (agents.md §5).

§2 to §7 are what a machine can do for a project, §10 is when it does it. The Go constant `contract.ProjectReady` switches
all of §10 on or off, and it is on. Tool setup (agents.md §5) stays as it is.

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

Only a machine does any of this, and only one whose runner is root and whose provider is not `local`. On a computer
nothing is looked at, installed or started, and the agent's `PATH` stays the owner's.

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
