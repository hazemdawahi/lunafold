package agentstate_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// A restart of the computer can give its disk another number. The config dir is the same one all the same (state.md §9), so a
// skill that was deleted right before is deleted everywhere, also when the update to this version came with that restart. On
// another volume it was not deleted, nor was one that the disk forgot: nothing was done in its folder since it was recorded.
func TestASkillDeletedBeforeARestart(t *testing.T) {
	t.Parallel()
	skill := func(st map[string]any) map[string]any {
		return st["files"].(map[string]any)["config/skills/web/SKILL.md"].(map[string]any)
	}
	for name, c := range map[string]struct {
		edit func(st map[string]any)
		left string // of the deleted skill
	}{
		"the record of this version":  {func(map[string]any) {}, ""},
		"a record from before D-710":  {func(st map[string]any) { delete(st, "configVolume") }, ""},
		"a folder on another volume":  {func(st map[string]any) { st["configVolume"] = "another" }, "# web\n"},
		"a folder with another birth": {func(st map[string]any) { st["configDir"] = st["configDir"].(string) + "1" }, "# web\n"},
		"a record from before D-712":  {func(st map[string]any) { delete(skill(st), "lc") }, ""},
		"a disk that lost the skill":  {func(st map[string]any) { skill(st)["lc"] = time.Now().Add(time.Hour).UnixNano() }, "# web\n"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n", "skills/web/SKILL.md": "# web\n"})
			w.round(t, mac.device)
			mac.remove(t, "skills/web")
			mac.editState(t, func(st map[string]any) {
				number, folder := configDirWords(t, mac.cfg)
				if st["configDir"] != number+folder {
					t.Errorf("the state has %q, and a version from before D-710 finds %q", st["configDir"], number+folder)
				}
				st["configDir"] = "1:2" + folder
				c.edit(st)
			})
			w.settle(t, mac.device)
			w.checkStored(t, map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n", "skills/web/SKILL.md": c.left})
			w.quiet(t, mac.device)

			raw, err := os.ReadFile(filepath.Join(mac.state, "agentstate", "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			var st struct{ ConfigDir, ConfigVolume string }
			number, folder := configDirWords(t, mac.cfg)
			if err := json.Unmarshal(raw, &st); err != nil || st.ConfigDir != number+folder || st.ConfigVolume == "another" {
				t.Errorf("the state names %+v now (%v), want the number of today: %s%s", st, err, number, folder)
			}
		})
	}
}

// later returns when the clock of the disk has moved on since the last pass. That clock goes in steps, of up to 10 ms on Linux, and a
// file that is gone while its folder has no later time was lost by the disk (state.md §9). Nobody deletes a file so soon after a pass.
func later(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	d, err := lfsync.OpenConfinedDir(dir, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	at := func() int64 {
		if err := os.Chtimes(dir, time.Now(), time.Now()); err != nil {
			t.Fatal(err)
		}
		info, err := d.Lstat("")
		if err != nil {
			t.Fatal(err)
		}
		return lfsync.Ctime(info)
	}
	for was := at(); at() == was; {
	}
}

// configDirWords is the name that a version from before D-710 gives a config dir: the number of its disk, its inode and its birth.
func configDirWords(t *testing.T, dir string) (number, folder string) {
	t.Helper()
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		t.Fatal(err)
	}
	st, err := lfsync.DataStatAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x:%x", uint32(fs.Fsid.Val[0]), uint32(fs.Fsid.Val[1])), strings.Join([]string{"", fmt.Sprint(st.Ino), fmt.Sprint(st.BirthNs)}, ":")
}
