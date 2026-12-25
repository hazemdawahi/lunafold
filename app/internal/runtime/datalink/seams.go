// Package datalink opens the straight way between this laptop and a machine (contracts/data-moves.md §10): Lunafold's key on
// the server's host, put there while its owner adds the server and taken away with it. Beside it are two facts of this
// computer that decide when bytes move: whether the network costs money, and staying awake while a server waits.
//
// Not switched on: nothing calls it yet.
package datalink

import "context"

// Host is a server's own system while its owner adds or removes it, over the owner's own SSH session. The files that it
// changes are the owner's, so everything on it goes through scripts that change one line.
type Host interface {
	// Run runs a POSIX shell script on the host with stdin as its input, and returns what it printed. The script is fixed
	// text: what differs goes in through stdin or args ($1 and on), never into the script.
	Run(ctx context.Context, script string, args []string, stdin []byte) (stdout []byte, err error)
	// Address is where this laptop's ssh goes for this host, as ssh -G says it.
	Address(ctx context.Context) (Address, error)
}

// Address is where ssh finds a host.
type Address struct {
	Host string
	Port int
	User string
	// Straight is false when the way there goes through another host or a program (ProxyJump, ProxyCommand).
	Straight bool
}
