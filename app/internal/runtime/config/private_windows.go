package config

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// PrivateDir creates dir, or tightens an existing one, so that only this user and the system may open
// it: it gets an access list of its own, which what it holds inherits (config.md §1, D-427).
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := restrict(dir); err != nil {
		return fmt.Errorf("access list of %s: %w", dir, err)
	}
	return nil
}

func restrict(dir string) error {
	want, err := ownerOnly()
	if err != nil {
		return err
	}
	have, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	// Setting the list visits every file below dir, so only a list that differs is set. Windows adds
	// the AI by itself: what is below has the list too.
	if have != nil && strings.Replace(have.String(), "D:PAI", "D:P", 1) == want.String() {
		return nil
	}
	dacl, _, err := want.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// ownerOnly is an access list that takes nothing from the folder above (P) and gives everything (FA)
// to the system and this user, here and in all files and folders below (OICI).
func ownerOnly() (*windows.SECURITY_DESCRIPTOR, error) {
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + me.User.Sid.String() + ")")
}
