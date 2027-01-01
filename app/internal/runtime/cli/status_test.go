package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/tray"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// pausedUntil reports whether out says that sync is paused for about length from now.
func pausedUntil(out string, length time.Duration) bool {
	for back := time.Duration(0); back <= 2*time.Minute; back += time.Minute {
		if strings.HasSuffix(out, time.Now().Add(length-back).Format("15:04")+".\n") {
			return strings.HasPrefix(out, "Sync is paused until ")
		}
	}
	return false
}

// `lunafold status` in words: one line when all is well, else one for each thing that is not, with its reason.
func TestStatusPrintsFolderReasonAndWarnings(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	at := func(h, m int) *int64 { ms := time.Date(2026, 12, 25, h, m, 0, 0, time.UTC).UnixMilli(); return &ms }
	n := func(n int64) *int64 { return &n }
	fail := func(code contract.ErrorCode) *contract.ErrorBody {
		return &contract.ErrorBody{Code: code, Message: "a text of the hub"}
	}
	day, capped := fail(contract.CodePlatformQuotaExceeded), fail(contract.CodePlatformQuotaExceeded)
	day.Details = map[string]any{"quota": "doRowsWrittenPerDay", "resetAt": float64(*at(24, 0))} // as it comes over the wire
	capped.Details = map[string]any{"quota": "spendingCap"}
	guard := "cnf_123"
	folder := func(sp contract.DaemonSpaceStatus) contract.DaemonStatus {
		sp.SpaceID, sp.Path = "spc_1", "/Users/sam/dev"
		return contract.DaemonStatus{Version: "0.1.0", DeviceID: "dev_1", Router: contract.DaemonRouterStatus{Connected: true}, Spaces: []contract.DaemonSpaceStatus{sp}}
	}
	with := func(st contract.DaemonStatus, change func(st *contract.DaemonStatus)) contract.DaemonStatus {
		change(&st)
		return st
	}
	idle, syncing := contract.DaemonSpaceStatus{State: contract.SyncIdle}, contract.DaemonSpaceStatus{State: contract.SyncSyncing}
	paused := contract.DaemonSpaceStatus{State: contract.SyncPaused, PendingUploads: 7,
		SyncDetails: contract.SyncDetails{PausedUntil: at(14, 2), PausedReason: contract.SyncPauseUser}}
	warn := func(code contract.WarningCode, details map[string]any) contract.Warning {
		details["spaceId"] = "spc_1"
		return contract.Warning{Code: code, Message: "a text of the file sync", Details: details}
	}
	here := map[bool]string{true: "Mac", false: "computer"}[runtime.GOOS == "darwin"]
	for name, tc := range map[string]struct {
		st   contract.DaemonStatus
		want string
	}{
		"all is well": {with(folder(idle), func(st *contract.DaemonStatus) { st.Leases = make([]contract.DaemonLease, 1) }),
			"Connected. ~/dev is in sync. 1 session runs here.\n"},
		"projects wait for room, by name": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, Waiting: &contract.SyncWaiting{Bytes: 4_700_000_000, Files: 9, For: contract.WaitForRoom, Names: []string{"video", "b\x1b[2J"}, More: n(1)}}),
			func(st *contract.DaemonStatus) {
				st.Hub = &contract.HubUse{UsedBytes: 2_900_000_000, LimitBytes: 3_500_000_000}
				st.Warnings = []contract.Warning{warn(contract.WarnInvalidName, map[string]any{"path": "video", "rule": "no_room", "bytes": 4_600_000_000, "limit": 3_500_000_000}),
					warn(contract.WarnInvalidName, map[string]any{"path": "b\x1b[2J", "rule": "no_room", "bytes": 100_000_000, "limit": 3_500_000_000})}
			}),
			"Connected.\nYour hub holds 2.9 GB of 3.5 GB.\nYour hub is full. 4.7 GB wait on this " + here + ".\n" +
				"video is only here: your hub has no room for 4.6 GB. It holds up to 3.5 GB. Add a card at Cloudflare for more. To leave it out, add a line to .lunafoldignore.\n" +
				"b\\x1b[2J is only here: your hub has no room for 100 MB. It holds up to 3.5 GB. Make room, or add a card at Cloudflare for more. To leave it out, add a line to .lunafoldignore.\nAnd 1 more.\n"},
		"almost full": {with(folder(idle), func(st *contract.DaemonStatus) { st.Hub = &contract.HubUse{UsedBytes: 80, LimitBytes: 100} }),
			"Connected. ~/dev is in sync.\nYour hub holds 1 MB of 1 MB.\n"},
		"room enough": {with(folder(idle), func(st *contract.DaemonStatus) { st.Hub = &contract.HubUse{UsedBytes: 79, LimitBytes: 100} }),
			"Connected. ~/dev is in sync.\n"},
		"files wait": {folder(contract.DaemonSpaceStatus{State: contract.SyncSyncing, PendingUploads: 3, SyncDetails: contract.SyncDetails{OldestPendingAt: at(13, 58)}}),
			"Connected.\n~/dev: 3 files wait to go up, the oldest since 13:58.\n"},
		"files come": {folder(contract.DaemonSpaceStatus{State: contract.SyncSyncing, PendingDownloads: 8100}), "Connected.\n~/dev: 8,100 files are coming.\n"},
		"files come, and nobody has counted them": {folder(contract.DaemonSpaceStatus{State: contract.SyncSyncing, PendingDownloads: 1, Counting: true}), "Connected.\n~/dev: files are coming.\n"},
		"a large file comes": {folder(contract.DaemonSpaceStatus{State: contract.SyncSyncing, PendingDownloads: 3, Coming: &contract.LargeComing{Path: "demo/film.mp4", Bytes: 5_000_000_000}}),
			"Connected.\n~/dev: 3 files are coming, now demo/film.mp4 (5.0 GB).\n"},
		"first look":  {folder(syncing), "Connected.\n~/dev: looking through its files.\n"},
		"his pause":   {folder(paused), "Connected.\nSync is paused until 14:02. 7 files wait. `lunafold sync resume` ends the pause now.\n"},
		"folder gone": {folder(contract.DaemonSpaceStatus{State: contract.SyncPausedRootMissing}), "Connected.\nThe folder ~/dev is missing. Connect its disk, or put the folder back, and it goes on by itself.\n"},
		"no answer": {folder(contract.DaemonSpaceStatus{State: contract.SyncError, LastError: fail(contract.CodeUnavailable)}),
			"Connected.\n~/dev: syncing stopped: your hub does not answer. It tries again.\n"},
		"a refused file, whose name would clear the screen": {folder(contract.DaemonSpaceStatus{State: contract.SyncError, PendingUploads: 2,
			LastError: fail(contract.CodeInsufficientStorage), SyncDetails: contract.SyncDetails{ProblemCount: n(2), Problems: []contract.SyncProblem{
				{Path: "data/set.bin", Code: contract.CodeInsufficientStorage, RetryAt: at(14, 10)}, {Path: "a\x1b[2J\nb\u202e", Code: contract.CodeTooLarge}}}}),
			"Connected. Everything else in ~/dev is in sync.\ndata/set.bin is only here: your hub is full. It tries again at 14:10.\n" +
				`a\x1b[2J\nb\u202e is only here: too big to sync.` + "\n"},
		"more than it names": {folder(contract.DaemonSpaceStatus{State: contract.SyncError, PendingUploads: 21, LastError: fail(contract.CodeTooLarge),
			SyncDetails: contract.SyncDetails{ProblemCount: n(21), Problems: []contract.SyncProblem{{Path: "a", Code: contract.CodeTooLarge}}}}),
			"Connected. Everything else in ~/dev is in sync.\na is only here: too big to sync.\nAnd 20 more.\n"},
		// That line goes once it was read, so it always stands there.
		"files that do not sync, and the line of what was kept": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, PendingUploads: contract.SyncProblemsMax + 1,
			SyncDetails: contract.SyncDetails{ProblemCount: n(contract.SyncProblemsMax + 1), Problems: slices.Repeat([]contract.SyncProblem{{Path: "a", Code: contract.CodeTooLarge}}, contract.SyncProblemsMax)}}),
			func(st *contract.DaemonStatus) {
				st.Warnings = []contract.Warning{warn(contract.WarnChangeNotUsed, map[string]any{"reason": "replaced"})}
			}),
			"Connected. Everything else in ~/dev is in sync.\n" + strings.Repeat("a is only here: too big to sync.\n", contract.SyncProblemsMax) + "And 1 more.\na text of the file sync\n"},
		"warnings": {with(folder(idle), func(st *contract.DaemonStatus) {
			st.Warnings = []contract.Warning{warn(contract.WarnInvalidName, map[string]any{"path": "a/con"}),
				warn(contract.WarnSettingsContainsSecret, map[string]any{"path": "a/.claude/settings.json"}), warn(contract.WarnSettingsContainsSecret, map[string]any{"path": "a/.claude/settings.json"}),
				{Code: contract.WarnAgentLoginExpiring, Message: "about no folder"}}
		}), "Connected. Everything else in ~/dev is in sync.\na/con is only here: its name cannot sync. Give it another name.\na/.claude/settings.json has a key in it, so it does not sync. Take the key out of the file, then it goes.\n"},
		"files that never leave this computer": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, LastSyncAt: at(13, 57), Stays: []contract.HomeFiles{
			{Why: contract.HomePrivate, Count: 14, Files: []string{"model/key.pem", "model/.npmrc", "model/a/tls.key"}},
			{Why: contract.HomeLink, Count: 1, Files: []string{"model/shared"}}, {Why: contract.HomeServer, Count: 1, Files: []string{"model/pg/"}}}}), func(st *contract.DaemonStatus) {
			st.Warnings = []contract.Warning{warn(contract.WarnUnsafePath, map[string]any{"path": "a/cloud.txt", "rule": "not_syncable"})}
		}), "Connected. Everything else in ~/dev is in sync.\n" +
			"a/cloud.txt stays only here: it is no ordinary file, or it lies at another place, such as another disk or OneDrive. Put the file itself there, then it syncs.\n" +
			"model/key.pem, model/.npmrc, model/a/tls.key and 11 more stay on this computer, since their names say that they can hold keys or passwords. What a command needs of it belongs in .env, whose values go along encrypted. If git tracks it, your other machines have it as it was last committed. " +
			"If it holds no secret, it can go to your other computers: lunafold spaces allow-secret spc_1 'model/key.pem'\n" +
			"What is behind model/shared stays on this computer, since the link leads to a place that does not go along. Put the files themselves there, then they go along.\n" +
			"model/pg/ stays on this computer, since a database server keeps its files there. To have its data elsewhere, let the database write a dump into the folder.\n"},
		"a talk whose name says key": {folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, Stays: []contract.HomeFiles{{Why: contract.HomePrivate, Count: 1, Files: []string{"Talk.key"}}}}),
			"Connected. ~/dev is in sync.\n" +
				"Talk.key stays on this computer, since its name says that it can hold a key or a password. What a command needs of it belongs in .env, whose values go along encrypted. If git tracks it, your other machines have it as it was last committed. " +
				"If it holds no secret, it can go to your other computers: lunafold spaces allow-secret spc_1 'Talk.key'\n"},
		"names that this disk cannot hold": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncIdle}), func(st *contract.DaemonStatus) {
			st.Warnings = []contract.Warning{warn(contract.WarnUnsafePath, map[string]any{"path": "a/README.md", "rule": "name_collision"}),
				warn(contract.WarnUnsafePath, map[string]any{"path": "a/b:c.txt", "rule": "windows_char"}),
				warn(contract.WarnUnsafePath, map[string]any{"path": "a/src/aux.c", "rule": "windows_reserved"})}
		}), "Connected. Everything else in ~/dev is in sync.\n" +
			"a/README.md is not here, since the disk takes its name for that of another file. Rename one of the two.\n" +
			"a/b:c.txt is not here, since Windows cannot hold this name. Rename it on a machine that has it.\n" +
			"a/src/aux.c is not here, since Windows cannot hold this name. Rename it on a machine that has it.\n"},
		"a project's file with a password has gone up": {with(folder(idle), func(st *contract.DaemonStatus) {
			st.Warnings = []contract.Warning{warn(contract.WarnProjectFileSecret, map[string]any{"path": "a/.mcp.json", "keyPath": "/mcpServers/gh/env/GITHUB_TOKEN"}),
				warn(contract.WarnProjectFileSecret, map[string]any{"path": "b/.git/config", "keyPath": "remote.origin.url"})}
		}), "Connected. ~/dev is in sync.\na/.mcp.json goes to all your machines with a key in it: GITHUB_TOKEN. Write ${GITHUB_TOKEN} there instead, so that only the name goes. " +
			"Then make a new key, since older versions keep this one. The same is true of 1 more file.\n"},
		"the disk here is full": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncError, PendingDownloads: 5, LastSyncAt: at(13, 57), LastError: fail(contract.CodeInsufficientStorage)}),
			func(st *contract.DaemonStatus) {
				st.Warnings = []contract.Warning{warn(contract.WarnUnsafePath, map[string]any{"path": "a", "rule": "disk_full", "count": 5})}
			}), "Connected. Last in sync: 13:57.\nThe disk is full: 5 files wait for room, such as a. Make room, then the rest comes.\n"},
		"a folder here cannot be read": {folder(contract.DaemonSpaceStatus{State: contract.SyncError,
			LastError: &contract.ErrorBody{Code: contract.CodeInternal, Message: "input/output error", Details: map[string]any{"path": "shop/db"}}}),
			"Connected.\n~/dev: syncing stopped: shop/db cannot be read. It tries again.\n"},
		"a refused file, and a hub that does not answer now": {folder(contract.DaemonSpaceStatus{State: contract.SyncError, PendingUploads: 1, LastError: fail(contract.CodeUnavailable),
			SyncDetails: contract.SyncDetails{ProblemCount: n(1), Problems: []contract.SyncProblem{{Path: "a", Code: contract.CodeTooLarge}}}}),
			"Connected.\n~/dev: syncing stopped: your hub does not answer. It tries again.\na is only here: too big to sync.\n"},
		"a delete is held": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncGuardPending}), func(st *contract.DaemonStatus) {
			st.Guards = []contract.LocalGuard{{SpaceID: "spc_1", Reason: string(contract.GuardServerThreshold), DeleteCount: 120, ConfirmationID: &guard}}
		}), "Connected.\n~/dev: 120 deletions wait for your answer.\n" +
			"  `lunafold sync confirm cnf_123` deletes them on all your machines, `lunafold sync reject cnf_123` brings them back here\n"},
		"two folders, one paused": {with(folder(idle), func(st *contract.DaemonStatus) {
			other := paused
			other.SpaceID, other.Path = "spc_2", "/work/old"
			st.Spaces = append(st.Spaces, other)
		}), "Connected. ~/dev is in sync.\n/work/old: sync is paused until 14:02. 7 files wait. `lunafold sync resume` ends the pause now.\n"},
		"the agent's files": {with(folder(idle), func(st *contract.DaemonStatus) {
			st.AgentFiles = []contract.NamespaceSyncStatus{{Namespace: "agt_claude", State: contract.SyncError, LastError: fail(contract.CodeUnavailable)},
				{Namespace: "agt_codex", State: contract.SyncSyncing, PendingDownloads: 3}, {Namespace: "agt_opencode", State: contract.SyncIdle}}
		}), "Connected. ~/dev is in sync.\nClaude's files: your hub does not answer. It tries again.\nCodex's files: 3 are coming.\n"},
		"edited sessions of an agent": {with(folder(idle), func(st *contract.DaemonStatus) {
			st.Staying = []contract.DaemonStaying{{Agent: "codex", Sessions: n(2)}}
		}), "Connected. ~/dev is in sync.\n2 Codex sessions stay on this computer. They were edited or forked.\n"},
		"one edited session, and nobody connected": {with(folder(idle), func(st *contract.DaemonStatus) {
			st.Router.Connected, st.Staying = false, []contract.DaemonStaying{{Agent: "codex", Sessions: n(1)}}
		}), "Not connected.\n1 Codex session stays on this computer. It was edited or forked.\n"},
		"an agent that is too old": {with(folder(idle), func(st *contract.DaemonStatus) {
			st.Staying = []contract.DaemonStaying{{Agent: "codex", TooOld: true}}
		}), "Connected. ~/dev is in sync.\nCodex on this computer is too old, so its sessions stay here. Update Codex.\n"},
		"offline": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncError, PendingUploads: 7, LastError: fail(contract.CodeUnavailable)}),
			func(st *contract.DaemonStatus) { st.Router.Connected = false }), "Not connected. 7 files wait to go up.\n"},
		"offline since yesterday": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, LastSyncAt: at(-6, 20)}),
			func(st *contract.DaemonStatus) { st.Router.Connected = false }), "Not connected. Last in sync: yesterday, 18:20.\n"},
		"the hub's free day is used up": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncError, PendingUploads: 7, LastError: day}),
			func(st *contract.DaemonStatus) { st.Router = contract.DaemonRouterStatus{LastError: day} }),
			"Your hub rests: Cloudflare's limit for today is reached. It goes on tomorrow, 00:00. 7 files wait to go up.\n"},
		"his own spending limit": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, LastSyncAt: at(13, 57)}),
			func(st *contract.DaemonStatus) { st.Router = contract.DaemonRouterStatus{LastError: capped} }),
			"Your hub rests: the spending limit that you set at Cloudflare is reached. Last in sync: 13:57.\n"},
		"the hub's own day is over, and it still answers": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncError, LastError: day}), func(st *contract.DaemonStatus) {
			st.AgentFiles = []contract.NamespaceSyncStatus{{Namespace: "agt_claude", State: contract.SyncError, LastError: day},
				{Namespace: "agt_codex", State: contract.SyncIdle, Waiting: &contract.SyncWaiting{Files: 2, For: contract.WaitForDay, Until: at(24, 0)}}}
		}), "Connected.\n~/dev: syncing stopped: today's free limit is used up. It goes on tomorrow, 00:00.\n" +
			"Claude's files: today's free limit is used up. It goes on tomorrow, 00:00.\nCodex's files: today's free limit is used up. It goes on tomorrow, 00:00.\n"},
		"first copies wait for the day": {folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, Waiting: &contract.SyncWaiting{Files: 9, Bytes: 5, For: contract.WaitForDay, Until: at(24, 0)}}),
			"Connected.\nThe rest goes up tomorrow, 00:00, when Cloudflare's free day starts again.\n"},
		"removed": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncError, LastError: fail(contract.CodeUnauthorized)}), func(st *contract.DaemonStatus) {
			st.Router = contract.DaemonRouterStatus{Stopped: true, LastError: fail(contract.CodeUnauthorized)}
		}), statustext.TakenOff + "\n"},
		"removed, and the signed list says when": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncIdle}), func(st *contract.DaemonStatus) {
			st.Router = contract.DaemonRouterStatus{Stopped: true, LastError: fail(contract.CodeUnauthorized)}
			st.Unsigned = []string{"This computer was removed on Dec 25. Your files stay here. To add it again: " + contract.SetupCommand("")}
		}), "This computer was removed on Dec 25. Your files stay here. To add it again: " + contract.SetupCommand("") + "\n"},
		"a file with two versions": {folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, Copies: &contract.ConflictCopies{Count: 1, Files: []contract.FlushConflict{
			{Path: "paper/notes.txt", Copy: "paper/notes (conflict from Desk 2026-12-31 074450).txt"}}}}),
			"Connected. ~/dev is in sync.\npaper/notes.txt has two versions. The second one is beside it: notes (conflict from Desk 2026-12-31 074450).txt. " +
				"Compare them, keep one, and delete or rename the other.\n"},
		"values that have not gone up": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, Values: 1}), func(st *contract.DaemonStatus) {
			st.Unsigned = []string{"The values of demo/.env wait to go up."}
		}), "Connected. Everything else in ~/dev is in sync.\nThe values of demo/.env wait to go up.\n"},
		"many changes of a server, on the server": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncGuardPending}), func(st *contract.DaemonStatus) {
			st.Guards = []contract.LocalGuard{{SpaceID: "spc_1", Reason: string(contract.GuardMassChange), ChangeCount: n(60), ConfirmationID: &guard}}
		}), "Connected.\n~/dev: 60 changed files wait for a yes on one of your computers. To answer, type there: lunafold status\n"},
		"another one took its place": {contract.DaemonStatus{Router: contract.DaemonRouterStatus{Stopped: true, LastError: fail(contract.ErrorCode(contract.WarnDuplicateInstance))},
			Spaces: folder(idle).Spaces}, "Nothing syncs here: when this computer last looked, another one with its key was connected. Your files stay. To give this " +
			"computer a place of its own: `" + contract.SetupCommand("") + "`.\n"},
		"the hub is gone": {contract.DaemonStatus{Router: contract.DaemonRouterStatus{LastError: &contract.ErrorBody{Code: contract.CodeUnavailable, Details: map[string]any{"gone": true}}},
			Spaces: folder(contract.DaemonSpaceStatus{State: contract.SyncIdle, LastSyncAt: at(13, 57)}).Spaces}, "Your hub does not answer at its address any more. If you deleted it at Cloudflare: `" + contract.SetupCommand("uninstall") + "`, then `" +
			contract.SetupCommand("") + "`. Your files stay. Last in sync: 13:57.\n"},
		"the hub is gone, and a file waits": {contract.DaemonStatus{Router: contract.DaemonRouterStatus{LastError: &contract.ErrorBody{Code: contract.CodeUnavailable, Details: map[string]any{"gone": true}}},
			Spaces: folder(contract.DaemonSpaceStatus{State: contract.SyncError, LastError: fail(contract.CodeNotFound), PendingUploads: 1, ProblemCount: n(1), Problems: []contract.SyncProblem{{Path: "a", Code: contract.CodeNotFound}}}).Spaces},
			"Your hub does not answer at its address any more. If you deleted it at Cloudflare: `" + contract.SetupCommand("uninstall") + "`, then `" + contract.SetupCommand("") + "`. Your files stay. 1 file waits to go up.\na is only here: your hub is gone.\n"},
		"this computer is on no list, and a file waits": {with(folder(contract.DaemonSpaceStatus{State: contract.SyncError, LastError: fail(contract.CodeUnavailable), PendingUploads: 1, ProblemCount: n(1),
			Problems: []contract.SyncProblem{{Path: "a", Code: contract.CodeUnavailable}}}), func(st *contract.DaemonStatus) {
			st.Unsigned = []string{statustext.NoList + ", so nothing syncs here."}
		}), "Connected.\na is only here: this computer is on no list of machines.\nThis computer is on no list yet, so nothing syncs here.\n"},
		"a folder that Lunafold may not read": {folder(contract.DaemonSpaceStatus{State: contract.SyncPausedRootMissing, LastError: &contract.ErrorBody{Code: contract.CodeForbidden,
			Details: map[string]any{"noRight": contract.NoRightUser}}}),
			"Connected.\nLunafold may not read the folder ~/dev. Give your user the right to read and change it, and it goes on by itself.\n"},
		"too old for the hub": {contract.DaemonStatus{Router: contract.DaemonRouterStatus{Stopped: true, LastError: fail(contract.CodeUnsupportedVersion)},
			Spaces: folder(idle).Spaces}, "Not connected any more: this Lunafold does not fit your hub. Nothing syncs until you update it: `" + contract.SetupCommand("") + "`.\n"},
		"a command that none of the owner's computers signed": {with(folder(idle), func(st *contract.DaemonStatus) {
			st.Unsigned = []string{"A command came that none of your computers signed. It did not run. (14:02, 3 times)"}
		}), "Connected. ~/dev is in sync.\nA command came that none of your computers signed. It did not run. (14:02, 3 times)\n"},
		"what waits for the person": {with(folder(idle), func(st *contract.DaemonStatus) {
			st.Yes = []contract.WaitingYes{{Kind: contract.WaitsDeletes, ID: "spc_1", Text: "You deleted 400 files in photos. Your other machines still have them."}, {Kind: contract.WaitsJoin, Text: "My PC wants to join."}}
			st.Warnings = []contract.Warning{warn(contract.WarnChangeNotUsed, map[string]any{"reason": "deletes"})}
		}), "Connected. Everything else in ~/dev is in sync.\nYou deleted 400 files in photos. Your other machines still have them. To answer, type: lunafold yes\nMy PC wants to join. To answer, type: lunafold yes\n"},
		"no folder": {contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: true}}, "Connected.\nNo folder is linked yet.\n"},
	} {
		var out bytes.Buffer
		(&Env{Stdout: &out, Home: "/Users/sam", Now: func() time.Time { return now }}).printStatus(tc.st, nil)
		if out.String() != tc.want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, &out, tc.want)
		}
	}
	// A line of a server behind this one says that its changes wait for the person.
	var out bytes.Buffer
	(&Env{Stdout: &out, Home: "/Users/sam", Now: func() time.Time { return now }}).printStatus(folder(idle), map[string]bool{"spc_1": true})
	if want := "Connected. Everything else in ~/dev is in sync.\n"; out.String() != want {
		t.Errorf("changes of a server wait:\n%s\nwant:\n%s", &out, want)
	}
}

