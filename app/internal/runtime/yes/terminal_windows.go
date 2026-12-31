package yes

import (
	"os"

	"golang.org/x/sys/windows"
)

// openTTY opens the console that this process belongs to.
func openTTY() (*Terminal, error) {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		in.Close()
		return nil, err
	}
	h := windows.Handle(in.Fd())
	return NewTerminal(in, out, func() (func(), error) {
		var old uint32
		if err := windows.GetConsoleMode(h, &old); err != nil {
			return nil, err
		}
		new := old&^windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT
		if err := windows.SetConsoleMode(h, new); err != nil {
			return nil, err
		}
		return func() { _ = windows.SetConsoleMode(h, old) }, nil
	}, func() {}), nil // a read may still wait in it: the end of the process closes it
}
