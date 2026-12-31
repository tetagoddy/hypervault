package backup

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestMetaStorePersistenceAndApply(t *testing.T) {
	dataDir := t.TempDir()
	ms, err := NewMetaStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ms.Set("acct-1/Dev--1/.AllBackup/snap1", true, "换机前备份"); err != nil {
		t.Fatal(err)
	}
	ms2, err := NewMetaStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	snaps := []Snapshot{
		{ID: "acct-1/Dev--1/.AllBackup/snap1"},
		{ID: "acct-1/Dev--1/.AllBackup/snap2"},
	}
	ms2.Apply(snaps)
	if !snaps[0].Pinned || snaps[0].Note != "换机前备份" {
		t.Fatalf("expected pinned+note applied, got %+v", snaps[0])
	}
	if snaps[1].Pinned || snaps[1].Note != "" {
		t.Fatalf("expected unpinned snap2, got %+v", snaps[1])
	}
	// Clearing pin and note prunes entry cleanly
	if _, err := ms2.Set("acct-1/Dev--1/.AllBackup/snap1", false, ""); err != nil {
		t.Fatal(err)
	}
	if ms2.IsPinned("acct-1/Dev--1/.AllBackup/snap1") {
		t.Fatal("expected snap1 unpinned")
	}
}

func TestScanAccountEmptyAlbumHasNonZeroModTime(t *testing.T) {
	acctDir := t.TempDir()
	albumDir := filepath.Join(acctDir, "backups", ".devices", "Xiaomi--aabbccddeeff", "Camera")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	snaps := ScanAccount("acct-1", acctDir)
	if len(snaps) != 1 {
		t.Fatalf("expected 1 album snapshot, got %d", len(snaps))
	}
	if strings.HasPrefix(snaps[0].ModTime, "0001-") {
		t.Fatalf("expected non-zero ModTime for empty album dir, got %s", snaps[0].ModTime)
	}
}

