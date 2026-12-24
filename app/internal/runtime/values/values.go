// Package values takes a project's environment files from a computer to the machines that the owner allows
// (contracts/values.md): a computer seals them for a machine's own key, and only that machine opens them. No value and no
// text of a file ever stands in an error or a log line.
package values

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// OwnerCheck checks the owner's signature on a yes with a passkey that this device keeps itself (values.md §5.5). It is
// nil in this version: a machine keeps them (package owner) and checks only the yes to modes with them.
type OwnerCheck func(contract.ValuesYes) error
