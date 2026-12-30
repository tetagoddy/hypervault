package trash

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const TrashDirName = ".hypervault-trash"

// Item represents one soft-deleted snapshot stored inside an account's trash folder.
type Item struct {
	ID           string `json:"id"`
	AccountID    string `json:"accountId"`
	DeviceName   string `json:"deviceName"`
	SnapshotName string `json:"snapshotName"`
	OriginalPath string `json:"originalPath"`
	TrashPath    string `json:"trashPath"`
	SizeBytes    int64  `json:"sizeBytes"`
	DeletedAt    string `json:"deletedAt"`
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func dirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += fi.Size()
		}
		return nil
	})
	return total
}

func MoveToTrash(accountID, accountBackupDir, deviceName, snapshotName, snapshotPath string) (Item, error) {
	if _, err := os.Stat(snapshotPath); err != nil {
		return Item{}, err
	}
	id := newID()
	trashDir := filepath.Join(accountBackupDir, TrashDirName, id)
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		return Item{}, err
	}
	payloadPath := filepath.Join(trashDir, "payload")
	if err := os.Rename(snapshotPath, payloadPath); err != nil {
		_ = os.RemoveAll(trashDir)
		return Item{}, fmt.Errorf("move to trash failed: %w", err)
	}
	item := Item{
		ID:           id,
		AccountID:    accountID,
		DeviceName:   deviceName,
		SnapshotName: snapshotName,
		OriginalPath: snapshotPath,
		TrashPath:    payloadPath,
		SizeBytes:    dirSize(payloadPath),
		DeletedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	raw, _ := json.MarshalIndent(item, "", "  ")
	if err := os.WriteFile(filepath.Join(trashDir, "meta.json"), raw, 0o600); err != nil {
		return item, err
	}
	return item, nil
}

func List(accountID, accountBackupDir string) []Item {
	root := filepath.Join(accountBackupDir, TrashDirName)
	entries, err := os.ReadDir(root)
	if err != nil {
		return []Item{}
	}
	var out []Item
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		metaPath := filepath.Join(root, e.Name(), "meta.json")
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var it Item
		if json.Unmarshal(raw, &it) == nil {
			it.AccountID = accountID
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeletedAt > out[j].DeletedAt })
	return out
}

func validateTrashID(trashID string) error {
	if trashID == "" || trashID == "." || trashID == ".." || filepath.Base(trashID) != trashID || strings.ContainsAny(trashID, `/\`) {
		return errors.New("invalid trash ID")
	}
	return nil
}

func isWithinDir(baseDir, candidate string) bool {
	absBase, err1 := filepath.Abs(baseDir)
	absCand, err2 := filepath.Abs(candidate)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absCand)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func Restore(accountBackupDir, trashID string) (string, error) {
	if err := validateTrashID(trashID); err != nil {
		return "", err
	}
	itemDir := filepath.Join(accountBackupDir, TrashDirName, trashID)
	raw, err := os.ReadFile(filepath.Join(itemDir, "meta.json"))
	if err != nil {
		return "", err
	}
	var it Item
	if err := json.Unmarshal(raw, &it); err != nil {
		return "", err
	}
	if !isWithinDir(accountBackupDir, it.OriginalPath) || !isWithinDir(itemDir, it.TrashPath) {
		return "", errors.New("trash metadata path escapes account directory")
	}
	dest := it.OriginalPath
	if _, err := os.Stat(dest); err == nil {
		dest = fmt.Sprintf("%s.restored-%d", dest, time.Now().Unix())
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(it.TrashPath, dest); err != nil {
		return "", err
	}
	_ = os.RemoveAll(itemDir)
	return dest, nil
}

func DeletePermanent(accountBackupDir, trashID string) error {
	if err := validateTrashID(trashID); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(accountBackupDir, TrashDirName, trashID))
}

func Empty(accountBackupDir string) error {
	root := filepath.Join(accountBackupDir, TrashDirName)
	return os.RemoveAll(root)
}
