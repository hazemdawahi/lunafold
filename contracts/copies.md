# Own copies: several sessions on one project

Protocol v1. Implemented by A3: `app/internal/copies/` (the engine, behind the seam `contract.Copies`, §14) and
`app/internal/runtime/cli/copies.go` (the command, §13). Shapes: `schema/copies.json`. Limits are config.md §9 names,
group `copies`. What this file says about git was tried with git 2.38.0, 2.39.5, 2.43.0, 2.47.3 and 2.54.0, on Linux
and macOS.

**Not switched on.** No session works in an own copy yet, the router knows none, and the file sync leaves them alone
(§2). Only the command `lunafold copies` runs this code, and `lunafold help` does not list it.

Several sessions can work on one project at once without changing files under each other: one works in the project's
own folder, and every other one in its own copy, on its own branch. When the work in a copy is done, Lunafold brings
the copy up to date, runs the project's check on exactly the commit that it will merge, and puts one merge commit on
the branch. Undo takes it back.

## 1. Words and promises

| Word | Meaning |
|---|---|
| Project's folder | the top folder of a git repository, or of a worktree that the owner made |
| Own copy, copy | a git worktree that Lunafold makes for one session, on a branch of its own |
| Target | the branch that the project's folder was on when the copy was made; the copy merges into it |
| Check | the project's own script `.lunafold/check.sh`. It passed when it ends with 0 |
| Copy script | the project's own script `.lunafold/copy.sh`. It gives a checkout what it needs to run (§6) |
| Save | keep everything of a copy that goes, for `copySavedDays` (§10) |

Three promises hold in every section:

- **Nothing is lost.** Before anything of a copy goes, its commits, its uncommitted files and its ignored files are
  kept (§10). A merge and an undo never write over a file that somebody changed (§8).
- **What was checked is what is merged,** file for file (§6, §8).
- **Lunafold never pushes.** It starts no network access of its own. Git may fetch objects that a partial clone or
  Git LFS left out, as it does for the owner.

## 2. Where a copy is

- **Folder:** `<parent>/<project>.copies/<name>-<last 6 characters of the copy id>/`, beside the project's folder, for
  example `~/Projects/shop.copies/fix-login-96h9j4`. The copies folder gets the mode of the project's folder. When a
  folder of that name is there and is not Lunafold's, the copies go to `<project>.copies-2`, and so on. It goes again
  with the last copy that belongs in it.
- **It leaves itself out.** The copies folder holds a `.gitignore` (`contract.CopiesFolderIgnore`): a line that says
  whose it is, and `*`. So the `git status` of a repository around it does not show it, and the file sync, which
  follows every `.gitignore` of a linked folder (state.md §10.1), takes nothing in it, `CLAUDE.md` and `.git` files
  included; only the folder itself goes up, empty. No file of the project is touched for it. Inside a copy that
  `.gitignore` does not count, since the copy has a `.git` of its own. No other ignore file goes there: ripgrep, which
  agents search with, obeys an `.ignore` from the folders above and would find nothing in a copy.
- **It is not hidden.** Its name does not start with a dot, because some programs refuse files below such a folder.
- **Name:** the title in lower case, each run of characters other than `a` to `z` and `0` to `9` made one `-`, none at
  the ends, at most `copyNameMaxChars`; `copy` when nothing is left. A name that Windows refuses for a file (`con`,
  `nul`, `aux`, `prn`, `com1` to `com9`, `lpt1` to `lpt9`) gets `-copy`. A name whose branch is there, or on a remote
  as far as the repository knows, or that a copy has which can come back, gets `-2`, `-3`. So other work never lands in
  the pull request of a branch that a session pushed.
- **Branch:** `lunafold/<name>`. In a repository with a branch named `lunafold`, which git cannot keep beside it,
  `lunafold-copy/<name>`. A copy that comes back can get another one (§10).
- **Worktree:** `git worktree add --no-checkout --lock --reason "lunafold copy <copyId>" -b <branch> <folder> <commit>`,
  then `git read-tree -m -u HEAD` in it, which writes the files. The commit, not the target's name, so git sets no
  upstream. The lock keeps `git worktree prune`, `git gc` and the clean-up of other tools away, and it names the copy in
  the repository itself. Two steps, because a git that lists the worktrees dies over one that is half made: the first
  one, which takes a moment, and the end of a worktree run alone in a repository (as a move of a branch does, §8); the
  files of several copies can be written side by side. The links between the two are git's own, and absolute
  (`worktree.useRelativePaths=false`): with relative ones git writes an extension into the project's settings, which an
  older git refuses.
