package sync

import (
	"fmt"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A folder goes on the Mac while the other device has a file of its own in it, that the hub has too. So the folder stays there for that file,
// and its rule file is gone: what git ignored there stays where it is (D-1734).
func TestIgnoredFilesStayInAFolderThatIsKept(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		for _, goes := range []string{"deleted", "renamed"} {
			for _, own := range []string{"p/new.py", "p/main.py", "p/sub/new.py"} {
				for _, off := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s, with %s, started again: %v", goes, own, off), func(t *testing.T) {
						clk := &laterClock{Clock: contract.SystemClock}
						c, mac, pc := leftHome(t, kind, withClock(clk))
						pc.write(own, "made on the PC")
						everywhere(pc)
						mac.goes(goes)
						everywhere(pc)
						if off {
							pc.restart()
						}
						clk.by.Store(int64(time.Hour))
						everywhere(pc, mac, pc)
						c.noneLeft(pc)
						pc.mustRead(own, "made on the PC")
						mac.mustRead(own, "made on the PC")
						pc.wantHome("p", contract.HomeFiles{Why: contract.HomeLeft, Count: 3, Files: []string{"p/keys/", "p/model.pt", "p/sub/x.log"}})
						pc.write("p/later.pt", "a new file, and no rule names it any more")
						pc.write(own, "edited on the PC")
						everywhere(pc, mac)
						mac.mustRead("p/later.pt", "a new file, and no rule names it any more")
						mac.mustRead(own, "edited on the PC")
						c.noneLeft(pc)
					})
				}
			}
		}
	})
}

// The same with each way in which the rules of a folder can go while something in it stays.
func TestRulesThatGoWithOtherFiles(t *testing.T) {
	type side map[string]string
	gone := "\x00"
	for name, x := range map[string]struct{ first, then side }{
		"a folder below":                  {side{"p/a/.gitignore": "*.pt\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/a/.gitignore": gone, "p/a/x.txt": gone}},
		"the folder above":                {side{"p/.gitignore": "*.pt\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/.gitignore": gone, "p/a/x.txt": gone}},
		"both":                            {side{"p/.gitignore": "*.pt\n", "p/a/.gitignore": "*.log\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/.gitignore": gone, "p/a/.gitignore": gone, "p/a/x.txt": gone}},
		".lunafoldignore":                 {side{"p/a/.lunafoldignore": "*.pt\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/a/.lunafoldignore": gone, "p/a/x.txt": gone}},
		"a text that is empty":            {side{"p/a/.gitignore": "*.pt\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/a/.gitignore": "", "p/a/x.txt": gone}},
		"the workspace itself":            {side{".gitignore": "*.pt\n", "x.txt": "x", "p/a/stays.txt": "s"}, side{".gitignore": gone, "x.txt": gone}},
		"another branch":                  {side{"p/.git/HEAD": "ref: refs/heads/main\n", "p/.gitignore": "*.pt\n", "p/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/.git/HEAD": "ref: refs/heads/old\n", "p/.gitignore": gone, "p/x.txt": gone, "p/a/stays.txt": "as it was there"}},
		"another branch, no file is gone": {side{"p/.git/HEAD": "ref: refs/heads/main\n", "p/.gitignore": "*.pt\n", "p/a/stays.txt": "s"}, side{"p/.git/HEAD": "ref: refs/heads/old\n", "p/.gitignore": gone, "p/a/stays.txt": "as it was there"}},
		".git/info/exclude":               {side{"p/.git/HEAD": "ref: refs/heads/main\n", "p/.git/info/exclude": "*.pt\n", "p/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/.git/HEAD": gone, "p/.git/info/exclude": gone, "p/x.txt": gone}},
	} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for _, off := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, it was off: %v", name, kind, off), func(t *testing.T) {
					clk := &laterClock{Clock: contract.SystemClock}
					c := newCluster(t)
					mac := c.device("Mac", contract.DeviceLaptop)
					pc := c.device("PC", kind, withClock(clk))
					for p, text := range x.first {
						mac.write(p, text)
					}
					mac.flush()
					pc.apply()
					pc.write("p/a/own.pt", "only on the PC")
					everywhere(pc)
					c.noEntry("p/a/own.pt")
					if off {
						pc.stop()
					}
					for p, text := range x.then {
						if text == gone {
							mac.remove(p)
						} else {
							mac.write(p, text)
						}
					}
					mac.flush()
					if off {
						pc.start()
					}
					everywhere(pc)
					clk.by.Store(int64(time.Hour))
					pc.write("p/a/stays.txt", "edited on the PC")
					everywhere(pc, mac, pc)
					pc.mustRead("p/a/own.pt", "only on the PC")
					c.noEntry("p/a/own.pt")
					mac.mustRead("p/a/stays.txt", "edited on the PC")
				})
			}
		}
	}
}
