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
