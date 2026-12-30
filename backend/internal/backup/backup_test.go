package backup

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestParseDescriptorAndNativeChunkVerify(t *testing.T) {
	root := t.TempDir()
	snap := filepath.Join(root, "backups/.devices/Xiaomi 17 Pro Max--54efc73974a2/.AllBackup/20261230_100000")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}

	c0 := []byte("chunk-zero-")
	c1 := []byte("chunk-one")
	combined := append(append([]byte{}, c0...), c1...)
	sum := md5.Sum(combined)
	sumHex := hex.EncodeToString(sum[:])

	single := []byte("single-app-data")
	_ = os.WriteFile(filepath.Join(snap, "QQ.bak.000"), c0, 0o644)
	_ = os.WriteFile(filepath.Join(snap, "QQ.bak.001"), c1, 0o644)
	_ = os.WriteFile(filepath.Join(snap, "Notes.bak"), single, 0o644)
	_ = os.WriteFile(filepath.Join(snap, "end"), nil, 0o644)

	xmlData := `<?xml version="1.0" encoding="utf-8"?>
<MIUI-backup device="Xiaomi 17 Pro Max" version="OS4.0">
  <package name="QQ.bak" appName="QQ" size="` + "20" + `" md5="` + sumHex + `"/>
  <package name="Notes.bak" appName="Notes" size="15"/>
</MIUI-backup>`
	_ = os.WriteFile(filepath.Join(snap, "descript.xml"), []byte(xmlData), 0o644)

	snaps := ScanAccount("acct-1", root)
	if len(snaps) != 1 || snaps[0].Status != "complete" || !snaps[0].HasEndMarker {
		t.Fatalf("unexpected snapshots: %+v", snaps)
	}

	rep, err := VerifySnapshot(snap, true)
	if err != nil {
		t.Fatalf("VerifySnapshot: %v", err)
	}
	if rep.Status != "passed" || rep.PassedItems != 2 || rep.FailedItems != 0 {
		t.Fatalf("unexpected verify report: %+v", rep)
	}
	if rep.Items[0].Mode != "chunked" || rep.Items[0].ChunkCount != 2 {
		t.Fatalf("expected chunked mode: %+v", rep.Items[0])
	}

	// Remove .000 to verify gap detection
	_ = os.Remove(filepath.Join(snap, "QQ.bak.000"))
	repGap, _ := VerifySnapshot(snap, false)
	if repGap.FailedItems != 1 || repGap.Items[0].OK {
		t.Fatalf("expected chunk gap failure: %+v", repGap.Items[0])
	}
}

func TestStreamZIPAndPathTraversalGuard(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "snap")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "a.bak"), []byte("alpha"), 0o644)

	if _, err := ResolveConfined(root, "../../etc/passwd"); err != nil {
		// filepath.Clean("/../../etc/passwd") stays confined inside root; ensure result is strictly inside root
		t.Fatalf("unexpected error: %v", err)
	} else {
		p, _ := ResolveConfined(root, "../../etc/passwd")
		if rel, err := filepath.Rel(root, p); err != nil || len(rel) >= 2 && rel[:2] == ".." {
			t.Fatalf("path escaped root: %s", p)
		}
	}

	rec := httptest.NewRecorder()
	if err := StreamZIP(rec, root, "snap", "test.zip"); err != nil {
		t.Fatalf("StreamZIP: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("zip reader: %v", err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "a.bak" {
		t.Fatalf("unexpected zip contents: %+v", zr.File)
	}
}