// D-190, D-426: the daemon leaves a folder on a network drive out of its spaces, and the terminal names it beside one that syncs.
func TestStatusNamesAFolderThatDoesNotSync(t *testing.T) {
	r := newRig(t, true)
	id, at := contract.NewID("spc_", time.Now()), filepath.Join(r.home, "nas", "old")
	file := config.PathsIn(filepath.Join(r.home, ".lunafold")).ConfigFile
	if err := config.Update(file, func(c *contract.LaptopConfig) error {
		c.Spaces = append(c.Spaces, contract.LocalSpace{SpaceID: id, Name: "old", Path: at})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	e := &Env{Stdout: &out, Home: r.home}
	e.printStatus(contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: true},
		Spaces:   []contract.DaemonSpaceStatus{{SpaceID: cfg.Spaces[0].SpaceID, Path: cfg.Spaces[0].Path, State: contract.SyncIdle}},
		Warnings: []contract.Warning{{Code: contract.WarnUnsafePath, Details: map[string]any{"spaceId": id, "rule": "refused_folder"}}}}, nil)
	want := "Connected. " + e.words().Folder(cfg.Spaces[0].Path) + " is in sync.\nThe folder ~/nas/old does not sync here. `lunafold doctor` says why.\n"
	if got := filepath.ToSlash(out.String()); got != filepath.ToSlash(want) {
		t.Errorf("%s\nwant:\n%s", got, want)
	}
}

