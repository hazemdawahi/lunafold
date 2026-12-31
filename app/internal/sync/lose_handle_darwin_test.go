package sync

import "testing"

func handlePath(h dirHandle) string { return diskPathOf(uintptr(h)) }

func newLinuxDisk(t *testing.T) string { return newMacDiskOf(t, "Case-sensitive APFS").on }
