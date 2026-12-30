package retention

import (
	"testing"
	"time"

	"github.com/hypervault-nas/hypervault/internal/backup"
	"github.com/hypervault-nas/hypervault/internal/config"
)

func TestEvaluateProtectsInProgressAndRestoreSources(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	snaps := []backup.Snapshot{
		{AccountID: "a1", DeviceDir: "Phone--1", Kind: "full", Name: "s3", Path: "/s3", Status: "complete", TotalBytes: 100, ModTime: now.Add(-1 * 24 * time.Hour).Format(time.RFC3339)},
		{AccountID: "a1", DeviceDir: "Phone--1", Kind: "full", Name: "s2", Path: "/s2", Status: "complete", TotalBytes: 100, ModTime: now.Add(-5 * 24 * time.Hour).Format(time.RFC3339)},
		{AccountID: "a1", DeviceDir: "Phone--1", Kind: "full", Name: "s1", Path: "/s1", Status: "complete", TotalBytes: 100, ModTime: now.Add(-40 * 24 * time.Hour).Format(time.RFC3339)},
		{AccountID: "a1", DeviceDir: "Phone--1", Kind: "full", Name: "live", Path: "/live", Status: "in_progress", TotalBytes: 50, ModTime: now.Format(time.RFC3339)},
	}

	cands := Evaluate(snaps, config.RetentionPolicy{KeepCount: 1, MaxAgeDays: 30}, now, func(p string) bool {
		return p == "/s2" // simulate active FUSE restore source
	})
	if len(cands) != 1 || cands[0].Path != "/s1" {
		t.Fatalf("expected only /s1 pruned, got %+v", cands)
	}
}

func TestEvaluateProtectsPinnedSnapshots(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	snaps := []backup.Snapshot{
		{AccountID: "a1", DeviceDir: "Phone--1", Kind: "full", Name: "s2", Path: "/s2", Status: "complete", TotalBytes: 100, ModTime: now.Add(-1 * 24 * time.Hour).Format(time.RFC3339)},
		{AccountID: "a1", DeviceDir: "Phone--1", Kind: "full", Name: "s1-pinned", Path: "/s1-pinned", Status: "complete", Pinned: true, TotalBytes: 100, ModTime: now.Add(-60 * 24 * time.Hour).Format(time.RFC3339)},
	}
	cands := Evaluate(snaps, config.RetentionPolicy{KeepCount: 1, MaxAgeDays: 7}, now, nil)
	if len(cands) != 0 {
		t.Fatalf("expected pinned snapshot never pruned, got %+v", cands)
	}
}
