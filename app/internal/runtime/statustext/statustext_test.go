package statustext

import (
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestNumbersAndSizes(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 8100: "8,100", 1234567: "1,234,567"} {
		if got := Number(n); got != want {
			t.Errorf("%d is %q, want %q", n, got, want)
		}
	}
	for bytes, want := range map[int64]string{5: "1 MB", 999_400_000: "999 MB", 999_600_000: "1.0 GB", 99_940_000_000: "99.9 GB", 120_000_000_000: "120 GB"} {
		if got := Size(bytes); got != want {
			t.Errorf("%d is %q, want %q", bytes, got, want)
		}
	}
}

func TestAt(t *testing.T) {
	zone := time.FixedZone("here", 5*3600+1800)
	w := Words{Now: time.Date(2026, 12, 31, 23, 50, 0, 0, zone)}
	for at, want := range map[time.Time]string{
		time.Date(2026, 12, 31, 14, 2, 0, 0, zone):    "14:02",
		time.Date(2026, 12, 30, 18, 20, 0, 0, zone):   "yesterday, 18:20",
		time.Date(2027, 1, 1, 1, 30, 0, 0, zone):      "tomorrow, 01:30",
		time.Date(2026, 1, 2, 15, 4, 0, 0, zone):      "Jan 2, 15:04",
		time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC): "14:30",
	} {
		if got := w.At(at.UnixMilli()); got != want {
			t.Errorf("%v is %q, want %q", at, got, want)
		}
	}
}