- **Ports:** `portBase` is the first of `copyPortBlockSize` ports: the lowest block from `copyPortBase` on that no
  copy with a folder and no running check on this device has.

## 3. Making one

1. The target is the branch the project's folder is on, spelled as the repository has it: on a Mac `git switch Main`
   goes to `main`. The copy starts from its last commit. Files that are not committed in the folder stay there:
   `uncommitted` counts them.
2. The disk must have room for the files that git tracks, as large as the project's folder has them, for those of step
   3, and for what Lunafold leaves free on every disk (data.md §5.5). Then the worktree is made (§2). When git fails,
   the branch that it leaves behind goes too.
3. The copy gets files that git does not carry, with their modes, never over a file it has. Links are left out, and
   none is followed.
   - With a `.worktreeinclude` at the project's top: the files that it names and that git ignores, as Claude Code,
     Codex and Conductor read it.
   - Without one: the files of at most `copyIncludeFileMaxBytes` that git ignores or does not track and that the
     never-synced list names (state.md §10.3), such as `.env`. Not Terraform's state files: two copies of one state
     would part. A folder that git ignores as a whole is not entered.
   - In both cases the files of `contract.CopyLocalFiles` that git does not track: what an agent reads at a project's
     top, by its profile (`forceInclude`, agent-profiles.md), and the project's own two scripts.
4. `.lunafold/copy.sh make` runs in it when the owner approved its text (§6, §7). When it fails, the copy stays.
5. `lacks` names the folders that a command makes again (`contract.CopyRemadeFolders`), such as `node_modules`, which
   the project's folder has and the copy has not.

Inside a copy, `Make` and `List` act on the copy's project.

## 4. Projects that get none

A refusal is `invalid_state` with `details.reason`, and `details.paths` where files are the reason. Sessions of such a
project work one at a time.

| `reason` | When |
|---|---|
| `no_git` | there is no `git` on the `PATH` |
| `git_too_old` | git is older than `copyGitMinVersion`. Before it git has no `merge-tree --write-tree` (§5), and it moves a branch under a rebase (§8) |
| `no_repository` | the folder is in no working tree of a git repository |
| `no_commit` | the branch has no commit yet |
| `no_branch` | the folder is on no branch: a commit is checked out by itself, or a rebase runs. For `Update`, `Check` and `Merge`: the copy's target is gone |
| `submodules` | the target's commit holds a submodule. A copy's commits in it would lie in the copy's own part of `.git` and go with it. A copy that adds or changes one is refused as well, with the links (§5) |
| `no_place` | the folder above the project cannot be written, or a folder's name on the way to it has a line break, which git's lists do not survive |
| `disk_full` | the disk has no room for a checkout of the project (§3 step 2). `Restore`, `Check` and `Merge` refuse with it too |

These work: a monorepo (one project, a copy is a whole checkout); a sparse checkout (the copy is as sparse as the
project's folder); a shallow clone; a project that is a worktree itself, also of a bare repository; Git LFS (the copy
shares its files; one that is not on this device stays a pointer in the copy); hooks, and settings that sign commits
(§12).

## 5. Saving and bringing up to date

`Update`, `Check` and `Merge` begin with both. They change only the copy.

**Saving.** Lunafold commits what is not committed, with the title as the subject and `Saved by Lunafold.` below it.
So an agent that cannot write to `.git` needs no commit of its own. While it does, it holds the copy as it holds a
folder in §8. These untracked files are not committed. They stay in the copy, and `leftOut` names those that are not
the same in the project's folder:

- files that the never-synced list names, because a commit goes to every machine and wherever the owner pushes it;
- files larger than `copyCommitFileMaxBytes`, which GitHub does not take;
- a repository inside the copy (its name ends with `/`), of which a commit would hold a name only; also one whose `.git`
  leads nowhere, as a helper's worktree after the project moved, whose files git lists as if they were the copy's own;
- a file of `contract.CopyLocalFiles` that the project's folder has, and any file that is the same there and not behind a
  link, while the target's commit has none at that path. The copy got it from the folder (§3), and a merge could not land
  over a file that git does not track. Once the target has it, it is committed and merged like any other;
- what a command wrote into a folder of `contract.CopyRemadeFolders` in which the copy's commit has nothing: a project
  can have forgotten to ignore its `node_modules`. `leftOut` names such a folder (with a `/`) only when people also give
  its name to work of their own (`contract.CopyUnsureFolders`, such as `build`) and the project's folder has none there;
- what `Restore` put aside (`lunafold-saved`, §10).

