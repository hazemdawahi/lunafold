package contract

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// ComputerReady says that a computer writes down its tools and the lock files that it installed, and that one that joins
// gets its projects ready with them (environment.md §11). False takes the whole of it away: the lists, the installs, their
// counts and their lines.
const ComputerReady = true

// HomebrewList is what Homebrew has on a Mac: what its owner asked for, never what came along with it.
type HomebrewList struct {
	Formulae []HomebrewPackage `json:"formulae"`
	Casks    []HomebrewPackage `json:"casks"`
	Taps     []string          `json:"taps"` // those that are not Homebrew's own: "hashicorp/tap"
}

// HomebrewPackage is one formula or cask.
type HomebrewPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Tap     string `json:"tap,omitempty"`   // "" for Homebrew's own
	Bytes   *int64 `json:"bytes,omitempty"` // on the disk, in whole megabytes; nil: not known
	// Started: Homebrew starts it as a service at each sign-in. Only a formula of a database has it (environment.md §11.1).
	Started bool `json:"started,omitempty"`
}

// DatabaseKind is a kind of database that a computer notes (environment.md §11.1).
type DatabaseKind string

const (
	DatabasePostgres DatabaseKind = "postgres"
	DatabaseRedis    DatabaseKind = "redis"
	DatabaseMySQL    DatabaseKind = "mysql"
	DatabaseMongoDB  DatabaseKind = "mongodb"
	DatabaseSupabase DatabaseKind = "supabase"
)

// ListedDatabase is a database of a project that ran in Docker on this computer. Nothing here says where it answers, who may
// use it or what is in it.
type ListedDatabase struct {
	SpaceID string `json:"spaceId"`
	// Files are its Compose files in the space, at most DatabaseFilesMax in Compose's order; of Supabase its config.toml.
	Files   []string     `json:"files"`
	Service string       `json:"service,omitempty"` // its name in them; "" for Supabase, and only there
	Kind    DatabaseKind `json:"kind"`
	At      int64        `json:"at"` // ms: when it was seen running last
}

// RuntimeManager is a program that keeps runtimes in the home folder.
type RuntimeManager string

const (
	RuntimeNvm    RuntimeManager = "nvm"
	RuntimeFnm    RuntimeManager = "fnm"
	RuntimeVolta  RuntimeManager = "volta"
	RuntimeUv     RuntimeManager = "uv"
	RuntimeBun    RuntimeManager = "bun"
	RuntimeRustup RuntimeManager = "rustup"
)

// Runtime is one runtime in the home folder.
type Runtime struct {
	Name    string         `json:"name"` // "node", "python", "bun", "rust"
	Version string         `json:"version"`
	Manager RuntimeManager `json:"manager"`
	Bytes   *int64         `json:"bytes,omitempty"`
}

// LockManager is a manager whose own record proves which lock file it installed (environment.md §11.2).
type LockManager string

const (
	LockNpm  LockManager = "npm"
	LockPnpm LockManager = "pnpm"
	LockYarn LockManager = "yarn" // yarn 1
	LockUv   LockManager = "uv"
)

// InstalledLock says that this computer installed the packages of one lock file (environment.md §11.2).
type InstalledLock struct {
	SpaceID string      `json:"spaceId"`
	Lock    string      `json:"lock"`   // its path in the space
	SHA256  string      `json:"sha256"` // of its bytes
	Reads   string      `json:"reads"`  // digest of the other files that decide what the install makes
	Manager LockManager `json:"manager"`
	Runtime string      `json:"runtime,omitempty"` // the Node or Python that it was installed with, as far as it is known
	// System is the computer's, "darwin/arm64": which packages were left out depends on it.
	System    string `json:"system,omitempty"`
	NoScripts bool   `json:"noScripts,omitempty"` // its owner switched the packages' install scripts off
	Bytes     int64  `json:"bytes"`               // of what the install made, in whole megabytes
	Seq       int64  `json:"seq"`                 // no file that a server wrote after this commit was here at the install
	At        int64  `json:"at"`                  // ms: when the install ended
}

// The forms of what stands in a computer's list. A name is a word of its own and never an option of a command.
var (
	homebrewNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9@+._-]{0,99}$`)
	homebrewTapRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,99}/[a-z0-9][a-z0-9._-]{0,99}$`)
	toolVersionRe     = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_,:~-]{0,99}$`)
	runtimeVersionRe  = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}([.+-][0-9A-Za-z.+-]{1,40})?$`)
	lowerHex64Re      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	listedSystemRe    = regexp.MustCompile(`^[a-z0-9]{1,20}/[a-z0-9]{1,20}$`)
	listedSpaceRe     = regexp.MustCompile(`^spc_[0-7][0-9a-hjkmnp-tv-z]{25}$`)
	listedServiceRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	listedDatabases   = []DatabaseKind{DatabasePostgres, DatabaseRedis, DatabaseMySQL, DatabaseMongoDB, DatabaseSupabase}
	listedRuntimes    = []string{"node", "python", "bun", "rust"}
	listedManagers    = []RuntimeManager{RuntimeNvm, RuntimeFnm, RuntimeVolta, RuntimeUv, RuntimeBun, RuntimeRustup}
	listedLockManager = []LockManager{LockNpm, LockPnpm, LockYarn, LockUv}
)

