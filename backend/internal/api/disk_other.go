//go:build !unix

package api

func diskUsage(_ string) (total uint64, free uint64) {
	return 0, 0
}
