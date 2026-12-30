//go:build unix

package api

import "golang.org/x/sys/unix"

func DiskUsageBytes(path string) (total uint64, free uint64) {
	return diskUsage(path)
}

func diskUsage(path string) (total uint64, free uint64) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, 0
	}
	bsize := uint64(stat.Bsize)
	return stat.Blocks * bsize, stat.Bavail * bsize
}
