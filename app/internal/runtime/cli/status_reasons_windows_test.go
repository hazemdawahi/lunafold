package cli

import (
	"sync"
	"syscall"
	"testing"
)

func makePipe(t *testing.T, _ string) { t.Fatal("no pipe has a place in a folder on Windows") }

var held sync.Map // the handle of each test

// holdFile opens the file as a program does that lets nobody else have it.
func holdFile(t *testing.T, at string) {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(at)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	held.Store(t, h)
	t.Cleanup(func() { letGo(t) })
}

func letGo(t *testing.T) {
	if h, ok := held.LoadAndDelete(t); ok {
		syscall.CloseHandle(h.(syscall.Handle))
	}
}

// writeHeld writes the text into the file of holdFile, which stays open.
func writeHeld(t *testing.T, text string) {
	t.Helper()
	h, ok := held.Load(t)
	if !ok {
		t.Fatal("no file is held")
	}
	if _, err := syscall.Write(h.(syscall.Handle), []byte(text)); err != nil {
		t.Fatal(err)
	}
}
