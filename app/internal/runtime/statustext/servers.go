package statustext

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// sshAddress is an address that a command line of the owner can have (contracts/ts SERVER_ADDRESS).
var sshAddress = regexp.MustCompile(`^[A-Za-z0-9._@:%\[\]][A-Za-z0-9._@:%\[\]-]{0,254}$`)

// WaitsForYes is a server that holds nothing of the folder before the owner's yes (whole-folder.md §2), and the command that asks for it.
func WaitsForYes(name, address string) string {
	if !sshAddress.MatchString(address) {
		address = "user@server"
	}
	if strings.ContainsAny(address, "[]") { // zsh reads them as a pattern
		address = "'" + address + "'"
	}
	return fmt.Sprintf("%s waits for your yes. To give it: npx lunafold add %s", Safe(name), address)
}

// NoRoom is a server whose disk has too little room for the folder (whole-folder.md §3).
func NoRoom(name string, r contract.NoRoom) string {
	return fmt.Sprintf("%s has too little room: your projects are %s, and it has %s free, of which Lunafold fills at most %d %%.",
		Safe(name), Size(r.SpaceBytes), Size(r.FreeBytes), contract.MachineSpaceMaxPercent)
}

// Server is why a server does not have the whole folder: one of the two, or "".
func Server(name string, waits *contract.WaitsForYes, noRoom *contract.NoRoom) string {
	switch {
	case waits != nil:
		return WaitsForYes(name, waits.Address)
	case noRoom != nil:
		return NoRoom(name, *noRoom)
	}
	return ""
}
