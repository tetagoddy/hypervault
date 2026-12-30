package retention

import (
	"os"
	"sort"
	"time"

	"github.com/hypervault-nas/hypervault/internal/backup"
	"github.com/hypervault-nas/hypervault/internal/config"
	"github.com/hypervault-nas/hypervault/internal/trash"
)

// Candidate describes one snapshot selected by a retention policy.
type Candidate struct {
	AccountID    string `json:"accountId"`
	DeviceID     string `json:"deviceId"`
	DeviceName   string `json:"deviceName"`
	SnapshotName string `json:"snapshotName"`
	Path         string `json:"path"`
	SizeBytes    int64  `json:"sizeBytes"`
	Reason       string `json:"reason"`
}

// RunResult summarizes a dry-run or live retention sweep.
type RunResult struct {
	DryRun      bool        `json:"dryRun"`
	EvaluatedAt string      `json:"evaluatedAt"`
	Candidates  []Candidate `json:"candidates"`
	FreedBytes  int64       `json:"freedBytes"`
	Errors      []string    `json:"errors,omitempty"`
}

// Evaluate determines which completed snapshots should be pruned per device.
// In-progress snapshots and active FUSE restore sources are NEVER selected.
func Evaluate(
	snapshots []backup.Snapshot,
	policy config.RetentionPolicy,
	now time.Time,
	isProtected func(path string) bool,
) []Candidate {
	// Group full & app snapshots by (accountId, deviceDir, kind)
	groups := make(map[string][]backup.Snapshot)
	for _, s := range snapshots {
		if s.Kind == "album" || s.Status == "in_progress" || s.Pinned {
			continue
		}
		if isProtected != nil && isProtected(s.Path) {
			continue
		}
		key := s.AccountID + "|" + s.DeviceDir + "|" + s.Kind
		groups[key] = append(groups[key], s)
	}

	var candidates []Candidate
	seen := make(map[string]bool)
	for _, list := range groups {
		sort.Slice(list, func(i, j int) bool { return list[i].ModTime > list[j].ModTime })
		for idx, s := range list {
			reason := ""
			if policy.KeepCount > 0 && idx >= policy.KeepCount {
				reason = "exceeds_keep_count"
			}
			if reason == "" && policy.MaxAgeDays > 0 {
				if mt, err := time.Parse(time.RFC3339, s.ModTime); err == nil {
					if now.Sub(mt) > time.Duration(policy.MaxAgeDays)*24*time.Hour {
						reason = "exceeds_max_age_days"
					}
				}
			}
			if reason != "" && !seen[s.Path] {
				seen[s.Path] = true
				candidates = append(candidates, Candidate{
					AccountID:    s.AccountID,
					DeviceID:     s.DeviceID,
					DeviceName:   s.DeviceName,
					SnapshotName: s.Name,
					Path:         s.Path,
					SizeBytes:    s.TotalBytes,
					Reason:       reason,
				})
			}
		}
	}
	return candidates
}

// Execute evaluates and optionally deletes or trashes matched snapshots.
func Execute(
	snapshots []backup.Snapshot,
	policy config.RetentionPolicy,
	dryRun bool,
	accountDirFn func(accountID string) (string, error),
	isProtected func(path string) bool,
) RunResult {
	cands := Evaluate(snapshots, policy, time.Now().UTC(), isProtected)
	res := RunResult{
		DryRun:      dryRun,
		EvaluatedAt: time.Now().UTC().Format(time.RFC3339),
		Candidates:  cands,
	}
	if res.Candidates == nil {
		res.Candidates = []Candidate{}
	}
	for _, c := range cands {
		res.FreedBytes += c.SizeBytes
		if dryRun {
			continue
		}
		if policy.MoveToTrash {
			acctDir, err := accountDirFn(c.AccountID)
			if err != nil {
				res.Errors = append(res.Errors, err.Error())
				continue
			}
			if _, err := trash.MoveToTrash(c.AccountID, acctDir, c.DeviceName, c.SnapshotName, c.Path); err != nil {
				res.Errors = append(res.Errors, err.Error())
			}
		} else {
			if err := os.RemoveAll(c.Path); err != nil {
				res.Errors = append(res.Errors, err.Error())
			}
		}
	}
	return res
}
