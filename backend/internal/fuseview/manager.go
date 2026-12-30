package fuseview

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var ErrFuseUnavailable = errors.New("FUSE (/dev/fuse) is not available in this environment")

// Task describes an active cross-device read-only restore mount.
type Task struct {
	TaskID         string `json:"taskId"`
	AccountID      string `json:"accountId"`
	SourceDeviceID string `json:"sourceDeviceId"`
	TargetDeviceID string `json:"targetDeviceId"`
	SnapshotName   string `json:"snapshotName"`
	SourcePath     string `json:"sourcePath"`
	MountPath      string `json:"mountPath"`
	CreatedAt      string `json:"createdAt"`
}

type activeMount struct {
	task    Task
	unmount func() error
}

// Manager supervises read-only cross-device FUSE restore views and gracefully
// degrades when /dev/fuse is absent.
type Manager struct {
	mu            sync.Mutex
	available     bool
	unavailableRe string
	mounts        map[string]*activeMount // keyed by taskId
}

func NewManager() *Manager {
	avail, reason := probeFuse()
	return &Manager{
		available:     avail,
		unavailableRe: reason,
		mounts:        make(map[string]*activeMount),
	}
}

func (m *Manager) Status() (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.available, m.unavailableRe
}

func (m *Manager) List() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Task, 0, len(m.mounts))
	for _, am := range m.mounts {
		out = append(out, am.task)
	}
	return out
}

func (m *Manager) ArmRestore(accountID, accountBackupDir, sourceDeviceID, targetDeviceID, snapshotName, sourcePath string) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return Task{}, fmt.Errorf("%w: %s", ErrFuseUnavailable, m.unavailableRe)
	}

	restoreRoot := filepath.Join(accountBackupDir, "backups", ".restore")
	mountPath := filepath.Join(restoreRoot, targetDeviceID, ".AllBackup", snapshotName)
	if err := os.MkdirAll(mountPath, 0o755); err != nil {
		return Task{}, err
	}

	// Ensure no conflicting mount exists for this target device.
	for id, existing := range m.mounts {
		if existing.task.AccountID == accountID && existing.task.TargetDeviceID == targetDeviceID {
			_ = existing.unmount()
			delete(m.mounts, id)
		}
	}

	unmountFn, err := mountReadOnlySnapshot(mountPath, snapshotName, sourcePath)
	if err != nil {
		return Task{}, err
	}

	taskID := fmt.Sprintf("rst-%d", time.Now().UnixNano())
	task := Task{
		TaskID:         taskID,
		AccountID:      accountID,
		SourceDeviceID: sourceDeviceID,
		TargetDeviceID: targetDeviceID,
		SnapshotName:   snapshotName,
		SourcePath:     sourcePath,
		MountPath:      mountPath,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
	}

	pointerPath := filepath.Join(restoreRoot, "active.json")
	raw, _ := json.MarshalIndent(task, "", "  ")
	tmp := pointerPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		_ = unmountFn()
		return Task{}, err
	}
	if err := os.Rename(tmp, pointerPath); err != nil {
		_ = unmountFn()
		return Task{}, err
	}

	m.mounts[taskID] = &activeMount{task: task, unmount: unmountFn}
	return task, nil
}

func (m *Manager) StopRestore(taskID, accountBackupDir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	am, ok := m.mounts[taskID]
	if !ok {
		return os.ErrNotExist
	}
	err := am.unmount()
	delete(m.mounts, taskID)
	pointer := filepath.Join(accountBackupDir, "backups", ".restore", "active.json")
	_ = os.Remove(pointer)
	return err
}

func (m *Manager) IsSourceActive(snapshotPath string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	clean := filepath.Clean(snapshotPath)
	for _, am := range m.mounts {
		if filepath.Clean(am.task.SourcePath) == clean {
			return true
		}
	}
	return false
}

func (m *Manager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, am := range m.mounts {
		_ = am.unmount()
		delete(m.mounts, id)
	}
}
