package values

import (
	"context"
	"os/user"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func managed(ctx context.Context) bool {
	return saysYes(ask(ctx, "dsregcmd", "/status"), "azureadjoined", "enterprisejoined", "domainjoined")
}

// userInfo1 is USER_INFO_1 (lmaccess.h).
type userInfo1 struct {
	name, password *uint16
	passwordAge    uint32
	privilege      uint32
	home, comment  *uint16
	flags          uint32
	script         *uint16
}

func shared(context.Context) bool {
	const (
		normalAccounts = 0x2        // FILTER_NORMAL_ACCOUNT
		admin          = 2          // USER_PRIV_ADMIN
		disabled       = 0x2        // UF_ACCOUNTDISABLE
		all            = 0xffffffff // MAX_PREFERRED_LENGTH
	)
	me, err := user.Current()
	if err != nil {
		return false
	}
	var buf *byte
	var read, total uint32
	if err := windows.NetUserEnum(nil, 1, normalAccounts, &buf, all, &read, &total, nil); err != nil || buf == nil {
		return false
	}
	defer windows.NetApiBufferFree(buf)
	for _, u := range unsafe.Slice((*userInfo1)(unsafe.Pointer(buf)), read) {
		name := windows.UTF16PtrToString(u.name)
		if u.privilege == admin && u.flags&disabled == 0 && !strings.EqualFold(name, me.Username[strings.LastIndexByte(me.Username, '\\')+1:]) {
			return true
		}
	}
	return false
}
