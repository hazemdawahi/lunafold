package contract

import "testing"

// A small disk keeps a share free, a big one no more than 10 GB: a laptop of 1 TB with 42 GB free has room (D-944).
func TestDiskReserve(t *testing.T) {
	const gb = 1_000_000_000
	for total, want := range map[int64]int64{
		0:           0,
		20 * gb:     3 * gb,
		60 * gb:     9 * gb,
		100 * gb:    DiskReserveMaxBytes,
		1_000 * gb:  DiskReserveMaxBytes,
		20_000 * gb: DiskReserveMaxBytes,
	} {
		if got := DiskReserve(total); got != want {
			t.Errorf("of %d GB %d bytes stay free, not %d", total/gb, got, want)
		}
	}
}