A new file of these that the session staged itself (`git add -A`, or `-f`) is taken out of the index again. A worktree of
the project's own repository inside the copy, as agents make for their helpers, is neither committed nor named: its work
has a branch of its own.

`other_branch`: the copy is not on its branch. `in_progress`: a merge, rebase, cherry-pick, revert or bisect runs in
it, or conflicts are left in it, as after `git stash pop`, which leaves them in the index alone: a commit would take
the conflict marks for work. `busy`: another git works in the copy right now. `folder_gone`: somebody deleted its
folder; its commits are on its branch, and `Restore` brings it back.

**Bringing up to date.** When the target has commits that the copy lacks, `git merge-tree --write-tree` merges the two
without touching a file, with the target's side first: `merge=ours` in a `.gitattributes` keeps the target's version
then, as for an owner who merges the branch. Its exit status counts, 0 for a merge that fits and 1 for one that does
not: the list of files can be empty then.

- It fits: a merge commit with the copy's commit first and the target's second. The copy's branch and folder go to it
  as in §8. A merge, not a rebase: a rebase would write commits again that somebody may have read or pushed.
- It does not: state `conflicts` with the commit to merge and the files. Nothing changed. The way on is `git merge
  <commit>` in the copy, by its session or by hand, and the same call again.
- When the target has every commit of the copy, the copy goes to the target's commit itself, without a merge commit.
  `base` goes with it while the copy never had a commit of its own.
- `conflicts` also names a file of the copy that no commit holds (ignored, or left out) and that is in the way of a
  file which the target brings, as in §8.

**From where the copy's work counts.** Git counts from the newest commit that both sides have. That is wrong in two
cases, and then the work counts from the newest commit of the target that the copy took in, which its record keeps:

