package contract

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
)

// Own copies (copies.md, contracts/schema/copies.json): a session's own copy of a project, its check, its merge and its
// undo, on one device. Not switched on: only `lunafold copies` drives them.

// CopyState is where a copy stands (copies.md §14).
type CopyState string

const (
	// CopyStateMaking: the copy is not whole yet.
	CopyStateMaking CopyState = "making"
	// CopyStateWorking: work goes on; what the copy has now was not checked.
	CopyStateWorking CopyState = "working"
	// CopyStateConflicts: the target's changes and the copy's do not fit together (LocalCopy.Conflicts).
	CopyStateConflicts CopyState = "conflicts"
	// CopyStateChecking: the project's check runs.
	CopyStateChecking CopyState = "checking"
	// CopyStateCheckFailed: LocalCopy.Check says how.
	CopyStateCheckFailed CopyState = "check_failed"
	// CopyStateReview: it waits for the owner (LocalCopy.Review).
	CopyStateReview CopyState = "review"
	// CopyStateReady: the check passed and nothing waits for the owner.
	CopyStateReady CopyState = "ready"
	// CopyStateWaiting: the merge cannot land yet (LocalCopy.Waiting).
	CopyStateWaiting CopyState = "waiting"
	// CopyStateMerged: everything the copy has is on its target.
	CopyStateMerged CopyState = "merged"
	// CopyStateKept: its folder is gone, its branch stays.
	CopyStateKept CopyState = "kept"
	// CopyStateSaved: its folder and its branch are gone; Restore brings them back until SavedUntil.
	CopyStateSaved CopyState = "saved"
)

// CopyStates are the states in the order of copies.md §14.
var CopyStates = []CopyState{CopyStateMaking, CopyStateWorking, CopyStateConflicts, CopyStateChecking, CopyStateCheckFailed,
	CopyStateReview, CopyStateReady, CopyStateWaiting, CopyStateMerged, CopyStateKept, CopyStateSaved}

// CopyRefusal is details.reason of an invalid_state error of the Copies seam (copies.md §4, §14).
type CopyRefusal string

const (
	// The project gets no copy (copies.md §4).
	CopyRefusalNoGit        CopyRefusal = "no_git"
	CopyRefusalGitTooOld    CopyRefusal = "git_too_old"
	CopyRefusalNoRepository CopyRefusal = "no_repository"
	CopyRefusalNoCommit     CopyRefusal = "no_commit"
	CopyRefusalNoBranch     CopyRefusal = "no_branch"
	// CopyRefusalSubmodules also refuses a copy that adds or changes one.
	CopyRefusalSubmodules CopyRefusal = "submodules"
	CopyRefusalNoPlace    CopyRefusal = "no_place"
	// CopyRefusalDiskFull also refuses to check a copy or to bring one back.
	CopyRefusalDiskFull CopyRefusal = "disk_full"

	// The copy cannot be saved, checked, merged or brought back as it is.
	CopyRefusalInProgress  CopyRefusal = "in_progress"
	CopyRefusalOtherBranch CopyRefusal = "other_branch"
	CopyRefusalFolderGone  CopyRefusal = "folder_gone"
	CopyRefusalNothingNew  CopyRefusal = "nothing_new"
	CopyRefusalNoCheck     CopyRefusal = "no_check"
	// CopyRefusalBusy: another command works on this copy.
	CopyRefusalBusy CopyRefusal = "busy"

	// The merge cannot be undone (copies.md §9).
	CopyRefusalNotMerged     CopyRefusal = "not_merged"
	CopyRefusalUndoConflicts CopyRefusal = "undo_conflicts"
	CopyRefusalUndoWaits     CopyRefusal = "undo_waits"
)

// CopyRefusals are the refusals in the order of copies.md §14.
var CopyRefusals = []CopyRefusal{CopyRefusalNoGit, CopyRefusalGitTooOld, CopyRefusalNoRepository, CopyRefusalNoCommit, CopyRefusalNoBranch,
	CopyRefusalSubmodules, CopyRefusalNoPlace, CopyRefusalDiskFull, CopyRefusalInProgress, CopyRefusalOtherBranch, CopyRefusalFolderGone,
	CopyRefusalNothingNew, CopyRefusalNoCheck, CopyRefusalBusy, CopyRefusalNotMerged, CopyRefusalUndoConflicts, CopyRefusalUndoWaits}

