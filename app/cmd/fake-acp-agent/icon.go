package main

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/tray"
)

// runIcon is `fake-acp-agent icon`: with the status of a daemon on its input it prints the line above all others at Lunafold's
// icon, from the icon's own model. The end to end tests have no menu bar to look at.
func runIcon(in io.Reader, out io.Writer) int {
	var st contract.DaemonStatus
	if err := json.NewDecoder(in).Decode(&st); err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	fmt.Fprintln(out, tray.MenuFor(&st, nil).Yes)
	return 0
}
