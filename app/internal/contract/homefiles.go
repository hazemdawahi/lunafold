package contract

// What stays on a device for good: it never goes up, and nothing waits for it. A command on another machine starts without it, so
// `lunafold run` and `lunafold status` name it with the reason (jobs.md §14.3, config.md §3).

// HomeWhy is why a file never leaves its device.
type HomeWhy string

const (
	// HomePrivate: its name says that it can hold a key or a password (state.md §10.3), and no rule file names it. The environment
	// files whose values travel sealed (IsValuesFile) are none of these.
	HomePrivate HomeWhy = "private"
	// HomeValues: an environment file whose values do not travel either, such as one that git tracks (values.md §4.1). Only a flush for a
	// start names these.
	HomeValues HomeWhy = "values"
	// HomeLink: a symlink to a place outside of the linked folder, or with a whole path. The link syncs, and what is behind it does not.
	HomeLink HomeWhy = "link"
	// HomeElsewhere: Windows keeps its files at another place: a junction, a disk in a folder, a file of a cloud program.
	HomeElsewhere HomeWhy = "elsewhere"
	// HomeLeft: git ignored it in a folder that another device deleted or renamed, or its project goes on under that name without that rule
	// (state.md §8.1).
	HomeLeft HomeWhy = "left"
	// HomeServer: the folder of a database server (state.md §8.3). Only the status names it, since a flush has it in Databases.
	HomeServer HomeWhy = "server"
	// HomeIgnored: a .gitignore, .git/info/exclude or .lunafoldignore names it, or it is a folder that the owner keeps on one computer.
	HomeIgnored HomeWhy = "ignored"
)

// HomeWhys are the reasons in the schema's order, which is the order of every list of HomeFiles.
var HomeWhys = []HomeWhy{HomePrivate, HomeValues, HomeLink, HomeElsewhere, HomeLeft, HomeServer, HomeIgnored}

// HomeFiles are what stays here for one reason: how many, and the first ones, at most FlushPendingMax. A folder ends in "/" and
// counts once, with everything in it.
type HomeFiles struct {
	Why   HomeWhy  `json:"why"`
	Count int64    `json:"count"`
	Files []string `json:"files"` // space paths
}

// SyncerHome is implemented by a Syncer that knows what stays on this device for good. It is asked for by a type assertion.
type SyncerHome interface {
	// AtHome is that of folder and below, as of the last look at the disk: at most one entry for each reason, in the order of
	// HomeWhys, and those nearest to folder first. Nothing of git's own folders, and none of what Lunafold leaves out by itself, such as
	// node_modules.
	AtHome(ns, folder string) []HomeFiles
}

// SyncerPrivate is implemented by a Syncer that names all files of folder and below that are HomePrivate: a command can have written
// one of them. It is asked for by a type assertion.
type SyncerPrivate interface {
	Private(ns, folder string) []string
}