// RefuseCopy is the error of a refusal: invalid_state with details {reason, paths?}. The message says what happened and
// the one thing to do.
func RefuseCopy(reason CopyRefusal, paths []string, format string, args ...any) *Error {
	details := map[string]any{"reason": string(reason)}
	if len(paths) > 0 {
		details["paths"] = paths
	}
	return Errorf(CodeInvalidState, format, args...).WithDetails(details)
}

// CopyRefusalOf returns the refusal of err, "" when it is none.
func CopyRefusalOf(err error) CopyRefusal {
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeInvalidState {
		return ""
	}
	reason, _ := e.Details["reason"].(string)
	return CopyRefusal(reason)
}

// CopyReason says why a copy waits for the owner (copies.md §7).
type CopyReason string

const (
	// CopyReasonCheckNew: the owner has not seen this text of check.sh or copy.sh on this device.
	CopyReasonCheckNew CopyReason = "check_new"
	// CopyReasonNoCopyScript: the project has no .lunafold/copy.sh.
	CopyReasonNoCopyScript CopyReason = "no_copy_script"
	// CopyReasonChecks: the copy changes .lunafold/.
	CopyReasonChecks CopyReason = "checks_changed"
	// CopyReasonTests: it changes or deletes a test, or changes the settings of the tests.
	CopyReasonTests CopyReason = "tests_changed"
	// CopyReasonBuild: it changes a build or CI file.
	CopyReasonBuild CopyReason = "build_changed"
	// CopyReasonRuns: it changes a file that a tool runs by itself.
	CopyReasonRuns CopyReason = "runs_code"
	// CopyReasonKey: a line it adds is shaped like a key, or it changes a file of the never-synced list.
	CopyReasonKey CopyReason = "key"
	// CopyReasonLeftOut: files of the copy are in no commit, so the check did not see them.
	CopyReasonLeftOut CopyReason = "left_out"
)

// CopyReasons are the reasons in the order a review names them.
var CopyReasons = []CopyReason{CopyReasonCheckNew, CopyReasonNoCopyScript, CopyReasonChecks, CopyReasonTests, CopyReasonBuild,
	CopyReasonRuns, CopyReasonKey, CopyReasonLeftOut}

// CopyReviewRules is the shape of examples/copies/CopyReviewRules.json: path patterns as in state.md §10.3, compared
// folded and at any depth.
type CopyReviewRules struct {
	Checks       []string `json:"checks"`
	Tests        []string `json:"tests"`
	TestSettings []string `json:"testSettings"`
	Build        []string `json:"build"`
	Runs         []string `json:"runs"`
}

// CopyReviewRuleLists equal contracts/examples/copies/CopyReviewRules.json.
var CopyReviewRuleLists = CopyReviewRules{
	Checks: []string{".lunafold/**"},
	Tests: []string{
		"test/**", "tests/**", "__tests__/**", "__snapshots__/**", "spec/**", "specs/**", "e2e/**", "cypress/**", "testdata/**",
		"*_test.*", "*.test.*", "*_spec.*", "*.spec.*", "test_*.py", "*test.java", "*tests.java", "*test.kt", "*tests.cs",
		"*tests.swift",
	},
	TestSettings: []string{
		"jest.config.*", "jest.setup.*", "vite.config.*", "vitest.config.*", "vitest.setup.*", "vitest.workspace.*", "playwright.config.*",
		"cypress.config.*", "karma.conf.*", ".mocharc*", ".nycrc*", "conftest.py", "pytest.ini", "setup.cfg", "tox.ini", "noxfile.py",
		".coveragerc", "phpunit.xml*", ".rspec",
	},
	Build: []string{
		".github/**", ".gitlab/**", ".gitlab-ci.yml", ".circleci/**", ".buildkite/**", ".woodpecker/**", ".woodpecker.y*ml", ".travis.yml",
		".drone.yml", "appveyor.yml", "azure-pipelines*", "bitbucket-pipelines.yml", "cloudbuild.y*ml", "jenkinsfile*",
		"dockerfile*", "*.dockerfile", "containerfile*", "compose*.y*ml", "docker-compose*", "docker-bake.*",
		"makefile", "gnumakefile", "*.mk", "justfile", "taskfile.y*ml", "rakefile", "cmakelists.txt", "*.cmake", "meson.build",
		"*.bazel", "*.bzl", "build.gradle*", "settings.gradle*", "gradlew*", "gradle/wrapper/**", "pom.xml", "mvnw*", ".mvn/**",
		"build.sbt", "build.rs", "build.zig", "setup.py",
	},
	Runs: []string{
		".cursor/**", ".zed/**", "*.code-workspace", ".devcontainer.json",
		".githooks/**", ".gitconfig", ".pre-commit-config.y*ml", "lefthook.y*ml", ".lefthook.y*ml",
		".yarn/**", ".yarnrc*", ".pnpmfile.cjs", ".cargo/config", ".cargo/config.toml", ".mise/**", ".mise.toml", "mise.toml",
	},
}

