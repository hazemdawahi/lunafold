package statustext

import (
	"path"
	"strings"
)

// envInBraces: in these settings {env:NAME} stands for a variable, where others have ${NAME}.
func envInBraces(file string) bool { return strings.HasPrefix(path.Base(file), "opencode.json") }
