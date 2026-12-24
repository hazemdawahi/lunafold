package machine

// The numbers of contracts/environment.md §9. They move to config.md §9 and app/internal/contract/defaults.go, under the
// same names, when something calls this package.
const (
	// Reading a project (§2).
	ProjectUnitsMax         = 8
	ProjectServicesMax      = 8
	ProjectFolderDepth      = 2
	ProjectFolderEntriesMax = 10_000
	ProjectFileReadMaxBytes = 2 << 20
	ProjectLockReadMaxBytes = 64 << 20 // a lock file, where only some lines of it are looked for
	ProjectYamlLineMaxBytes = 16 << 10
	ProjectAskedMaxBytes    = 256 // a range of versions
	ProjectNamesMax         = 100
	ProjectNamesShownMax    = 10
	// So many names of a project are looked up, and so many services of a Compose file read. A real project has some
	// hundreds and some dozens.
	ProjectNameLookupsMax     = 2_000
	ProjectComposeServicesMax = 500
	ProjectRequirementsMax    = 32

	// Programs (§3).
	ProjectToolLimitMs     = 600_000
	ProjectPackagesLimitMs = 1_800_000
	ProjectSetupLimitMs    = 1_800_000
	ProjectSetupTriesMax   = 3
	ProjectAskLimitMs      = 60_000
	ProjectAnswerMaxBytes  = 16 << 20
	ProjectCleanLimitMs    = 600_000
	ProjectKillGraceMs     = 2_000
	ProjectWordsMax        = 300
	ProjectTailBytes       = 64 << 10 // the last of a program's output, where the reason of a failure is looked for
	// An install that writes nothing and uses no more than so much of a processor for so long waits for a server that
	// took its connection and says nothing.
	ProjectIdleMs    = 180_000
	ProjectIdleCPUMs = 50

	// Room beside the reserve, contract.DiskReservePercent (§3).
	ProjectRoomCheckMs          = 1_000
	ProjectToolRoomBytes        = 1 << 30
	ProjectPackagesRoomBytes    = 1 << 30
	ProjectServiceRoomBytes     = 256 << 20
	ProjectArchiveMaxBytes      = 512 << 20
	ProjectArchiveUnpackedBytes = 2 << 30

	// Fetching a tool (§4): without a byte for this long a download starts anew where it stopped, so many times.
	ProjectFetchIdleMs  = 30_000
	ProjectFetchTries   = 4
	ProjectListMaxBytes = 32 << 20

	// Services (§7).
	ProjectServiceStartMs = 60_000
	ProjectServiceAskMs   = 5_000 // for one answer of a database
	ProjectServicesStopMs = 5_000
	PostgresSharedBuffers = "32MB"
	RedisDatabaseMax      = 9_999 // the highest number of a database in an address
)

// Versions that are taken when a project names none (§4).
const (
	ProjectPython       = "3.13"
	ProjectPythonOldest = "3.10"     // the last one that is tried when the packages do not build with a newer one
	ProjectPnpm         = "10.34.10" // lockfileVersion 9.0, and no lock file
	ProjectPnpmLock6    = "8.15.9"
	ProjectPnpmLock5    = "7.33.5"
	ProjectYarnClassic  = "1.22.22"
	ProjectYarn         = "4.19.0" // a yarn.lock with __metadata of version 10 or later
	ProjectYarnLock4    = "3.0.2"  // of version 4, and so on: a later yarn renews the lock file and writes into .yarnrc.yml
	ProjectYarnLock5    = "3.1.1"
	ProjectYarnLock6    = "3.8.7"
	ProjectYarnLock8    = "4.13.0"
	ProjectYarnLock9    = "4.14.1"
	ProjectBun          = "1.5.0"
	ProjectPoetry       = "2.5.3"    // no poetry.lock
	ProjectPoetryLock1  = "1.8.5"    // a poetry.lock that does not say who wrote it: from before poetry 1.4
	ProjectPackaging    = "26.3"     // poetry's own `packaging` is older than this one, the first that does not run in Python 3.8
	ProjectSetuptools   = "82"       // the setuptools beside an older Python is older than this one, the first without pkg_resources
	ProjectPipenv       = "2024.4.1" // the last one for a project with Python 3.8, and good up to 3.14; the newest refuses one below 3.11
)
