// The stand-in for npm on a Windows PC of the end to end run: npm never runs there, and every call is written down.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	exe, _ := os.Executable()
	if f, err := os.OpenFile(filepath.Join(filepath.Dir(exe), "npm-calls.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
		f.Close()
	}
	fmt.Fprintln(os.Stderr, "lunafold e2e: npm is disabled")
	os.Exit(1)
}
