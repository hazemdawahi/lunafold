// makefiles writes the ordinary files of package testfiles for tests that are no Go program (e2e/ordinary).
//
//	go run ./internal/testfiles/makefiles folder <dir> [<seed>]              the whole folder
//	go run ./internal/testfiles/makefiles file <path> <seed> <bytes>         one file, of the kind that its name says
//	go run ./internal/testfiles/makefiles check <path>                       ends with 1 when that file is not whole
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/testfiles"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 {
		return errors.New("makefiles folder <dir> [<seed>] | file <path> <seed> <bytes> | check <path>")
	}
	numbers := []int64{1, 0}
	for i, a := range args[2:] {
		n, err := strconv.ParseInt(a, 10, 64)
		if err != nil || i >= len(numbers) {
			return fmt.Errorf("%q: %v", a, err)
		}
		numbers[i] = n
	}
	kind := testfiles.Kind(strings.TrimPrefix(filepath.Ext(args[1]), "."))
	if args[0] != "folder" && !slices.Contains(testfiles.Kinds, kind) {
		return fmt.Errorf("%s: no kind of file", args[1])
	}
	switch args[0] {
	case "folder":
		return testfiles.Write(args[1], testfiles.Folder(numbers[0]))
	case "file":
		return os.WriteFile(args[1], testfiles.Make(kind, numbers[0], int(numbers[1])), 0o644)
	case "check":
		b, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		return testfiles.Check(kind, b)
	}
	return fmt.Errorf("no command %q", args[0])
}
