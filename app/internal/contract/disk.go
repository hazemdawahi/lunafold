package contract

// DiskReserve is how much of a disk of total bytes Lunafold leaves free, whatever it brings there (data.md §5.5).
func DiskReserve(total int64) int64 {
	return min(total/100*DiskReservePercent, DiskReserveMaxBytes)
}
