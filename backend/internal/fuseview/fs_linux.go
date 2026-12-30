//go:build linux

package fuseview

import (
	"context"
	"fmt"
	"os"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

func probeFuse() (bool, string) {
	fi, err := os.Stat("/dev/fuse")
	if err != nil {
		return false, "未检测到 /dev/fuse 设备，跨设备还原已优雅降级（不影响整机备份与浏览）"
	}
	if fi.Mode()&os.ModeDevice == 0 {
		return false, "/dev/fuse 不是有效字符设备"
	}
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		return false, fmt.Sprintf("/dev/fuse 不可读写: %v", err)
	}
	_ = f.Close()
	return true, ""
}

// readOnlyLoopback wraps go-fuse LoopbackNode and rejects every mutating syscall with EROFS.
type readOnlyNode struct {
	fs.LoopbackNode
}

func (n *readOnlyNode) Create(ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, syscall.EROFS
}
func (n *readOnlyNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, syscall.EROFS
}
func (n *readOnlyNode) Unlink(ctx context.Context, name string) syscall.Errno {
	return syscall.EROFS
}
func (n *readOnlyNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	return syscall.EROFS
}
func (n *readOnlyNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	return syscall.EROFS
}
func (n *readOnlyNode) Link(ctx context.Context, target fs.InodeEmbedder, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, syscall.EROFS
}
func (n *readOnlyNode) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, syscall.EROFS
}
func (n *readOnlyNode) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	return syscall.EROFS
}

func mountReadOnlySnapshot(mountPath, snapshotName, sourcePath string) (func() error, error) {
	rootData := &fs.LoopbackRoot{
		Path: sourcePath,
		NewNode: func(root *fs.LoopbackRoot, parent *fs.Inode, name string, st *syscall.Stat_t) fs.InodeEmbedder {
			return &readOnlyNode{LoopbackNode: fs.LoopbackNode{RootData: root}}
		},
	}
	rootNode := &readOnlyNode{LoopbackNode: fs.LoopbackNode{RootData: rootData}}
	server, err := fs.Mount(mountPath, rootNode, &fs.Options{
		MountOptions: fuse.MountOptions{
			FsName:     "hypervault-restore",
			Name:       "hypervault-ro",
			AllowOther: false,
			Options:    []string{"ro"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("fuse mount (%s) failed: %w", snapshotName, err)
	}
	return server.Unmount, nil
}
