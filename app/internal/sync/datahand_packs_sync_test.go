//go:build darwin || linux

package sync_test

import (
	"fmt"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A server writes its results into a folder that a computer made, and in the same moment the owner gives one file of that folder to git
// there. The server's version still has that file, which no device can get by then. The results come home all the same, and what
// the server writes after them.
func TestHandAFileOfABusyFolderGoesToGit(t *testing.T) {
	for name, more := range map[string]func(d *hand){
		"the server writes on":      func(d *hand) { d.write("p/data/0003.txt", "and one more") },
		"the server wrote its last": func(*hand) {},
	} {
		t.Run(name, func(t *testing.T) {
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write("p/.gitignore", "data/*\n")
			for i := range contract.DataPackMinFiles + 2 {
				lap.write(fmt.Sprintf("p/data/%04d.txt", i), fmt.Sprint("text ", i))
			}
			w.settle()
			w.same()
			w.isData("p/data")

			gpu.write("p/data/0002.txt", "a result")
			lap.write("p/.gitignore", "data/*\n!data/0001.txt\n")
			lap.git("p", "add", "data/0001.txt")
			lap.scan() // before lap says a version without the file, the server says one
			gpu.scan()
			gpu.look()
			more(gpu)
			w.settle()
			w.same()
			w.isOrdinary("p/data/0001.txt")
			for _, d := range w.devs {
				d.has("p/data/0002.txt", "a result")
				d.noCopies()
			}
			if name == "the server writes on" {
				lap.has("p/data/0003.txt", "and one more")
			}

			gpu.write("p/data/0002.txt", "the next result")
			w.settle()
			w.same()
			lap.has("p/data/0002.txt", "the next result")
			w.device("mac", contract.DeviceLaptop)
			w.settle()
			w.same()
		})
	}
}
