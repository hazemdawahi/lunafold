package toolentry

import "io/fs"

// mine: Windows itself refuses a new file in a folder of another user.
func mine(fs.FileInfo) bool { return true }