// Names of files come from any machine: none may move the cursor, hide a part of itself or start a line of its own.
func TestSafe(t *testing.T) {
	for in, want := range map[string]string{"data/set.bin": "data/set.bin", "caf\u00e9 \u65e5": "caf\u00e9 \u65e5", "a\nb\tc\r": `a\nb\tc\r`, "\x1b[2J": `\x1b[2J`, "a\xffb": `a\xffb`,
		"exe\u202etxt": `exe\u202etxt`, "it's": "it's", "\u009b2J": `\u009b2J`} {
		if got := Safe(in); got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
}

func TestFolder(t *testing.T) {
	for home, paths := range map[string]map[string]string{
		"/Users/sam":   {"/Users/sam/dev": "~/dev", "/Users/sam": "~", "/Users/samuel/dev": "/Users/samuel/dev", "/work\n": `/work\n`},
		`C:\Users\sam`: {`C:\Users\sam\dev`: `~\dev`, `D:\dev`: `D:\dev`},
		"":             {"/dev2": "/dev2"},
	} {
		for p, want := range paths {
			if got := (Words{Home: home}).Folder(p); got != want {
				t.Errorf("%q at home in %q is %q, want %q", p, home, got, want)
			}
		}
	}
}

// "Missing", "macOS says no" and "your own rights" are three things to do.
func TestNoFolder(t *testing.T) {
	const own = "Lunafold may not read the folder /x/dev. Give your user the right to read and change it, and it goes on by itself."
	system := own
	if contract.HostOS() == contract.OSDarwin {
		system = "macOS does not let Lunafold read /x/dev. Allow it: System Settings, Privacy & Security, Files and Folders."
	}
	for who, want := range map[string]string{"": "The folder /x/dev is missing. Connect its disk, or put the folder back, and it goes on by itself.", contract.NoRightSystem: system, contract.NoRightUser: own} {
		s := contract.DaemonSpaceStatus{Path: "/x/dev", LastError: &contract.ErrorBody{Code: contract.CodeForbidden}}
		if who != "" {
			s.LastError.Details = map[string]any{"noRight": who}
		}
		if got := (Words{Home: "/home/sam"}).NoFolder(s); got != want {
			t.Errorf("%q: %q, want %q", who, got, want)
		}
	}
}

func TestProblem(t *testing.T) {
	now := time.Date(2026, 12, 25, 22, 0, 0, 0, time.UTC)
	in := func(d time.Duration) *int64 { ms := now.Add(d).UnixMilli(); return &ms }
	for want, p := range map[string]contract.SyncProblem{
		"a is only here: your hub is full. It tries again at 22:10.":                       {Code: contract.CodeInsufficientStorage, RetryAt: in(10 * time.Minute)},
		"a is only here: today's free limit is used up. It tries again tomorrow, 01:30.":   {Code: contract.CodePlatformQuotaExceeded, RetryAt: in(210 * time.Minute)},
		"a is only here: your hub refused it. It tries again.":                             {Code: contract.CodeForbidden, RetryAt: in(-time.Minute)},
		"a is only here: too big to sync.":                                                 {Code: contract.CodeTooLarge, RetryAt: in(time.Minute)},
		"a is only here: another program has it locked. Close that program, then it goes.": {Code: contract.CodeLocked},
		"a is only here: its name cannot sync. Give it another name.":                      {Code: contract.CodeInvalidPath},
	} {
		if got := (Words{Now: now}).Problem("a", p); got != want {
			t.Errorf("%s: %q, want %q", p.Code, got, want)
		}
	}
}

// Details are Go's own values in the daemon and come as JSON in a command.
// The line of a change that was not used is the Syncer's own; a name in it can do nothing to a terminal.
func TestWarningOfAChangeThatWasNotUsed(t *testing.T) {
	for reason, held := range map[string]bool{"signature": true, "deletes": true, "replaced": false, "not_compared": false} {
		w := contract.Warning{Code: contract.WarnChangeNotUsed, Message: "They were not used (a\x1b[2J.txt)", Details: map[string]any{"spaceId": "spc_1", "reason": reason}}
		if line, got := Warning(w, Safe); got != held || line != `They were not used (a\x1b[2J.txt)` {
			t.Errorf("%s: %q %v", reason, line, got)
		}
	}
}

func TestWarning(t *testing.T) {
	in := func(p string) string { return "~/dev/" + p }
	for _, tc := range []struct {
		code    contract.WarningCode
		details map[string]any
		want    string
		held    bool
	}{
		{contract.WarnInvalidName, map[string]any{"path": "set.bin", "rule": "maxFileBytes", "bytes": 6e9}, "~/dev/set.bin is only here: too big to sync (6.0 GB).", true},
		{contract.WarnInvalidName, map[string]any{"path": "set.bin", "rule": "maxFileBytes", "bytes": 6e9, "limit": int64(5e9)},
			"~/dev/set.bin is only here: too big to sync (6.0 GB). One file can have up to 5.0 GB. To leave it out, add a line to .lunafoldignore.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git/p.pack", "project": "a", "rule": "maxFileBytes", "bytes": 6e9},
			"The newest commits of ~/dev/a are only here, since ~/dev/a/.git/p.pack is too big to sync (6.0 GB).", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git/objects/pack/p.pack", "project": "a", "rule": "maxFileBytes", "bytes": 6e9, "limit": int64(5e9)},
			"The newest commits of ~/dev/a are only here, since ~/dev/a/.git/objects/pack/p.pack is too big to sync (6.0 GB). One file can have up to 5.0 GB. Run `git repack -adk --max-pack-size=4g` in ~/dev/a, then its commits go. To leave them out, add its .git folder to .lunafoldignore.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git/objects/ab/cd", "project": "a", "rule": "maxFileBytes", "bytes": 6e9, "limit": int64(5e9)}, // one object is no smaller in another pack
			"The newest commits of ~/dev/a are only here, since ~/dev/a/.git/objects/ab/cd is too big to sync (6.0 GB). One file can have up to 5.0 GB. To leave them out, add its .git folder to .lunafoldignore.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git/lfs/objects/ab/cd/abcd", "rule": "maxFileBytes", "bytes": 6e9, "limit": int64(5e9)},
			"~/dev/a/.git/lfs/objects/ab/cd/abcd is only here: too big to sync (6.0 GB). One file can have up to 5.0 GB. The commits go on without it.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/run.log", "rule": "not_whole"},
			"~/dev/a/run.log is only here: it changes each time that it is about to go up. Close the program that writes it, then it goes.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git/refs/heads/main", "rule": "commits_left_out"},
			"The branch main of ~/dev/a is only here: a line in .lunafoldignore leaves its commits out. Take that line away, or leave out the whole .git folder.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "a/set.bin", "rule": "newer_elsewhere", "device": "Old Mac"},
			"Old Mac has a newer ~/dev/a/set.bin. Update Lunafold there: `npx lunafold`. If that machine is gone, save the file again here.", true},
		{contract.WarnInvalidName, map[string]any{"path": "film.mp4", "rule": "no_room", "bytes": 5e9, "limit": int64(9e9)},
			"~/dev/film.mp4 is only here: your hub has no room for 5.0 GB. It holds up to 9.0 GB. Make room, or add a card at Cloudflare for more. To leave it out, add a line to .lunafoldignore.", true},
		{contract.WarnInvalidName, map[string]any{"path": "film.mp4", "rule": "no_room", "bytes": 5e9, "limit": int64(4e9)}, // no room that a person makes is enough
			"~/dev/film.mp4 is only here: your hub has no room for 5.0 GB. It holds up to 4.0 GB. Add a card at Cloudflare for more. To leave it out, add a line to .lunafoldignore.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git", "project": "a", "rule": "no_room", "bytes": 5e9},
			"The newest commits of ~/dev/a are only here: your hub has no room for 5.0 GB. Make room, or add a card at Cloudflare for more. To leave it out, add a line to .lunafoldignore.", true},
		{contract.WarnInvalidName, map[string]any{"path": "con"}, "~/dev/con is only here: its name cannot sync. Give it another name.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git/refs/heads/fix", "rule": "case_conflict", "existing": "a/.git/refs/heads/Fix"},
			"The branch fix of ~/dev/a is only here: your hub has the branch Fix of ~/dev/a, and only capital letters tell the two apart. Rename one of them.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git/refs/tags/v1", "rule": "commit_missing"},
			"The tag v1 of ~/dev/a is only here: the commit that it names is gone. Delete it, or bring the commit back.", true},
		{contract.WarnInvalidName, map[string]any{"path": "db", "rule": "unreadable"}, "Lunafold may not read ~/dev/db here, so it does not sync. Give your user the right to read it, then it goes.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.gitignore", "rule": "unreadable"},
			"Lunafold may not read ~/dev/a/.gitignore here, so what changes in ~/dev/a does not go up. Give your user the right to read it, then it goes.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.git/info/exclude", "rule": "unreadable"},
			"Lunafold may not read ~/dev/a/.git/info/exclude here, so what changes in ~/dev/a does not go up. Give your user the right to read it, then it goes.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a.docx", "rule": "in_use"}, "~/dev/a.docx is only here: another program has it open, so nobody can read it. Close it there, then it goes.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.lunafoldignore", "rule": "in_use"},
			"Another program has ~/dev/a/.lunafoldignore open, so what changes in ~/dev/a does not go up. Close it there, then it goes.", true},
		{contract.WarnInvalidName, map[string]any{"path": "read.md", "rule": "name_collision", "existing": "Read.md"},
			"~/dev/read.md is only here: your other machines take its name for that of ~/dev/Read.md, and Lunafold may not rename it here. Rename one of them.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "p/out/a.bin", "rule": "link"},
			"~/dev/p/out/a.bin is not here, since a link stands in its place or in that of a folder above it. Rename the link, then it comes.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "p/out/a.bin", "rule": "file_in_the_way"},
			"~/dev/p/out/a.bin is not here, since a file has the name of a folder above it. Rename that file, then it comes.", true},
		{contract.WarnUnsafePath, map[string]any{"rule": "refused_folder"}, "A linked folder does not sync here. `lunafold doctor` says why.", true},
		{contract.WarnUnsafePath, map[string]any{"path": ""}, "The linked folder, or one above it, is a link. Nothing in it syncs.", true},
		{contract.WarnUnsafePath, map[string]any{"rule": "disk_full", "count": int64(3)}, "The disk is full: 3 files wait for room. Make room, then the rest comes.", true},
		{contract.WarnUnsafePath, map[string]any{"rule": "disk_full", "count": int64(3), "path": "shop/a.bin"}, "The disk is full: 3 files wait for room, such as ~/dev/shop/a.bin. Make room, then the rest comes.", true},
		{contract.WarnUnsafePath, map[string]any{"rule": "disk_full", "count": int64(1), "path": "shop/a.bin"}, "The disk is full: 1 file waits for room: ~/dev/shop/a.bin. Make room, then the rest comes.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "a", "rule": "in_use"}, "~/dev/a is not here as on your other machines: another program is using it. Close it there, then it comes.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "shop/app.db", "rule": "in_use", "database": true}, "~/dev/shop/app.db is in use. It syncs when the program closes it.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "shop/app.db", "rule": "half", "database": true}, "~/dev/shop/app.db: this database waits.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "a", "rule": "big_files_closed"}, "~/dev/a is not here as on your other machines: big files do not work there now. Run `lunafold doctor` there.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "src/aux.c", "rule": "windows_reserved"},
			"~/dev/src/aux.c is not here, since Windows cannot hold this name. Rename it on a machine that has it.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "README.md", "rule": "name_collision"},
			"~/dev/README.md is not here, since the disk takes its name for that of another file. Rename one of the two.", true},
		{contract.WarnUnsafePath, map[string]any{"path": "a", "rule": "of_tomorrow"}, "~/dev/a is not here, since its name cannot be used. Rename it on a machine that has it.", true},
		{contract.WarnDeleteKept, map[string]any{"path": "note-8.md", "count": int64(1), "reason": "changed"},
			"~/dev/note-8.md is back: it was deleted here, and changed on another machine at the same time.", false},
		{contract.WarnDeleteKept, map[string]any{"path": "note-8.md", "count": 5.0, "reason": "changed"},
			"~/dev/note-8.md and 4 more are back: they were deleted here, and changed on another machine at the same time.", false},
		{contract.WarnDeleteKept, map[string]any{"path": "old", "count": int64(2), "reason": "newer"},
			"~/dev/old is back: it had files that were changed on another machine, or that do not sync.", false},
		{contract.WarnGitLocked, map[string]any{"path": "app/.git/index.lock"}, "Git is busy in ~/dev/app, so its changes wait. If no Git runs there, delete index.lock in its .git folder.", true},
		{contract.WarnGitdirOutsideSpace, map[string]any{"path": "fix/.git"},
			"Git does not work in ~/dev/fix on your other machines: its repository is outside the linked folder. Move the repository into the folder too.", true},
		{contract.WarnInvalidName, map[string]any{"path": "a/.claude/settings.json", "rule": "invalid_json"}, "~/dev/a/.claude/settings.json is only here: it is not valid JSON. Repair it, then it goes.", true},
		{contract.WarnProtectedChangePending, map[string]any{"paths": []any{"a/.vscode/tasks.json"}}, "1 protected file waits for your OK: ~/dev/a/.vscode/tasks.json. Run `lunafold review`.", true},
		{contract.WarnProtectedChangePending, map[string]any{"paths": []string{"a/.vscode/tasks.json", "b"}}, "2 protected files wait for your OK, such as ~/dev/a/.vscode/tasks.json. Run `lunafold review`.", true},
		{contract.WarnConflictBranch, map[string]any{"conflictRef": "refs/heads/main-mac"}, "Two machines moved a git branch at once. Both are kept: main-mac.", false},
		{contract.WarnConflictBranch, map[string]any{"path": "shop/.git/refs/heads/fix/login", "conflictRef": "refs/heads/fix/login-from-mac-ab12cd34", "worktree": "login"},
			"Another machine took over the branch fix/login. The worktree login goes on as fix/login-from-mac-ab12cd34.", false},
		{contract.WarnLeaseLostEdits, map[string]any{"paths": []any{"a", "b"}}, "2 files changed here after the session had moved. Each is kept as a copy beside the original.", false},
	} {
		tc.details["spaceId"] = "spc_1"
		w := contract.Warning{Code: tc.code, Details: tc.details}
		if tc.details["rule"] == "half" {
			w.Message = "this database waits."
		}
		if line, held := Warning(w, in); line != tc.want || held != tc.held {
			t.Errorf("%s %v: %q %t, want %q %t", tc.code, tc.details, line, held, tc.want, tc.held)
		}
	}
	if line, held := Warning(contract.Warning{Code: contract.WarnAgentLoginExpiring, Message: "x"}, in); line != "" || held {
		t.Errorf("a warning about no folder: %q %t", line, held)
	}
}

