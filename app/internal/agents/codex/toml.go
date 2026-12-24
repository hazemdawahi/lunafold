package codex

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"syscall"

	"github.com/BurntSushi/toml"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var (
	errTooLarge   = errors.New("the file is too large")
	errNotRegular = errors.New("not a regular file")
	errEmptyKey   = errors.New("toml: an empty key")
)

// readTOML reads a settings file of Codex, at most trustFileMaxBytes of it. A missing file is an error (os.ErrNotExist), and so
// is one that would hurt this process, since a project's file can be anybody's.
func readTOML(path string) (map[string]any, error) {
	raw, err := trustRegular(path, contract.TrustFileMaxBytes)
	if err != nil {
		return nil, err
	}
	if trustHeavy(raw) {
		return nil, errTooLarge
	}
	return trustParse(raw)
}

// trustParse reads settings. A file with an empty key, which nobody needs, is an error: beside one the parser drops values
// from a list that Codex reads (args = ["x", { "" = 1 }] loses its "x").
func trustParse(raw []byte) (out map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("toml: %v", r)
		}
	}()
	out = map[string]any{}
	read, err := toml.Decode(string(raw), &out)
	if err == nil && slices.ContainsFunc(read.Keys(), func(key toml.Key) bool { return slices.Contains(key, "") }) {
		err = errEmptyKey
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// trustHeavy reports a file that can make the parser take more than trustParseMaxBytes (config.md §9) of memory. It keeps the whole path of
// every key, so 64 KB of a.a.a... take gigabytes, and so do many keys below one long name. An open list takes 3 KB of the
// stack, which has an end that no recover catches. The marks are counted wherever they stand, so the answer can only be too
// careful: a path has no more parts than the file has dots and braces, or than the dots allow of its own line, of its table's
// line and of the lines of the braces around it. Codex itself refuses more than 80 levels.
func trustHeavy(raw []byte) bool {
	count := func(text []byte, mark string) int { return bytes.Count(text, []byte(mark)) }
	long, line := 0, 0 // the longest line, and the most dots in one
	for l := range bytes.Lines(raw) {
		long, line = max(long, len(l)), max(line, count(l, "."))
	}
	dots, braces, lists := count(raw, "."), count(raw, "{"), count(raw, "[")
	parts := min(dots+braces, 2*line+braces*(line+1))
	text := min(len(raw), (braces+2)*long)
	return (dots+braces+lists+count(raw, "="))*(30*parts+text)+3000*lists > contract.TrustParseMaxBytes
}

// trustRegular reads a regular file, links followed; of one with more than most bytes it returns a part and errTooLarge. A
// pipe or a device is never read: that could wait for ever, or never end.
func trustRegular(path string, most int64) ([]byte, error) {
	if st, err := os.Stat(path); err != nil {
		return nil, err
	} else if !st.Mode().IsRegular() {
		return nil, errNotRegular
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // a pipe put there meanwhile does not block the open
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, errNotRegular
	}
	raw, err := io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && int64(len(raw)) > most {
		err = errTooLarge
	}
	return raw, err
}
