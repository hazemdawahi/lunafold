package homebrew

import (
	"os"
	"path/filepath"
	"runtime"
)

// Places are the folders where Homebrew may be. A Mac with an Apple chip can have a second one for Intel programs, which
// does not count. A test names a stand-in, so that it never meets the real one.
var Places = places(runtime.GOOS, runtime.GOARCH)

func places(goos, goarch string) []string {
	switch {
	case goos != "darwin":
		return nil
	case goarch == "arm64":
		return []string{"/opt/homebrew"}
	}
	return []string{"/usr/local"}
}

// Find is the folder of this Mac's Homebrew.
func Find() (prefix string, ok bool) {
	for _, p := range Places {
		if st, err := os.Stat(filepath.Join(p, "bin", "brew")); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p, true
		}
	}
	return "", false
}
