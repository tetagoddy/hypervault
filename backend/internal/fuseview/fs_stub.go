//go:build !linux

package fuseview

func probeFuse() (bool, string) {
	return false, "FUSE cross-device restore requires Linux /dev/fuse"
}

func mountReadOnlySnapshot(mountPath, snapshotName, sourcePath string) (func() error, error) {
	return nil, ErrFuseUnavailable
}
