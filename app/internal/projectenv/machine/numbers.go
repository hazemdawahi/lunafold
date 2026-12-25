package machine

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// The numbers of contracts/environment.md under the names that the parts of projectenv use. Their values, and what each one
// is for, stand in contracts/config.md §9.
const (
	// Reading a project (§2).
	ProjectUnitsMax           = contract.ProjectUnitsMax
	ProjectServicesMax        = contract.ProjectServicesMax
	ProjectFolderDepth        = contract.ProjectFolderDepth
	ProjectFolderEntriesMax   = contract.ProjectFolderEntriesMax
	ProjectFileReadMaxBytes   = contract.ProjectFileReadMaxBytes
	ProjectLockReadMaxBytes   = contract.ProjectLockReadMaxBytes
	ProjectYamlLineMaxBytes   = contract.ProjectYamlLineMaxBytes
	ProjectAskedMaxBytes      = contract.ProjectAskedMaxBytes
	ProjectNamesMax           = contract.ProjectNamesMax
	ProjectNamesShownMax      = contract.ProjectNamesShownMax
	ProjectNameLookupsMax     = contract.ProjectNameLookupsMax
	ProjectComposeServicesMax = contract.ProjectComposeServicesMax
	ProjectRequirementsMax    = contract.ProjectRequirementsMax

	// Programs (§3).
	ProjectToolLimitMs     = contract.ProjectToolLimitMs
	ProjectPackagesLimitMs = contract.ProjectPackagesLimitMs
	ProjectSetupLimitMs    = contract.ProjectSetupLimitMs
	ProjectSetupTriesMax   = contract.ProjectSetupTriesMax
	ProjectAskLimitMs      = contract.ProjectAskLimitMs
	ProjectAnswerMaxBytes  = contract.ProjectAnswerMaxBytes
	ProjectCleanLimitMs    = contract.ProjectCleanLimitMs
	ProjectKillGraceMs     = contract.ProjectKillGraceMs
	ProjectWordsMax        = contract.ProjectWordsMax
	ProjectTailBytes       = contract.ProjectTailBytes
	ProjectIdleMs          = contract.ProjectIdleMs
	ProjectIdleCPUMs       = contract.ProjectIdleCPUMs

	// Room beside the reserve, contract.DiskReservePercent (§3).
	ProjectRoomCheckMs          = contract.ProjectRoomCheckMs
	ProjectToolRoomBytes        = contract.ProjectToolRoomBytes
	ProjectPackagesRoomBytes    = contract.ProjectPackagesRoomBytes
	ProjectServiceRoomBytes     = contract.ProjectServiceRoomBytes
	ProjectArchiveMaxBytes      = contract.ProjectArchiveMaxBytes
	ProjectArchiveUnpackedBytes = contract.ProjectArchiveUnpackedBytes

	// Fetching a tool (§4).
	ProjectFetchIdleMs  = contract.ProjectFetchIdleMs
	ProjectFetchTries   = contract.ProjectFetchTries
	ProjectListMaxBytes = contract.ProjectVersionsMaxBytes // contract.ProjectListMaxBytes is about the hub's list of projects

	// Services (§7).
	ProjectServiceStartMs = contract.ProjectServiceStartMs
	ProjectServiceAskMs   = contract.ProjectServiceAskMs
	ProjectServicesStopMs = contract.ProjectServicesStopMs
	PostgresSharedBuffers = contract.PostgresSharedBuffers
	RedisDatabaseMax      = contract.RedisDatabaseMax
)

// Versions that are taken when a project names none (§4).
const (
	ProjectPython       = contract.ProjectPython
	ProjectPythonOldest = contract.ProjectPythonOldest
	ProjectPnpm         = contract.ProjectPnpm
	ProjectPnpmLock6    = contract.ProjectPnpmLock6
	ProjectPnpmLock5    = contract.ProjectPnpmLock5
	ProjectYarnClassic  = contract.ProjectYarnClassic
	ProjectYarn         = contract.ProjectYarn
	ProjectYarnLock4    = contract.ProjectYarnLock4
	ProjectYarnLock5    = contract.ProjectYarnLock5
	ProjectYarnLock6    = contract.ProjectYarnLock6
	ProjectYarnLock8    = contract.ProjectYarnLock8
	ProjectYarnLock9    = contract.ProjectYarnLock9
	ProjectBun          = contract.ProjectBun
	ProjectPoetry       = contract.ProjectPoetry
	ProjectPoetryLock1  = contract.ProjectPoetryLock1
	ProjectPackaging    = contract.ProjectPackaging
	ProjectSetuptools   = contract.ProjectSetuptools
	ProjectPipenv       = contract.ProjectPipenv
)