- The owner took that commit off the target, by `git commit --amend` or `git reset`. Git would bring back with the copy
  what he removed. (The old commits stay in the history of the copy's branch, as after a `git merge` by hand.) When he
  reset the target to before the copy's own merge, the work counts from there, so the copy keeps it.
- A merge was undone that had commits of this copy in it: another copy had merged this one's branch. Git would take
  this copy's work out with it.

The commit of `conflicts` is one that Lunafold made for these cases, with the target's files, so a `git merge` by hand
counts from there as well.

## 6. The check

- **Which text.** `check.sh` as the target's newest commit has it, or, when git does not track it, as the project's
  folder has it. The same for `copy.sh`. Never the copy's own version: a session does not judge itself. A link that
  leads out of the project is no script. Without a `check.sh` nothing is checked or merged (`no_check`).
- **Approved.** A text runs on a computer only after the owner saw it once, for this repository on this device (§7). The
  yes counts for the text under its name, and for every later copy: the check runs their code as the owner, with the
  files of §3 step 3, before anybody looks at what they changed. Whoever asks for that yes says so.
- **Where.** In a checkout of its own, made for each run and removed after it: `check-<name of the copy's folder>` in
  the copies folder, at exactly the copy's commit. It is a repository by itself that has the project's objects
  (`objects/info/alternates`), the project's branches and tags as they are now, the project's settings (`include.path`)
  and the copy's sparse patterns. Not the owner's stash and not §10's refs. So git lists it nowhere, and whatever a script
  does there with git, a commit, a tag, a setting, a stash or a lock file, never reaches the project. It gets files from
  the project's folder as a copy does (§3 step 3), and the two texts over whatever the commit has at their paths, never
  through a link out of the checkout; git takes them as unchanged (`update-index --assume-unchanged`). The disk must have
  room as for a copy (`disk_full`). The copy itself is not touched: work in it can go on meanwhile.
- **What runs:** `copy.sh make`, `check.sh`, and in every case `copy.sh drop`. Each runs with the program that its
  first line names, else `sh`, in the top folder of the checkout, without a terminal, with an empty stdin and without
  Lunafold's own variables. A script that runs longer than `copyScriptTimeoutMs` ends: SIGTERM to its process group,
  SIGKILL after `agentExitWaitMs`. What a script leaves running in its group ends the same way, and all of it when
  Lunafold itself ends or is killed. The output goes to `<copyId>.log` (config.md §1), which keeps the newest
  `logMaxBytes` and begins anew with each check. A line of Lunafold's own begins with `== ` and names the script. What a
  `copy.sh drop` that ended with 0 said is not kept, so the log ends with what the check said last.

| Variable | Value |
|---|---|
| `CI` | `1`, in the check only |
| `LUNAFOLD_COPY` | the copy's `name`; in the check `<name>-check` |
| `LUNAFOLD_PORT_BASE`, `PORT` | the first of `copyPortBlockSize` ports; the check has a block of its own |
| `COMPOSE_PROJECT_NAME` | `<project's folder>-<LUNAFOLD_COPY>` in lower case, with nothing but `a` to `z`, `0` to `9`, `-` and `_`, and none of the last two at its start: what Docker Compose takes |
| `GIT_CEILING_DIRECTORIES` | the copies folder: git looks for no repository above it |

`copy.sh` is called with one word. `make`: install what the checkout needs, and make a database or values of its own,
named after `LUNAFOLD_COPY`. It may be called again for the same name, and then starts clean. `drop`: remove them. It
ends with 0 when there is nothing. In a copy it runs `make` when the copy is made or brought back, and `drop` before
the copy goes, also one that goes half made because its `make` was stopped or cut (§11): what that began, such as a
database, would keep the copy's ports.

A copy can have another version of `copy.sh` than the approved one, or none. Then the approved text runs from a file
beside it (`.lunafold/.approved-copy.sh`) that goes with the end of the run and is in no commit: a script may look for
its project from where it is itself (`cd "$(dirname "$0")/.."`). When `.lunafold` there is a file or a link that leads
out of the copy, the script does not run, and the log says so.

- **Passed:** `check.sh` ended with 0, no file that git tracks differs from the commit, apart from those that differed
  before a script ran (a filter can do that), and the two texts are what they were. A script that commits or switches in
  the checkout changes nothing about it: the comparison is with the checked commit. Else `check_failed` with `failure`:
  `exit` (with `exitCode`: 128 and its number for a signal, 127 for a program that is not there), `timeout` (no
  `exitCode`; also for `copy.sh make`), `prepare` (`copy.sh make` failed, with its `exitCode`) or `changed_files` with
  the `paths` and `exitCode` 0: a check that first changes files says nothing about the commit.
- A passed check counts for its commit and these texts. It does not run again for them.

## 7. What waits for the owner

A copy whose check passed merges by itself, unless one of these holds. Then its state is `review`:

| `reason` | When |
|---|---|
| `check_new` | the owner has not seen this text of `check.sh` or `copy.sh` for this repository on this device. `review.texts` has it. It is asked before the text runs, together with the others |
| `no_copy_script` | the project has no `copy.sh`, so the check may have used the database of the project's folder. A project that needs nothing of its own says so with one that holds only `exit 0` |
| `checks_changed` | the copy changes `.lunafold/`, or a program of the project that one of the two texts names, such as `scripts/ci.sh` |
| `tests_changed` | it changes or deletes a test, or adds or changes the settings of the tests. A new test does not wait |
| `build_changed` | it changes a build or CI file, or in a `package.json` or a `pyproject.toml` a field that runs something or sets the tests, such as `scripts` |
| `runs_code` | it changes a file that a tool runs by itself: the protected paths (state.md §10.4), which have every agent's files in a project, and the like |
| `key` | a line it adds is shaped like a key, as D-828 finds one in a text that a person looks at: a private key, a URL with a password, a value with the shape of a token, but not a name such as `hf_hub_download`. Or it changes a file of the never-synced list. An older commit of the copy counts as well, also when a newer one took that out again: it goes along with the merge, and wherever the owner pushes it |
| `left_out` | `leftOut` names files (§5), which the check did not see |

- The files are those that differ between the target's commit and the copy's. The path lists are in
  `examples/copies/CopyReviewRules.json`, equal to `contract.CopyReviewRuleLists`, compared folded and at any depth.
- **`review.id`** is the SHA-256 of every changed file (path, mode, object id), the reasons other than `check_new` with
  their files, and the two texts. The owner's answer carries it. It counts as long as the id is the same, also after the
  target went on with other files. Once the copy, a text or a reason changes, there is a new id and a new question. The
  answer approves the two texts as well, for the repository at this path: another project that takes its place with the
  same two texts is not asked about them.
- **There is no other way past the check.** A failed check, a conflict and a missing check merge nothing, whoever
  asks.
- The rules go by names and by the shape of a line. They bring the usual ways to the owner's eyes, and are no wall
  against a session that hides something on purpose: its code runs as the owner anyway.

## 8. The merge

1. The copy is saved, up to date and checked (§5, §6), and nothing waits for the owner (§7).
2. The merge commit: its first parent is the target's commit, its second the checked commit, and its tree is that of
   the checked commit. Subject `Merge branch 'lunafold/<name>'`, as git writes it, with the title below.
3. It goes onto the target only as a fast-forward:
   - **In the folder that has the target checked out** (`git worktree list`), nearly always the project's: `git merge
     --ff-only --no-autostash --no-overwrite-ignore --no-verify-signatures --no-squash --no-stat <commit>`. Git
     changes the files that differ between the two commits and nothing else. Other files stay as they are: edited,
     staged, untracked or ignored. Git refuses as a whole when one of its files is edited or in the way. Three things it
     does without a word, so Lunafold looks before git runs, and waits for these files as well:
     - it writes a file again that was deleted without a commit;
     - where a file becomes a folder or the other way round, in the merge or in the folder, it can delete what is staged
       there, from the disk and from the index: a staged `docs/a` when the merge brings or deletes a file `docs`, and
       with `core.ignorecase`, as on a Mac, a staged `new` when `new/x` comes. So whatever the index has in such a place
       is in the way, and so is a file of the merge that the index has neither as the one commit nor as the other;
     - in a sparse checkout it writes over every file that it does not track and that is at the place of a new one.

     What the merge takes away itself is not in the way, also when only the case of a name changes. A folder that git
     lists for the target and that is gone is an error, which names `git worktree prune`.
   - **When no folder has it,** only the branch moves: `git fetch --no-tags --no-prune --no-write-fetch-head .
     <commit>:refs/heads/<target>`. Git refuses that for a branch that a folder uses, also in a rebase or a bisect.
4. **Lunafold holds the folder meanwhile.** Git looks at the folder first, lets go of its own lock before it moves the
   branch, and asks nobody in between. A person who switched at that moment had the merge on another branch, and one who
   committed had half of it in his commit. So from its last look on until the branch has moved, Lunafold has the folder's
   `index.lock` itself, with its own words in it, and no other git can stage, commit or switch there: it says that the
   lock is taken, and works when it is tried again. Lunafold's git works on a second index beside it
   (`index.lunafold`), which takes the place of the first when the branch is there. A `git switch -c` needs no such
   lock. So a hook of Lunafold's own (`reference-transaction`) lets this git move no branch but the target. When no
   folder has the target, the project's folder is held: nobody comes to it there meanwhile.
5. Afterwards the target must be at the commit. Anything else is an error, and §11 applies.

- **`waiting`:** `files` with the files that are changed or in the way: what Lunafold found itself, else git's own
  list. For a folder in the way of a file the list has the folder. `busy`: another git holds a lock of the index, of
  `HEAD`, of `ORIG_HEAD`, of the target or of reftable's tables, or a merge, rebase, cherry-pick, revert or bisect runs
  in the folder, or conflicts are left in it (git merges nothing then); for a target that no folder has, a rebase or a
  bisect that began on it. Nothing changed. The next call goes on from the check that passed.
- **The target went on during the check,** or somebody came to it or left it in the folder at the moment of the merge:
  the copy is brought up to date and checked again, at most `copyMergeRoundsMax` times in one call, then `waiting` with
  `target_moves`. That also when the copy has new work by then: half of what its session does now does not land, and
  its folder does not change under it.
- **One at a time.** Checks and merges of one repository run in turn. So the second of two copies is always checked
  with the first one inside. `Undo` and `Update` do not wait for them.
- **Nothing left to merge:** `merged` when no file differs between the copy's commit, brought up to date, and the
  target's: also after the owner merged the work by hand, as a commit of his own. `merge` is not set by that.
  `nothing_new` when the copy never had a commit; `details.paths` names `leftOut`.
- Settings that would make another commit, or touch other files, are overridden: `branch.<target>.mergeOptions` (with
  `-s ours` git makes a merge without the work, even under `--ff-only`), `merge.ff`, `merge.autoStash` (it can leave
  conflict marks in an edited file) and `merge.verifySignatures`.
- **As with git by hand:** what an editor saves into a file of the merge in the moment in which git writes that file is
  gone. Git looks at all files first and then writes them. The same when the target is checked out in two folders
  (`git worktree add -f`): the other one stays behind. And a `git stash pop` that began before the merge and ends after
  it writes its older index back: new files of the merge stay on the disk, but untracked, and the next commit leaves
  them out until somebody adds them again.

## 9. Undo

Undo is a commit. It never takes a commit off a branch, so it works after newer commits, and after a push.

1. The newest merge of the copy must be on the target, else `not_merged`; the same when the merge was taken back
   already, by Lunafold or by hand. The new commit has the target's tree without what the merge brought, computed as in
   §5. When newer commits changed the same lines, `undo_conflicts` names the files.
2. Subject `Revert "Merge branch 'lunafold/<name>'"`, as `git revert -m 1` writes it, and its words `This reverts commit
   <merge>`. It lands as in §8. `undo_waits` names the files when one that it changes is changed or in the way in the
   folder (§8). It names none when another git works in the folder, or when the target moved `copyMergeRoundsMax` times
   meanwhile.
3. **The copy keeps its work.** To git the work is merged, so the next merge from the target would delete it from the
   copy, and a merge of the copy would bring nothing. So the copy's branch gets two commits: one that merges in the
   target as it was before the undo, and one that merges in the undo without its changes. After that the work is what
   the copy has and the target lacks, and it can be merged again. This runs with the undo. When the copy cannot take
   it then, because of a conflict or because its folder is gone, its next `Update` does it.
4. **The same after a `git revert -m 1` by hand.** The copy's next `Update` finds it by those words. A revert that says
   something else is not found, and then git takes the work out of the copy; its commits stay in the history.

The state is `working` again. A copy whose folder is gone stays `kept` or `saved`, and takes the undo in with its first
`Update` after `Restore`.

## 10. Keeping, saving, bringing back

`Remove` takes a copy's folder away. With `keepBranch` its branch stays (`kept`), else that goes too (`saved`). In both
cases `Restore` brings the copy back until `savedUntil`, `copySavedDays` later. Nothing asks first. Who calls it ends
the session's programs before: what a program still writes into the folder while it goes is not kept.

1. What is not committed is committed as in §5. A folder that is closed to its owner (such as mode 000) is opened first:
   git says nothing of what is in it, and ends with 0. The `index.lock` of a git that died with its session is no
   obstacle: the copy's index goes in any case.
2. `copy.sh drop` runs when the owner approved its text.
3. The folder gets the name `.gone-<name of the copy's folder>` in the copies folder, in one step. From here on nobody
   works in it, and every step below can run again after a crash (§11).
4. Files that git does not hold (ignored ones, those that §5 leaves out, and what is in a repository inside the copy of
   which a commit has only the name) move to `.saved-<name of the copy's folder>` in the copies folder. Two kinds do
   not: folders of `contract.CopyRemadeFolders` in which git tracks nothing (those of `contract.CopyUnsureFolders` only
   when git ignores them), and files that a copy gets from the project's folder anyway (§3 step 3) and that are the same
   there, with the same mode. What a link leads to is not the copy's and is not touched.
5. What step 1 could not commit (in the middle of a rebase, on another branch, beside a repository that was added by name,
   or hidden from git by `--assume-unchanged` or `--skip-worktree`) becomes a commit beside the branch. What §5 leaves out
   is in no such commit either, also when the session staged it.
6. `refs/lunafold/saved/<copyId>/0` names the branch's commit. `/1` and up name what else only the copy had: its
   `HEAD` on another commit, the commit of step 5, what a rebase put aside, and commits that only its own reflog names.
7. The worktree goes, and without `keepBranch` the branch. The record says `kept` or `saved`. Last, the folder is
   deleted.

Nothing is deleted before step 6 is done. When a step before 7 fails (a file has no place, git fails) or the caller
stops, `Remove` returns the error and the copy is as it was: its folder at its place, with every file back in it, and
with what a program wrote at that place meanwhile. From step 7 on the removal is finished, also when the caller stops.
A folder that cannot be deleted then (files of a container that ran as root) stops nothing: the copy is saved, and the
next call tries again. Until it is gone, the same copy cannot go a second time. A branch that another folder has checked
out, or that a lock file keeps from going, is not deleted: such a copy is `kept`.

`Restore` makes the worktree again at the same place, on the same branch, at the saved commit; when a kept branch went
on since, at its newest commit. When somebody made the branch of a `saved` copy again, such as `git switch` from what the
session had pushed, it can lack the last work: an older one goes on to the saved commit, and for one that went another
way, or that a folder has checked out, the copy gets the next free branch name (§2) at the saved commit. The disk must
have room as for a new copy (`disk_full`). The copy gets from the project's folder what it lacks and what was not saved
of it (§3 step 3), then the saved files, and `copy.sh make` runs. In this order: only a folder that is whole gets the
copy's own files, so a crash never leaves half a file that passes for the copy's. What finds something else in its place
goes into a folder `lunafold-saved` beside it, with its name, which no commit takes and `leftOut` names. A `Restore` that
fails, or that the caller stops, leaves the copy saved as before, after `copy.sh drop`. The refs `/1` and up stay as long
as the copy has a record. `Sweep` deletes the refs and the files of a copy that is past its `savedUntil`; a kept branch
stays.

A copy whose folder somebody deleted by hand is `kept` from then on, and what was staged in it becomes a commit on its
branch. What the repository has of its worktree stays until `Remove` or `Restore`: so a folder that comes back, or that
was only moved, is `working` again with the next call. When the repository knows nothing of the copy any more (no branch,
no worktree, no saved commit), its record goes.

## 11. After a crash

What an operation changes is written down before it begins, in one file for each copy (config.md §1). The next call
puts right what a process that died left behind, in every copy of the project. The git that changes something holds the
copy's lock as well, so a lock that is free says that both are gone.

| It was | Then |
|---|---|
| making a copy | `copy.sh drop` runs in it when its folder is there, and the half made copy goes: nobody had it yet |
| saving (§5) | it is done when its commit is on the branch, else the copy is as before, and the next save commits |
| moving a branch and a folder from one commit to another (§5, §8, §9), and the branch is at the new one | it is done. A copy that was brought up to date so is `working`, unless it was `merged` |
| the same, and the branch is where it was | file by file: a file with the new content, one that is gone and one that git had begun to write (it is the beginning of the new content) get the old content back. Any other content is somebody's and stays. What a file was before the merge began stays too: deleted by somebody, staged already as the merge has it, or not on the disk because a sparse checkout leaves it out. Afterwards nobody can tell these from what git did, so the step that is written down first names them. A file that a commit of the folder changed since stays as that commit has it. The folder's index was not touched yet (§8 step 4). When git pruned the new commit meanwhile, the folder is left as it is. Then the call starts over |
| checking | the checkout goes, and the copy is `working` |
| removing | it goes on. When it cannot be finished, the copy comes back as it was (§10) |
| bringing back | as for making: what was saved is still saved |

A killed git also leaves lock files. Of `HEAD.lock`, `ORIG_HEAD.lock`, `packed-refs.lock`, the lock of the branch and
`reftable/tables.list.lock`, those go whose time is at most 2 s before the operation began (a disk can round a time down)
and at most `gitLockMaxWaitMs` after it. An `index.lock` goes only when Lunafold's words are in it, however old it is:
another one belongs to a git that may still work. A Lunafold that is killed in the moment of a merge leaves its own
there, and git in that folder says so until the next call, which every start of a daemon with this engine makes
(`Sweep`). So that this stays rare, a git that changes something runs to its end, also when Lunafold is told to stop:
even SIGTERM leaves a folder half way.

A project's folder that was renamed or moved keeps its copies: the reason of each worktree's lock, and the refs of §10,
name them. A call in the folder takes them over, also when the copies folder moved along. Any other call finds a renamed
project when a folder beside the old place has the same repository, by the number of its folder on the disk, which a
duplicate does not have. `git worktree repair` sets the links right, also of a copy whose folder was moved. It stops at
the first worktree of the project that it cannot write into, and then Lunafold writes the copy's `.git` itself. A project
that was duplicated with its `.git` takes none over while the original names them.

## 12. How git runs

- With the owner's settings, name and filters, except `core.hooksPath=/dev/null`, `core.fsmonitor=false`, `gc.auto=0`,
  `maintenance.auto=false`, `submodule.recurse=false`, `log.showSignature=false` and `safe.bareRepository=explicit`: a
  folder of the project that looks like a repository could have settings that run programs. A git that changes something
  also gets `hook.<name>.enabled=false` for every hook that git's configuration names (git 2.54 runs those whatever
  `core.hooksPath` says), and where a branch moves `branch.<branch>.mergeOptions=` and `protocol.file.allow=always`.
  These go through `GIT_CONFIG_COUNT`, since such a name can hold a `=`. The reflog of a branch that Lunafold moved says
  `lunafold`. The project's hooks are for its people: a `post-checkout` that installs packages would run at every step.
  Only the hook of §8 step 4 runs. No commit of Lunafold's is signed: signing can ask for a password, and nobody may be
  there.