var (
	copyChecks       = compileRules(CopyReviewRuleLists.Checks, nil, true)
	copyTests        = compileRules(CopyReviewRuleLists.Tests, nil, true)
	copyTestSettings = compileRules(CopyReviewRuleLists.TestSettings, nil, true)
	copyBuild        = compileRules(CopyReviewRuleLists.Build, nil, true)
	copyRuns         = compileRules(CopyReviewRuleLists.Runs, nil, true)
)

// CopyReasonOf says why a path that a copy changes waits for the owner, "" when it does not (copies.md §7). added: the
// target has no file there; a new test does not wait. What changed inside a package.json is for the caller to see.
func CopyReasonOf(path string, added bool) CopyReason {
	in := func(list rules) bool { return matchFold(list, list, path, FoldWide) }
	switch {
	case in(copyChecks):
		return CopyReasonChecks
	case in(copyRuns), IsProtectedFold(path, FoldWide):
		return CopyReasonRuns
	case in(copyBuild):
		return CopyReasonBuild
	case in(copyTestSettings), !added && in(copyTests):
		return CopyReasonTests
	case IsNeverSyncedFold(path, FoldWide):
		return CopyReasonKey
	}
	return ""
}

const (
	// CopyCheckScript is the project's check (copies.md §6).
	CopyCheckScript = ".lunafold/check.sh"
	// CopyCopyScript gives a checkout what it needs to run (copies.md §6).
	CopyCopyScript = ".lunafold/copy.sh"
)

// CopyLocalFiles are files that a copy gets when the project's folder has them and git does not track them, besides
// value files (copies.md §3): what an agent reads at a project's top, by its profile, and the project's own scripts.
var CopyLocalFiles = append(slices.DeleteFunc(ofAgents(func(p AgentProfile) []string { return p.ProjectFiles.ForceInclude }),
	func(name string) bool { return strings.Contains(name, "/") }), CopyCheckScript, CopyCopyScript)

// CopyRemadeFolders are folders that a command makes again: a copy names those it lacks (copies.md §3), and they are not
// kept when it goes (§10).
var CopyRemadeFolders = []string{
	"node_modules", ".venv", "venv", "vendor", "Pods", "target", "build", "dist", "coverage",
	".next", ".nuxt", ".output", ".svelte-kit", ".astro", ".angular", ".expo", ".turbo", ".parcel-cache", ".cache", ".gradle", ".dart_tool",
	"DerivedData", ".terraform", ".tox", ".nox", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
}

// CopyUnsureFolders are those of them whose names people also give to folders of their own work. A new one of these in a
// copy, that git does not ignore, is named to the owner and kept (copies.md §5, §10).
var CopyUnsureFolders = []string{"vendor", "target", "build", "dist", "coverage"}

const copiesFolderMark = "# Lunafold keeps copies of a project here"

// CopiesFolderIgnore is the .gitignore of a copies folder (copies.md §2). It names itself too, so neither git nor the
// file sync sees anything of the folder.
const CopiesFolderIgnore = copiesFolderMark + ", one for each session. Git and the file sync leave this folder alone.\n*\n"

// IsCopiesFolder reports whether a folder with this .gitignore is one that Lunafold made for copies.
func IsCopiesFolder(gitignore string) bool { return strings.HasPrefix(gitignore, copiesFolderMark) }

