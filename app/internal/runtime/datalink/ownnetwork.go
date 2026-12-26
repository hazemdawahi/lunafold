package datalink

import (
	"context"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// OwnNetworkTry tries each new way in this computer's own network once, from the program that will use it. macOS asks the owner
// one time whether a program in the background may reach his network, and lets what a terminal starts through without a word. So
// setup's own first try does not bring the question; this one does, while he still sits there.
type OwnNetworkTry struct {
	Dir      string // ~/.lunafold/secrets/data
	LaptopID string

	tried sync.Map
	try   func(context.Context, Options) bool // nil: Works
}

// See gets the machines that this computer has a key for, as often as somebody looks. It does not wait for the tries.
func (o *OwnNetworkTry) See(reach []contract.DataReach) {
	try := o.try
	if try == nil {
		try = Works
	}
	for _, r := range reach {
		if !r.OwnNetwork {
			continue
		}
		if _, before := o.tried.LoadOrStore(r.DeviceID, true); !before {
			go try(context.Background(), Options{Dir: o.Dir, LaptopID: o.LaptopID, MachineID: r.DeviceID})
		}
	}
}