// realDaemon is a daemon with the real file sync over a storage in memory.
func realDaemon(t *testing.T) (*rig, *control.Client) {
	t.Helper()
	r := realRig(t)
	r.startDaemon(t)
	return r, control.NewClient(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
}

func realRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, true)
	st := fakes.NewStorage("dev_01test", "Mac", nil)
	r.realSync = func(d contract.SyncDeps) (contract.Syncer, error) {
		d.Storage = st
		return lfsync.New(d)
	}
	return r
}

// onScreen is how long a change may take to reach a screen here: the daemon tells of changes at most every
// deviceStatusMinIntervalMs, and the rest is for a slow computer. synced is for what the file sync itself has to notice or send.
const onScreen, synced = (contract.DeviceStatusMinIntervalMs + 5000) * time.Millisecond, 30 * time.Second

func within(t *testing.T, limit time.Duration, what string, says func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); !says(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: not within %v", what, limit)
		}
	}
}

// config.md §3: `status --watch` and the menu bar follow the file sync itself, and a pause ends by itself.
func TestStatusStreamFollowsSyncChanges(t *testing.T) {
	r, c := realDaemon(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e, _, _ := r.env("", "status", "--watch")
	out := &lockedOut{}
	e.Stdout = out
	ended := make(chan struct{})
	go func() { defer close(ended); Run(ctx, e) }()
	menus := make(chan tray.Menu, 1000)
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		tray.Follow(ctx, c, func(m tray.Menu) { menus <- m }, time.Second)
	}()
	defer func() { cancel(); <-ended; <-followed }()
	var menu tray.Menu
	defer func() {
		if t.Failed() {
			t.Logf("the last menu: %+v", menu)
		}
	}()
	menuSays := func(says func(tray.Menu) bool) func() bool {
		return func() bool {
			for {
				select {
				case menu = <-menus:
				default:
					return says(menu)
				}
			}
		}
	}
	last := func(want string) func() bool {
		return func() bool {
			s := strings.Split(strings.TrimSpace(out.String()), "\n\n")
			return strings.Contains(s[len(s)-1], want)
		}
	}
	within(t, synced, "the folder is in sync", last(filepath.FromSlash("~/work")+" is in sync."))
	within(t, onScreen, "a menu without news", menuSays(func(m tray.Menu) bool { return m.CanAct && !m.Paused && m.Title == "Lunafold" }))

	if err := tray.Act(ctx, c, "pause"); err != nil {
		t.Fatal(err)
	}
	within(t, onScreen, "the pause", last("Sync is paused until "))
	within(t, onScreen, "the menu of the pause", menuSays(func(m tray.Menu) bool {
		return m.Paused && m.Title == "Lunafold (paused)" && m.PauseItem() == "Resume syncing" && len(m.Notes) == 2 && strings.HasPrefix(m.Notes[0], "This computer is on no list yet") && strings.HasPrefix(m.Notes[1], "Paused until ")
	}))
	if err := os.WriteFile(filepath.Join(r.home, "work", "notes.md"), []byte("made during the pause"), 0o600); err != nil {
		t.Fatal(err)
	}
	within(t, synced, "the file that waits", last(" 1 file waits."))

	// A pause for a moment ends by itself, and the file goes up.
	if err := c.Pause(ctx, nil, 1500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	within(t, synced, "the end of the pause", last(filepath.FromSlash("~/work")+" is in sync."))
	within(t, onScreen, "the menu after it", menuSays(func(m tray.Menu) bool {
		return !m.Paused && m.PauseItem() == "Pause syncing for 2 hours" && len(m.Notes) == 1 && strings.HasPrefix(m.Notes[0], "This computer is on no list yet")
	}))
	if text := out.String(); strings.Contains(text, "\n\n\n") {
		t.Errorf("an empty report:\n%s", text)
	}
}

// Only a person at a terminal has seen what the status says, not an agent that ran it (trust.md §11.4).
func TestStatusSaysThatAPersonSawIt(t *testing.T) {
	r := newRig(t, true)
	r.startDaemon(t)
	for _, c := range []struct {
		in, out bool
		args    []string
		saw     int
	}{{false, false, []string{"status"}, 0}, {true, false, []string{"status"}, 0}, {false, true, []string{"status"}, 0}, {true, true, []string{"status", "--json"}, 0},
		{true, true, []string{"status"}, 1}} {
		e, _, errOut := r.env("", c.args...)
		e.Interactive, e.Live = c.in, c.out
		if code := Run(t.Context(), e); code != 0 {
			t.Fatalf("%v: %d %s", c, code, errOut)
		}
		if got := r.syncer.Saw(); got != c.saw {
			t.Errorf("%v: seen %d times, want %d", c, got, c.saw)
		}
	}
	shortLook(t, time.Nanosecond) // the hub took longer to answer: what came meanwhile is on no screen
	e, _, errOut := r.env("", "status")
	e.Interactive, e.Live = true, true
	if code := Run(t.Context(), e); code != 0 || r.syncer.Saw() != 1 {
		t.Errorf("an old status: %d, seen %d times, want 1. %s", code, r.syncer.Saw(), errOut)
	}
}

func shortLook(t *testing.T, d time.Duration) {
	was := lookTime
	lookTime = d
	t.Cleanup(func() { lookTime = was })
}

// What --watch prints was read once it stood there for a while, also when nothing comes after it.
func TestStatusWatchSaysThatAPersonSawIt(t *testing.T) {
	for _, c := range []struct {
		look time.Duration
		saw  bool
	}{{time.Hour, false}, {100 * time.Millisecond, true}} {
		t.Run(c.look.String(), func(t *testing.T) {
			shortLook(t, c.look)
			r := newRig(t, true)
			r.startDaemon(t)
			e, _, _ := r.env("", "status", "--watch")
			out := &lockedOut{}
			e.Stdout, e.Interactive, e.Live = out, true, true
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan struct{})
			go func() { defer close(ended); Run(ctx, e) }()
			defer func() { cancel(); <-ended }()
			within(t, onScreen, "the text", func() bool { return strings.Contains(out.String(), "Connected.") })
			if c.saw {
				within(t, onScreen, "what he saw", func() bool { return r.syncer.Saw() > 0 })
			} else if time.Sleep(300 * time.Millisecond); r.syncer.Saw() != 0 {
				t.Error("seen at once")
			}
		})
	}
}