// LocalCopy is one own copy on this device (copies.json LocalCopy). Commits are full object ids; paths inside the
// project are relative to its top folder.
type LocalCopy struct {
	CopyID string `json:"copyId"`
	// Project is the top folder of the project; Path is the copy's folder.
	Project string `json:"project"`
	Path    string `json:"path"`
	Title   string `json:"title"`
	// Name is the last part of Branch, unique in the project.
	Name   string `json:"name"`
	Branch string `json:"branch"`
	// Target is the branch the copy merges into; Base is the commit of it that the copy was made from.
	Target string    `json:"target"`
	Base   string    `json:"base"`
	State  CopyState `json:"state"`
	// PortBase is the first of the copy's CopyPortBlockSize ports.
	PortBase int64 `json:"portBase"`
	// Uncommitted is how many files of the project's folder were not committed when the copy was made. The copy has them
	// as they are in Base.
	Uncommitted int64 `json:"uncommitted"`
	// Lacks are the names of the CopyRemadeFolders that the project's folder had then and the copy had not.
	Lacks []string `json:"lacks"`
	// LeftOut are files of the copy that Lunafold does not commit (copies.md §5).
	LeftOut []string `json:"leftOut"`
	// Work is what the copy has that its target lacks. List fills it for a copy that has its folder.
	Work      *CopyWork      `json:"work,omitzero"`
	Conflicts *CopyConflicts `json:"conflicts,omitzero"`
	Check     *CopyCheck     `json:"check,omitzero"`
	Review    *CopyReview    `json:"review,omitzero"`
	Waiting   *CopyWait      `json:"waiting,omitzero"`
	// Merge is Lunafold's newest merge of the copy.
	Merge *CopyMerge `json:"merge,omitzero"`
	// SavedUntil is until when Restore brings back what went with the copy's folder.
	SavedUntil *int64 `json:"savedUntil,omitzero"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
}

// CopyWork counts a copy's commits that its target lacks, and its files that are not committed.
type CopyWork struct {
	Commits int64 `json:"commits"`
	Files   int64 `json:"files"`
}

// CopyConflicts: the way on is to merge Commit into the copy, by hand or by its session. Paths can be empty.
type CopyConflicts struct {
	Commit string   `json:"commit"`
	Paths  []string `json:"paths"`
}

// CopyCheckResult is how a check stands.
type CopyCheckResult string

const (
	CopyCheckRunning CopyCheckResult = "running"
	CopyCheckPassed  CopyCheckResult = "passed"
	CopyCheckFailed  CopyCheckResult = "failed"
)

// CopyCheckFailure says how a check failed.
type CopyCheckFailure string

const (
	// CopyFailureExit: check.sh ended with CopyCheck.ExitCode.
	CopyFailureExit CopyCheckFailure = "exit"
	// CopyFailureTimeout: a script ran longer than CopyScriptTimeoutMs.
	CopyFailureTimeout CopyCheckFailure = "timeout"
	// CopyFailurePrepare: copy.sh make did not end with 0.
	CopyFailurePrepare CopyCheckFailure = "prepare"
	// CopyFailureChangedFiles: a script changed files that git tracks (CopyCheck.Paths).
	CopyFailureChangedFiles CopyCheckFailure = "changed_files"
)

// CopyCheck is the newest run of the project's check. Its output is in <state>/copies/<copyId>.log.
type CopyCheck struct {
	Commit string `json:"commit"`
	// Scripts is the SHA-256 of the texts of check.sh and copy.sh that ran.
	Scripts   string           `json:"scripts"`
	Result    CopyCheckResult  `json:"result"`
	Failure   CopyCheckFailure `json:"failure,omitempty"`
	ExitCode  *int64           `json:"exitCode,omitzero"`
	Paths     []string         `json:"paths,omitzero"`
	StartedAt int64            `json:"startedAt"`
	EndedAt   *int64           `json:"endedAt,omitzero"`
}

// CopyReview is what waits for the owner. ID names exactly the changes and the scripts that were shown: the answer
// carries it, and it is another one once either changed.
type CopyReview struct {
	ID      string           `json:"id"`
	Reasons []CopyReviewItem `json:"reasons"`
	// Texts are the scripts of CopyReasonCheckNew by path. Who asks shows these: another file can have another text.
	Texts      map[string]string `json:"texts,omitempty"`
	ApprovedAt *int64            `json:"approvedAt,omitzero"`
}

// CopyReviewItem is one reason, with the paths it is about.
type CopyReviewItem struct {
	Reason CopyReason `json:"reason"`
	Paths  []string   `json:"paths"`
}

// CopyWaitReason says what a merge waits for.
type CopyWaitReason string

const (
	// CopyWaitFiles: files that the merge changes are changed, or in the way, in the folder (CopyWait.Paths).
	CopyWaitFiles CopyWaitReason = "files"
	// CopyWaitBusy: git is in the middle of something there.
	CopyWaitBusy CopyWaitReason = "busy"
	// CopyWaitTarget: the target got new commits during each of CopyMergeRoundsMax checks.
	CopyWaitTarget CopyWaitReason = "target_moves"
)

// CopyWait is what keeps a checked copy from its target.
type CopyWait struct {
	Reason CopyWaitReason `json:"reason"`
	Paths  []string       `json:"paths"`
}

// CopyMerge is a merge commit that Lunafold put on the target. Into is the target's commit before it.
type CopyMerge struct {
	Commit string    `json:"commit"`
	Into   string    `json:"into"`
	At     int64     `json:"at"`
	Undone *CopyUndo `json:"undone,omitzero"`
}

// CopyUndo is the commit that took a merge back. Onto is the target's commit before it.
type CopyUndo struct {
	Commit string `json:"commit"`
	Onto   string `json:"onto"`
	At     int64  `json:"at"`
}

// CopyList is what `lunafold copies list --json` prints.
type CopyList struct {
	Copies []LocalCopy `json:"copies"`
}

// Copies makes, checks, merges, undoes, keeps and brings back own copies (copies.md §14). app/internal/copies implements
// it; `lunafold copies` uses it.
//
// The caller makes sure that nobody works in a copy while Update, Check or Merge begins: saving it and bringing it up to
// date take seconds, and the check runs beside the copy. A refusal is an invalid_state error (CopyRefusalOf). Where a
// copy stands is in the returned LocalCopy: a failed check, a conflict, a review and a wait are no errors. Every method
// first puts right what a dead process left of the project's copies (copies.md §11). When ctx ends, a running check is
// stopped and the copy is working again; a change of a folder that began is finished first.
type Copies interface {
	// Make makes a copy of the project around dir (inside a copy: of its project).
	Make(ctx context.Context, dir, title string) (LocalCopy, error)
	// List returns the copies of the project around dir, newest first; dir "" = of every project.
	List(ctx context.Context, dir string) ([]LocalCopy, error)
	// Update saves what is not committed in the copy and merges its target into it: state working or conflicts.
	Update(ctx context.Context, copyID string) (LocalCopy, error)
	// Check is Update and then the project's check on the copy's commit, unless it passed there already. reviewed is as
	// for Merge.
	Check(ctx context.Context, copyID, reviewed string) (LocalCopy, error)
	// Merge is Check and then the merge: by itself when nothing waits for the owner, else when reviewed is the
	// LocalCopy.Review.ID that the owner saw.
	Merge(ctx context.Context, copyID, reviewed string) (LocalCopy, error)
	// Undo takes the copy's newest merge back with a commit on its target. The copy keeps its work.
	Undo(ctx context.Context, copyID string) (LocalCopy, error)
	// Remove saves everything in the copy for CopySavedDays and removes its folder; with keepBranch its branch stays.
	Remove(ctx context.Context, copyID string, keepBranch bool) (LocalCopy, error)
	// Restore brings a kept or saved copy back at its place.
	Restore(ctx context.Context, copyID string) (LocalCopy, error)
	// Sweep puts right what dead processes left of every project's copies and removes what is past its SavedUntil.
	Sweep(ctx context.Context) error
}

// CopiesDeps are the dependencies of the Copies engine.
type CopiesDeps struct {
	// StateDir is ~/.lunafold/state; the engine keeps its files in copies/ there.
	StateDir string
	Clock    Clock
	// Env is the environment of git and of the project's scripts; nil = this process's.
	Env []string
	// HasKey reports whether a line of text holds something shaped like a key (copies.md §7).
	HasKey func(line string) bool
	// Changed gets a copy each time what is stored of it changes; nil: nobody asks. It must not block.
	Changed func(LocalCopy)
	Logger  *slog.Logger
}

// NewCopies is the engine's constructor.
type NewCopies func(deps CopiesDeps) (Copies, error)
