package statustext

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// TakenOff is for a computer whose key the hub refuses, the same at every place: somebody took it off the list.
var TakenOff = "This computer was taken off your list of machines. Nothing syncs here, and your files stay. To add it again: " + contract.SetupCommand("")
