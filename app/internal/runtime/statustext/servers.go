package statustext

import (
	"fmt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// AddServer is the command that adds a server, and that updates Lunafold on one. The address that the hub has of a server never stands
// in it: a hub that somebody took over would name a server of its own there, and the yes of the person would be for that one.
const AddServer = "npx lunafold add user@server"

// WaitsForYes is a server that holds nothing of the folder before the owner's yes (whole-folder.md §2), and the command that asks for it.
func WaitsForYes(name string) string {
	return fmt.Sprintf("%s waits for your yes. To give it, with its address: %s", Safe(name), AddServer)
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
		return WaitsForYes(name)
	case noRoom != nil:
		return NoRoom(name, *noRoom)
	}
	return ""
}