- Without the variables that point git at another repository (`git rev-parse --local-env-vars`) and without Lunafold's
  own (`LUNAFOLD_*`, some of which are tokens), without a terminal, and with `GIT_TERMINAL_PROMPT=0`,
  `GIT_OPTIONAL_LOCKS=0`, `GIT_LFS_SKIP_DOWNLOAD_ERRORS=1`, `GIT_NO_REPLACE_OBJECTS=1` (`git replace` could show other
  content than the merge has) and, in a copy, `GIT_CEILING_DIRECTORIES`.
- Without a git name or address on the device: `Lunafold <lunafold@localhost>`.
- Another git can be in the way for a moment, and then git dies: the `git gc` that a session's own commit can start takes
  empty folders of objects away ("unable to create temporary file"), and a list of branches or worktrees meets one that
  is just made or goes ("bad object", "failed to read commondir"). So a command that puts objects into the repository
  (`add`, `commit`, `commit-tree`, `merge-tree`, `write-tree`), reads such a list (`rev-list`, `worktree list`) or sets
  links right (`worktree repair`) and fails runs once more: what it did before does not matter. No other command does.
- Lunafold runs no `stash`, `reset`, `clean`, `rebase`, `push` or `gc` in a project's folder or in a copy. The checkout
  of a check is neither: `git reset --hard <commit>` writes its files.