func TestParseDescriptorAndVerifyHyperOS4Schema(t *testing.T) {
	snap := t.TempDir()
	_ = os.WriteFile(filepath.Join(snap, "微信(com.tencent.mm).bak.000"), []byte("wx0"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "微信(com.tencent.mm).bak.001"), []byte("wx1"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "backup_wechat.zip.000"), []byte("wxzip"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "backup_image.zip.000"), []byte("img0"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "backup_image.zip.001"), []byte("img1"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "backup_audio.zip.000"), []byte("aud0"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "backup_video.zip.000"), []byte("vid0"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "backup_doc.zip"), []byte("doc"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "Uber Eats(com.ubercab.eats).bak"), []byte("ue-bak-with-header"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "Uber Eats(com.ubercab.eats).split"), []byte("ue-split"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "XHS(com.xingin.xhs).bak.000"), []byte("xhs0"), 0o644)
	_ = os.WriteFile(filepath.Join(snap, "end"), nil, 0o644)

	xmlData := `<?xml version="1.0" encoding="utf-8"?>
<MIUI-backup>
  <deviceName>Xiaomi 17 Pro Max</deviceName>
  <device>popsicle</device>
  <miuiVersion>OS4.0.6.0.XPBCNXM</miuiVersion>
  <packages>
    <package>
      <packageName>com.tencent.mm</packageName>
      <displayName>微信</displayName>
      <bakFile>/storage/emulated/0/MIUI/backup/AllBackupTemp/ABCD/snap/微信(com.tencent.mm).bak</bakFile>
      <bakFile>/storage/emulated/0/Pictures/WeiXin</bakFile>
      <bakFile>微信(com.tencent.mm).bak</bakFile>
      <bakType>2</bakType>
      <bakFileSize>1</bakFileSize>
      <totalChunks>2</totalChunks>
      <zipTotalChunks>1</zipTotalChunks>
    </package>
    <package>
      <packageName>files_for_backup</packageName>
      <displayName />
      <bakFile>/storage/emulated/0/DCIM/IMG_1.HEIC</bakFile>
      <bakType>5</bakType>
      <bakFileSize>99999</bakFileSize>
      <zipTotalChunks>2</zipTotalChunks>
    </package>
    <package>
      <packageName>files_for_backup</packageName>
      <displayName />
      <bakFile>/storage/emulated/0/Music/a.m4a</bakFile>
      <bakType>6</bakType>
      <zipTotalChunks>1</zipTotalChunks>
    </package>
    <package>
      <packageName>files_for_backup</packageName>
      <displayName />
      <bakFile>/storage/emulated/0/Movies/v.mov</bakFile>
      <bakType>7</bakType>
      <zipTotalChunks>1</zipTotalChunks>
    </package>
    <package>
      <packageName>files_for_backup</packageName>
      <displayName />
      <bakFile>/storage/emulated/0/Documents/d.pdf</bakFile>
      <bakType>8</bakType>
    </package>
    <package>
      <packageName>com.ubercab.eats</packageName>
      <displayName>Uber Eats</displayName>
      <bakFile>Uber Eats(com.ubercab.eats).bak</bakFile>
      <splitFile>Uber Eats(com.ubercab.eats).split</splitFile>
      <splitFileSize>8</splitFileSize>
      <bakFileSize>12</bakFileSize>
      <bakType>2</bakType>
    </package>
    <package>
      <packageName>com.xingin.xhs</packageName>
      <displayName>小红书</displayName>
      <bakFile>XHS(com.xingin.xhs).bak</bakFile>
      <splitFile>XHS(com.xingin.xhs).split</splitFile>
      <splitFileSize>99</splitFileSize>
      <bakType>2</bakType>
      <totalChunks>1</totalChunks>
    </package>
  </packages>
</MIUI-backup>`
	_ = os.WriteFile(filepath.Join(snap, "descript.xml"), []byte(xmlData), 0o644)

	desc, err := ParseDescriptor(filepath.Join(snap, "descript.xml"))
	if err != nil {
		t.Fatalf("ParseDescriptor: %v", err)
	}
	if desc.DeviceName != "Xiaomi 17 Pro Max" {
		t.Fatalf("expected deviceName Xiaomi 17 Pro Max, got %q", desc.DeviceName)
	}
	if desc.OSVersion != "OS4.0.6.0.XPBCNXM" {
		t.Fatalf("expected osVersion OS4.0.6.0.XPBCNXM, got %q", desc.OSVersion)
	}
	if len(desc.Items) != 7 {
		t.Fatalf("expected 7 descriptor items, got %d", len(desc.Items))
	}
	if desc.Items[0].FileName != "微信(com.tencent.mm).bak" || desc.Items[0].Name != "微信" {
		t.Fatalf("unexpected wechat item: %+v", desc.Items[0])
	}
	if desc.Items[1].FileName != "backup_image.zip" || desc.Items[1].Name != "图片" {
		t.Fatalf("unexpected image media item: %+v", desc.Items[1])
	}
	if desc.Items[2].FileName != "backup_audio.zip" || desc.Items[2].Name != "音频" {
		t.Fatalf("unexpected audio media item: %+v", desc.Items[2])
	}
	if desc.Items[3].FileName != "backup_video.zip" || desc.Items[3].Name != "视频" {
		t.Fatalf("unexpected video media item: %+v", desc.Items[3])
	}
	if desc.Items[4].FileName != "backup_doc.zip" || desc.Items[4].Name != "文档" {
		t.Fatalf("unexpected doc media item: %+v", desc.Items[4])
	}

	rep, err := VerifySnapshot(snap, false)
	if err != nil {
		t.Fatalf("VerifySnapshot: %v", err)
	}
	// 7 primary + 1 backup_wechat.zip + 2 split APKs = 10 targets; only XHS .split missing
	if rep.TotalItems != 10 || rep.PassedItems != 9 || rep.FailedItems != 1 || rep.Status != "warning" {
		t.Fatalf("unexpected report summary: total=%d passed=%d failed=%d status=%s items=%+v",
			rep.TotalItems, rep.PassedItems, rep.FailedItems, rep.Status, rep.Items)
	}
	var failed []VerifyItemResult
	for _, it := range rep.Items {
		if !it.OK {
			failed = append(failed, it)
		}
	}
	if len(failed) != 1 || failed[0].FileName != "XHS(com.xingin.xhs).split" || failed[0].Error != "split APK (.split) missing (app data .bak intact)" {
		t.Fatalf("unexpected failed items: %+v", failed)
	}
}
