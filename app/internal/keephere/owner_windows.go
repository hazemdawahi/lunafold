package keephere

import (
	"io/fs"
	"os"
)

func giveTo(*os.Root, string, fs.FileInfo) error { return nil }
