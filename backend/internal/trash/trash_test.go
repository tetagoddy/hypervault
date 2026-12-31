package trash

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrashMoveRestoreDelete(t *testing.T) {
	acctDir := t.TempDir()
	snapPath := filepath.Join(acctDir, "backups", "20261230_100000")
	_ = os.MkdirAll(snapPath, 0o755)
	_ = os.WriteFile(filepath.Join(snapPath, "a.bak"), []byte("hello"), 0o644)

	item, err := MoveToTrash("a1", acctDir, "Phone", "20261230_100000", snapPath)
	if err != nil {
		t.Fatalf("MoveToTrash: %v", err)
	}
	if item.SizeBytes != 5 {
		t.Fatalf("size=%d want 5", item.SizeBytes)
	}
	if _, err := os.Stat(snapPath); !os.IsNotExist(err) {
		t.Fatal("expected original snapshot removed")
	}

	items := List("a1", acctDir)
	if len(items) != 1 || items[0].ID != item.ID {
		t.Fatalf("unexpected trash list: %+v", items)
	}

	restored, err := Restore(acctDir, item.ID)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(restored, "a.bak")); err != nil {
		t.Fatalf("expected restored file: %v", err)
	}
	if _, err := Restore(acctDir, "../escape"); err == nil {
		t.Fatal("expected traversal trashID rejected")
	}
}

func TestTrashRestoreRewritesLegacyDotDevicesPath(t *testing.T) {
	acctDir := t.TempDir()
	legacySnap := filepath.Join(acctDir, "backups", ".devices", "Phone--11223344", ".AllBackup", "20261229_010101")
	_ = os.MkdirAll(legacySnap, 0o755)
	_ = os.WriteFile(filepath.Join(legacySnap, "end"), nil, 0o644)

	item, err := MoveToTrash("a1", acctDir, "Phone", "20261229_010101", legacySnap)
	if err != nil {
		t.Fatalf("MoveToTrash: %v", err)
	}
	// Simulate migration from .devices to devices while item is in trash
	newDevices := filepath.Join(acctDir, "backups", "devices")
	if err := os.MkdirAll(newDevices, 0o755); err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(acctDir, item.ID)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	want := filepath.Join(newDevices, "Phone--11223344", ".AllBackup", "20261229_010101")
	if filepath.Clean(restored) != filepath.Clean(want) {
		t.Fatalf("restored=%q want %q", restored, want)
	}
	if _, err := os.Stat(filepath.Join(restored, "end")); err != nil {
		t.Fatalf("expected restored end marker: %v", err)
	}
}

func TestTrashDriveItemExtensionPreserveAndSMBRecycleIngest(t *testing.T) {
	acctDir := t.TempDir()
	docPath := filepath.Join(acctDir, "文档", "report.pdf")
	_ = os.MkdirAll(filepath.Dir(docPath), 0o755)
	_ = os.WriteFile(docPath, []byte("old-pdf"), 0o644)

	it, err := MoveItemToTrash("a1", acctDir, "drive", "web", "智能存储", "report.pdf", "文档/report.pdf", docPath)
	if err != nil {
		t.Fatalf("MoveItemToTrash: %v", err)
	}
	if it.Kind != "drive" || it.IsDir || it.Source != "web" {
		t.Fatalf("unexpected item metadata: %+v", it)
	}
	// Recreate file at original path to verify extension-preserving conflict rename
	_ = os.WriteFile(docPath, []byte("new-pdf"), 0o644)
	restored, err := Restore(acctDir, it.ID)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if filepath.Ext(restored) != ".pdf" || !filepath.IsAbs(restored) || restored == docPath {
		t.Fatalf("expected extension-preserving conflict path, got %q", restored)
	}

	// Simulate Samba vfs_recycle dropping a deleted file (with Copy #1 prefix) into .smb-recycle/
	recycled := filepath.Join(acctDir, TrashDirName, SMBRecycleSubdir, "照片", "Copy #1 of pic.jpg")
	_ = os.MkdirAll(filepath.Dir(recycled), 0o755)
	_ = os.WriteFile(recycled, []byte("jpeg"), 0o644)
	items := List("a1", acctDir)
	if len(items) != 1 || items[0].Source != "phone" || items[0].SnapshotName != "pic.jpg" || items[0].OriginalRelPath != "照片/pic.jpg" {
		t.Fatalf("expected SMB recycled file ingested cleanly, got %+v", items)
	}
}
