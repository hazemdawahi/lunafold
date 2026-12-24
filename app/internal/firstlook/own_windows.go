package firstlook

import "io/fs"

// Setup does not run on Windows yet: until it does, no folder of a PC is proposed.

const plainFile = 0

func usable(string) bool { return false }

func ownedBy(fs.FileInfo, uint32) bool { return false }

func disk(fs.FileInfo) uint64 { return 0 }
