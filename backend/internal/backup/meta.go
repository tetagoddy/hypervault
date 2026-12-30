package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// SnapshotMeta stores user-assigned pin protection and notes per snapshot ID.
type SnapshotMeta struct {
	Pinned    bool   `json:"pinned"`
	Note      string `json:"note,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// MetaStore persists snapshot metadata under DATA_DIR/snapshot-meta.json.
type MetaStore struct {
	path  string
	mu    sync.RWMutex
	items map[string]SnapshotMeta
}

func NewMetaStore(dataDir string) (*MetaStore, error) {
	ms := &MetaStore{
		path:  filepath.Join(dataDir, "snapshot-meta.json"),
		items: make(map[string]SnapshotMeta),
	}
	if raw, err := os.ReadFile(ms.path); err == nil {
		var loaded map[string]SnapshotMeta
		if json.Unmarshal(raw, &loaded) == nil && loaded != nil {
			ms.items = loaded
		}
	}
	return ms, nil
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}

func (ms *MetaStore) Set(snapshotID string, pinned bool, note string) (SnapshotMeta, error) {
	cleanNote := truncateRunes(note, 200)
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if !pinned && cleanNote == "" {
		delete(ms.items, snapshotID)
		return SnapshotMeta{}, ms.saveLocked()
	}
	meta := SnapshotMeta{
		Pinned:    pinned,
		Note:      cleanNote,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	ms.items[snapshotID] = meta
	if err := ms.saveLocked(); err != nil {
		return SnapshotMeta{}, err
	}
	return meta, nil
}

func (ms *MetaStore) Get(snapshotID string) (SnapshotMeta, bool) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	m, ok := ms.items[snapshotID]
	return m, ok
}

func (ms *MetaStore) IsPinned(snapshotID string) bool {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	return ms.items[snapshotID].Pinned
}

func (ms *MetaStore) Apply(snaps []Snapshot) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	for i := range snaps {
		if m, ok := ms.items[snaps[i].ID]; ok {
			snaps[i].Pinned = m.Pinned
			snaps[i].Note = m.Note
		}
	}
}

func (ms *MetaStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(ms.path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(ms.items, "", "  ")
	if err != nil {
		return err
	}
	tmp := ms.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ms.path)
}
