package fuseview

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	ErrFuseUnavailable = errors.New("FUSE (/dev/fuse) is not available in this environment")
	deviceIDRe         = regexp.MustCompile(`^[0-9a-fA-F]{8,16}$`)
)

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
	task             Task
	accountBackupDir string
	unmount          func() error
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

func validateTargetDeviceID(id string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(id))
	if !deviceIDRe.MatchString(clean) {
		return "", errors.New("targetDeviceId must be 8-16 hex characters")
	}
	return clean, nil
}

func validateSnapshotName(name string) (string, error) {
	clean := strings.TrimSpace(name)
	if clean == "" || len(clean) > 128 {
		return "", errors.New("invalid snapshotName")
	}
	if clean == "." || clean == ".." || strings.ContainsAny(clean, "/\\\x00") || strings.Contains(clean, "..") {
		return "", errors.New("snapshotName contains invalid path characters")
	}
	return clean, nil
}

func detectBackupKindDir(sourcePath string) string {
	parent := filepath.Base(filepath.Dir(sourcePath))
	if parent == ".AppBackup" {
		return ".AppBackup"
	}
	return ".AllBackup"
}

func (m *Manager) writeActivePointerLocked(accountID, accountBackupDir string) error {
	restoreRoot := filepath.Join(accountBackupDir, "backups", ".restore")
	pointerPath := filepath.Join(restoreRoot, "active.json")
	targets := make(map[string]Task)
	latest := ""
	for _, am := range m.mounts {
		if am.task.AccountID == accountID {
			targets[am.task.TargetDeviceID] = am.task
			latest = am.task.TargetDeviceID
		}
	}
	if len(targets) == 0 {
		_ = os.Remove(pointerPath)
		return nil
	}
	payload := struct {
		TargetDeviceID string          `json:"targetDeviceId"`
		Targets        map[string]Task `json:"targets"`
	}{
		TargetDeviceID: latest,
		Targets:        targets,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	tmp := pointerPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, pointerPath)
}

func cleanupEmptyDirs(startPath, stopAt string) {
	cur := filepath.Clean(startPath)
	root := filepath.Clean(stopAt)
	for cur != root && strings.HasPrefix(cur, root+string(os.PathSeparator)) {
		if err := os.Remove(cur); err != nil {
			break
		}
		cur = filepath.Dir(cur)
	}
}

func (m *Manager) ArmRestore(accountID, accountBackupDir, sourceDeviceID, targetDeviceID, snapshotName, sourcePath string) (Task, error) {
	cleanTargetID, err := validateTargetDeviceID(targetDeviceID)
	if err != nil {
		return Task{}, err
	}
	cleanSnapName, err := validateSnapshotName(snapshotName)
	if err != nil {
		return Task{}, err
	}
	fi, err := os.Stat(sourcePath)
	if err != nil || !fi.IsDir() {
		return Task{}, errors.New("sourcePath must be an existing snapshot directory")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return Task{}, fmt.Errorf("%w: %s", ErrFuseUnavailable, m.unavailableRe)
	}

	restoreRoot := filepath.Join(accountBackupDir, "backups", ".restore")
	kindDir := detectBackupKindDir(sourcePath)
	mountPath := filepath.Join(restoreRoot, cleanTargetID, kindDir, cleanSnapName)
	if err := os.MkdirAll(mountPath, 0o755); err != nil {
		return Task{}, err
	}

	// Ensure no conflicting mount exists for this target device.
	for id, existing := range m.mounts {
		if existing.task.AccountID == accountID && existing.task.TargetDeviceID == cleanTargetID {
			_ = existing.unmount()
			cleanupEmptyDirs(existing.task.MountPath, restoreRoot)
			delete(m.mounts, id)
		}
	}

	unmountFn, err := mountReadOnlySnapshot(mountPath, cleanSnapName, sourcePath)
	if err != nil {
		cleanupEmptyDirs(mountPath, restoreRoot)
		return Task{}, err
	}

	taskID := fmt.Sprintf("rst-%d", time.Now().UnixNano())
	task := Task{
		TaskID:         taskID,
		AccountID:      accountID,
		SourceDeviceID: sourceDeviceID,
		TargetDeviceID: cleanTargetID,
		SnapshotName:   cleanSnapName,
		SourcePath:     sourcePath,
		MountPath:      mountPath,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
	}

	m.mounts[taskID] = &activeMount{
		task:             task,
		accountBackupDir: accountBackupDir,
		unmount:          unmountFn,
	}
	if err := m.writeActivePointerLocked(accountID, accountBackupDir); err != nil {
		delete(m.mounts, taskID)
		_ = unmountFn()
		cleanupEmptyDirs(mountPath, restoreRoot)
		return Task{}, err
	}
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
	restoreRoot := filepath.Join(accountBackupDir, "backups", ".restore")
	cleanupEmptyDirs(am.task.MountPath, restoreRoot)
	_ = m.writeActivePointerLocked(am.task.AccountID, accountBackupDir)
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

func (m *Manager) StopAccount(accountID, accountBackupDir string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	stopped := 0
	restoreRoot := filepath.Join(accountBackupDir, "backups", ".restore")
	for id, am := range m.mounts {
		if am.task.AccountID == accountID {
			_ = am.unmount()
			cleanupEmptyDirs(am.task.MountPath, restoreRoot)
			delete(m.mounts, id)
			stopped++
		}
	}
	if stopped > 0 {
		_ = m.writeActivePointerLocked(accountID, accountBackupDir)
	}
	return stopped
}

func (m *Manager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	accts := make(map[string]string)
	for id, am := range m.mounts {
		accts[am.task.AccountID] = am.accountBackupDir
		_ = am.unmount()
		restoreRoot := filepath.Join(am.accountBackupDir, "backups", ".restore")
		cleanupEmptyDirs(am.task.MountPath, restoreRoot)
		delete(m.mounts, id)
	}
	for aid, dir := range accts {
		_ = m.writeActivePointerLocked(aid, dir)
	}
}
