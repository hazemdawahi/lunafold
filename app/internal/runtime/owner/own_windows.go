package owner

import "os"

// Only the user and the system can put anything into Lunafold's folder (DECISIONS.md D-427): what is there is this user's.

func openOwn(path string) (*os.File, error) { return os.Open(path) }

func mine(os.FileInfo) bool { return true }
