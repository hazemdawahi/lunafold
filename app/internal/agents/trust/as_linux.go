package trust

import (
	"runtime"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// As makes a list as the agent's user. A server's runner is root, for which no folder is closed: it would find a .git or a rule
// where the agent finds none, and leave out what the agent then reads. The calls act on this thread alone.
func As(uid, gid int, look func() (contract.FolderTrust, error)) (ft contract.FolderTrust, err error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // for good: the thread ends with this goroutine
		_, _, no := unix.RawSyscall(unix.SYS_SETGROUPS, 0, 0, 0)
		_, _ = unix.SetfsgidRetGid(gid)
		_, _ = unix.SetfsuidRetUid(uid)
		g, _ := unix.SetfsgidRetGid(-1) // the two before do not say whether they worked
		u, _ := unix.SetfsuidRetUid(-1)
		if no != 0 || u != uid || g != gid {
			err = contract.NewError(contract.CodeCreateFailed, "folder trust: this process cannot look as the agent's user")
			return
		}
		ft, err = look()
	}()
	<-done
	return ft, err
}