// A file that is refused and a disk that is full have a line of their own. What stops everything is told beside the first, and
// what went wrong on this device is never the hub's fault.
func TestStopped(t *testing.T) {
	one := int64(1)
	refused := contract.SyncDetails{ProblemCount: &one, Problems: []contract.SyncProblem{{Path: "a", Code: contract.CodeTooLarge}}}
	full := []contract.Warning{{Code: contract.WarnUnsafePath, Details: map[string]any{"spaceId": "spc_1", "rule": "disk_full", "count": 5}}}
	elsewhere := []contract.Warning{{Code: contract.WarnUnsafePath, Details: map[string]any{"spaceId": "spc_2", "rule": "disk_full", "count": 5}}}
	for _, tc := range []struct {
		code  contract.ErrorCode
		path  any
		files contract.SyncDetails
		warns []contract.Warning
		want  string
	}{
		{code: contract.CodeUnavailable, want: "your hub does not answer"},
		{code: "provider_error", want: "your hub does not answer"},
		{code: contract.CodeInternal, want: "something went wrong"},
		{code: contract.CodeInternal, path: "shop/db", want: "~/dev/shop/db cannot be read"},
		{code: contract.CodeTooLarge, files: refused},
		{code: contract.CodeInsufficientStorage, files: refused},
		{code: contract.CodeUnavailable, files: refused, want: "your hub does not answer"},
		{code: contract.CodeInternal, files: refused, want: "something went wrong"},
		{code: contract.CodeInsufficientStorage, warns: full},
		{code: contract.CodeInsufficientStorage, warns: elsewhere, want: "your hub is full"},
	} {
		s := contract.DaemonSpaceStatus{SpaceID: "spc_1", State: contract.SyncError, SyncDetails: tc.files,
			LastError: &contract.ErrorBody{Code: tc.code, Message: "x", Details: map[string]any{"path": tc.path}}}
		if got := Stopped(s, tc.warns, func(p string) string { return "~/dev/" + p }); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc, got, tc.want)
		}
	}
	if got := Stopped(contract.DaemonSpaceStatus{State: contract.SyncIdle}, nil, Safe); got != "" {
		t.Errorf("a folder that is level: %q", got)
	}
}
