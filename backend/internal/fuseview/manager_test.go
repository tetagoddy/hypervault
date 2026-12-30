package fuseview

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManagerProbeAndGracefulDegrade(t *testing.T) {
	mgr := NewManager()
	avail, reason := mgr.Status()
	if !avail && reason == "" {
		t.Fatal("expected non-empty reason when FUSE is unavailable")
	}
	if !avail {
		if _, err := mgr.ArmRestore("a1", t.TempDir(), "111111111111", "222222222222", "snap1", t.TempDir()); err == nil {
			t.Fatal("expected ArmRestore error when FUSE is unavailable")
		}
	}
	if mgr.IsSourceActive(t.TempDir()) {
		t.Fatal("expected no active source")
	}
	if _, err := mgr.ArmRestore("a1", t.TempDir(), "111111111111", "../../evil", "snap1", t.TempDir()); err == nil {
		t.Fatal("expected invalid targetDeviceId rejected")
	}
	if _, err := mgr.ArmRestore("a1", t.TempDir(), "111111111111", "aabbccddeeff", "../bad", t.TempDir()); err == nil {
		t.Fatal("expected invalid snapshotName rejected")
	}
	if _, err := mgr.ArmRestore("a1", t.TempDir(), "111111111111", "aabbccddeeff", "snap1", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected missing sourcePath rejected")
	}
	if n := mgr.StopAccount("a1", t.TempDir()); n != 0 {
		t.Fatalf("expected 0 mounts stopped, got %d", n)
	}
	// Shutdown cleans active.json if present
	acctDir := t.TempDir()
	restoreRoot := filepath.Join(acctDir, "backups", ".restore")
	if err := os.MkdirAll(restoreRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr.Shutdown()
}
