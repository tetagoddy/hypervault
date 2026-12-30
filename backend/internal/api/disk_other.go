//go:build !unix

package api

func DiskUsageBytes(path string) (total uint64, free uint64) {
	return diskUsage(path)
}

func diskUsage(_ string) (total uint64, free uint64) {
	return 0, 0
}