// Valid reports whether a program may be started with the name and the tap.
func (p HomebrewPackage) Valid() bool {
	return homebrewNameRe.MatchString(p.Name) && toolVersionRe.MatchString(p.Version) &&
		(p.Tap == "" || homebrewTapRe.MatchString(p.Tap)) && (p.Bytes == nil || *p.Bytes >= 0)
}

func (r Runtime) Valid() bool {
	return slices.Contains(listedRuntimes, r.Name) && runtimeVersionRe.MatchString(r.Version) && slices.Contains(listedManagers, r.Manager) &&
		(r.Bytes == nil || *r.Bytes >= 0)
}

func (l InstalledLock) Valid() bool {
	return listedSpaceRe.MatchString(l.SpaceID) && plainPath(l.Lock) && lowerHex64Re.MatchString(l.SHA256) && lowerHex64Re.MatchString(l.Reads) &&
		slices.Contains(listedLockManager, l.Manager) && (l.Runtime == "" || runtimeVersionRe.MatchString(l.Runtime)) &&
		(l.System == "" || listedSystemRe.MatchString(l.System)) &&
		l.Bytes >= 0 && l.Seq >= 0 && l.At >= 0
}

func (l ListedDatabase) Valid() bool {
	service := l.Service == ""
	if l.Kind != DatabaseSupabase {
		service = listedServiceRe.MatchString(l.Service)
	}
	return listedSpaceRe.MatchString(l.SpaceID) && len(l.Files) > 0 && len(l.Files) <= DatabaseFilesMax && !slices.ContainsFunc(l.Files, func(f string) bool { return !plainPath(f) }) &&
		service && slices.Contains(listedDatabases, l.Kind) && l.At >= 0
}

// plainPath reports whether p is a path below a space's folder that leads nowhere else (state.md §5.1).
func plainPath(p string) bool {
	if p == "" || len(p) > 1024 || strings.ContainsFunc(p, func(r rune) bool { return r < ' ' || r == 0x7f || r == '\\' }) {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// Clean leaves out of m what has not the form of environment.md §11.1, and what is past its limits. The computer that writes
// a list and the one that reads it both call it.
func (m *ToolingManifest) Clean() {
	if h := m.Homebrew; h != nil {
		h.Formulae = kept(h.Formulae, HomebrewPackage.Valid, ComputerListNamesMax)
		h.Casks = kept(h.Casks, HomebrewPackage.Valid, ComputerListNamesMax)
		h.Taps = kept(h.Taps, homebrewTapRe.MatchString, ComputerListNamesMax)
	}
	m.Runtimes = kept(m.Runtimes, Runtime.Valid, ComputerListNamesMax)
	m.Installed = kept(m.Installed, InstalledLock.Valid, ComputerRecordsMax)
	m.Databases = kept(m.Databases, ListedDatabase.Valid, ComputerRecordsMax)
}

// kept are the first most of list that are valid. An empty list stays one: a schema wants it.
func kept[T any](list []T, valid func(T) bool, most int) []T {
	if list == nil {
		return nil
	}
	out := make([]T, 0, min(len(list), most))
	for _, one := range list {
		if len(out) < most && valid(one) {
			out = append(out, one)
		}
	}
	return out
}

// ProjectFile is a file or a link of a project, as it is in the index of its space and on this disk.
type ProjectFile struct {
	Path      string // in the space
	Name      string // the same place, as this disk spells it
	Kind      EntryKind
	Exec      bool
	Size      int64
	Version   int64 // the commit that wrote it last
	ContentID string
	Target    string // of a link
	// Strange: nobody knows these bytes as those of one of the owner's computers. A server wrote them, the web page, a
	// program with an app password or a device that is not known, or a computer took them over from one of those.
	Strange bool
}

// ProjectFilesTeller is implemented by a Syncer that knows who wrote the files on this disk (environment.md §11.3).
type ProjectFilesTeller interface {
	// ProjectFiles are the files and links of folder ("" for the space's own) and below it, by path. What lies in a .git is
	// left out, and so is a version that waits for the owner's review: it is not on this disk. known is false while the
	// index was not read, or when it is older than seq, as that of another deployment is.
	ProjectFiles(ctx context.Context, spaceID, folder string, seq int64) (files []ProjectFile, known bool)
	// CopyFiles copies files of folder into the folder into, each to its place below folder. It follows no link, and it
	// fails when one of them does not have the bytes that ProjectFiles told: nothing may use the copy then.
	CopyFiles(ctx context.Context, spaceID, folder, into string, files []ProjectFile) error
}