## 13. The command

`lunafold copies <verb>`, in a project's folder or in a copy. `<copy>` is a name in this project, or a copy id. With
`--json` it prints the `LocalCopy`, or for `list` the `CopyList`, and nothing else on stdout.

| Verb | Does |
|---|---|
| `make <title>` | `Make`. Says where the copy is, what stays in the project's folder and what the copy lacks |
| `list` (or no verb), `--all` | `List` |
| `update <copy>` | `Update` |
| `check <copy>` | `Check` |
| `merge <copy>` | `Merge` |
| `undo <copy>` | `Undo` |
| `keep <copy>`, `discard <copy>` | `Remove`, with and without `keepBranch` |
| `restore <copy>` | `Restore` |

- In `review`, `check` and `merge` say why, with the files, and with the texts of `review.texts`. At a terminal (stdin and
  stdout) they ask, and go on after a yes. Without one, and with `--json`, they only say why: the agent whose work it is
  must not answer for the owner, so there is no flag for a yes either. What a file or a script holds is printed with its
  control characters shown, so nothing hides on the screen.
- After a failed check they print the last `copyLogLinesShown` lines of the output and the path of the rest.
- Exit status: 0 when the verb did what it says; 3 when the copy stands at `conflicts`, `check_failed`, `review` or
  `waiting` instead; 1 for a refusal or an error; 2 for a wrong command line; 130 after Ctrl-C.
- Every call runs `Sweep` first. It needs no daemon, no router and no config file.

## 14. The record and the seam

`LocalCopy` (schema `copies.json`) is what the seam returns and `--json` prints. It holds absolute paths of this
device, so it does not leave the device as it is.

| Field | Meaning |
|---|---|
| `copyId` | `cpy_<ulid>` |
| `project`, `path` | the project's folder, the copy's folder |
| `title`, `name`, `branch`, `portBase` | §2 |
| `target`, `base` | the branch it merges into, and the commit it was made from, or the target's commit that it went to while it had no commit of its own (§5) |
| `state` | below |
| `uncommitted`, `lacks` | what the copy does not have (§3) |
| `leftOut` | files of the copy that no commit holds (§5) |
| `work` | from `List`, while it has a folder: its commits that the target lacks, its files that are not committed |
| `conflicts`, `waiting` | in these two states only (§5, §8) |
| `check` | the newest run (§6): `commit`, `scripts` (SHA-256 of the two texts), `result`, `failure`, `exitCode`, `paths` |
| `review` | `id`, `reasons` with their files, `texts` that the owner has not seen, by path, `approvedAt` (§7) |
| `merge` | the newest merge (§8): `commit`, `into`, `at`, and `undone` (§9) with `commit`, `onto`, `at` |
| `savedUntil` | §10 |

| State | Means |
|---|---|
| `making` | not whole yet |
| `working` | work goes on; what it has now was not checked |
| `conflicts` | §5 |
| `checking` | the check runs |
| `check_failed` | §6 |
| `review` | it waits for the owner (§7) |
| `ready` | the check passed, and nothing waits for the owner (after `Check`) |
| `waiting` | §8 |
| `merged` | everything it has is on the target. New work makes it `working` |
| `kept`, `saved` | its folder is gone (§10) |

The seam is `contract.Copies` (Go), built by `contract.NewCopies(CopiesDeps)`: `Make`, `List`, `Update`, `Check`,
`Merge`, `Undo`, `Remove`, `Restore`, `Sweep`. Where a copy stands is in the result. An error is a refusal, or a
failure of git or of the disk. Refusals besides those of §4: `other_branch`, `in_progress`, `folder_gone`,
`nothing_new`, `no_check`, `busy` (another command works on this copy, or another git in its folder), `not_merged`,
`undo_conflicts`, `undo_waits`. An unknown copy is `not_found`. Different copies can be worked on at the same time, from
several processes.
