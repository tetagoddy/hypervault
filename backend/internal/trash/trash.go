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
	"regexp"
	"sort"
	"strings"
	"time"
)

const TrashDirName = ".hypervault-trash"
const SMBRecycleSubdir = ".smb-recycle"

var copyPrefixRe = regexp.MustCompile(`^Copy #\d+ of `)

// Item represents one soft-deleted snapshot or drive item stored inside an account's trash folder.
type Item struct {
	ID              string `json:"id"`
	AccountID       string `json:"accountId"`
	Kind            string `json:"kind"`                      // snapshot | drive
	Source          string `json:"source,omitempty"`          // web | phone | retention
	IsDir           bool   `json:"isDir"`
	DeviceName      string `json:"deviceName"`
	SnapshotName    string `json:"snapshotName"`
	OriginalPath    string `json:"originalPath"`
	OriginalRelPath string `json:"originalRelPath,omitempty"`
	TrashPath       string `json:"trashPath"`
	SizeBytes       int64  `json:"sizeBytes"`
	DeletedAt       string `json:"deletedAt"`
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
	return MoveItemToTrash(accountID, accountBackupDir, "snapshot", "web", deviceName, snapshotName, "", snapshotPath)
}

func MoveItemToTrash(accountID, accountBackupDir, kind, source, deviceName, itemName, originalRelPath, srcPath string) (Item, error) {
	fi, err := os.Lstat(srcPath)
	if err != nil {
		return Item{}, err
	}
	id := newID()
	trashDir := filepath.Join(accountBackupDir, TrashDirName, id)
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		return Item{}, err
	}
	payloadPath := filepath.Join(trashDir, "payload")
	if err := os.Rename(srcPath, payloadPath); err != nil {
		_ = os.RemoveAll(trashDir)
		return Item{}, fmt.Errorf("move to trash failed: %w", err)
	}
	isDir := fi.IsDir()
	size := fi.Size()
	if isDir {
		size = dirSize(payloadPath)
	}
	if kind == "" {
		kind = "snapshot"
	}
	if originalRelPath == "" {
		if rel, rerr := filepath.Rel(accountBackupDir, srcPath); rerr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			originalRelPath = filepath.ToSlash(rel)
		}
	}
	item := Item{
		ID:              id,
		AccountID:       accountID,
		Kind:            kind,
		Source:          source,
		IsDir:           isDir,
		DeviceName:      deviceName,
		SnapshotName:    itemName,
		OriginalPath:    srcPath,
		OriginalRelPath: originalRelPath,
		TrashPath:       payloadPath,
		SizeBytes:       size,
		DeletedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	raw, _ := json.MarshalIndent(item, "", "  ")
	if err := os.WriteFile(filepath.Join(trashDir, "meta.json"), raw, 0o600); err != nil {
		return item, err
	}
	return item, nil
}

func ingestSMBRecycle(accountID, accountBackupDir string) {
	recycleRoot := filepath.Join(accountBackupDir, TrashDirName, SMBRecycleSubdir)
	fi, err := os.Lstat(recycleRoot)
	if err != nil || !fi.IsDir() {
		return
	}
	var emptyDirs []string
	_ = filepath.WalkDir(recycleRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != recycleRoot {
				emptyDirs = append(emptyDirs, p)
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, rerr := filepath.Rel(recycleRoot, p)
		if rerr != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return nil
		}
		dirPart, basePart := filepath.Split(rel)
		cleanBase := copyPrefixRe.ReplaceAllString(basePart, "")
		if cleanBase == "" {
			cleanBase = basePart
		}
		cleanRel := filepath.Clean(filepath.Join(dirPart, cleanBase))
		origPath := filepath.Join(accountBackupDir, cleanRel)
		info, ierr := d.Info()
		size := int64(0)
		delTime := time.Now().UTC()
		if ierr == nil {
			size = info.Size()
			delTime = info.ModTime().UTC()
		}
		id := newID()
		trashDir := filepath.Join(accountBackupDir, TrashDirName, id)
		if err := os.MkdirAll(trashDir, 0o755); err != nil {
			return nil
		}
		payloadPath := filepath.Join(trashDir, "payload")
		if err := os.Rename(p, payloadPath); err != nil {
			_ = os.RemoveAll(trashDir)
			return nil
		}
		item := Item{
			ID:              id,
			AccountID:       accountID,
			Kind:            "drive",
			Source:          "phone",
			IsDir:           false,
			DeviceName:      "手机文件管理",
			SnapshotName:    cleanBase,
			OriginalPath:    origPath,
			OriginalRelPath: filepath.ToSlash(cleanRel),
			TrashPath:       payloadPath,
			SizeBytes:       size,
			DeletedAt:       delTime.Format(time.RFC3339),
		}
		raw, _ := json.MarshalIndent(item, "", "  ")
		_ = os.WriteFile(filepath.Join(trashDir, "meta.json"), raw, 0o600)
		return nil
	})
	for i := len(emptyDirs) - 1; i >= 0; i-- {
		_ = os.Remove(emptyDirs[i])
	}
}

func List(accountID, accountBackupDir string) []Item {
	ingestSMBRecycle(accountID, accountBackupDir)
	root := filepath.Join(accountBackupDir, TrashDirName)
	entries, err := os.ReadDir(root)
	if err != nil {
		return []Item{}
	}
	var out []Item
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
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
			if it.Kind == "" {
				it.Kind = "snapshot"
			}
			if it.OriginalRelPath == "" && it.OriginalPath != "" {
				if rel, rerr := filepath.Rel(accountBackupDir, it.OriginalPath); rerr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
					it.OriginalRelPath = filepath.ToSlash(rel)
				}
			}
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
	legacyPrefix := filepath.Clean(filepath.Join(accountBackupDir, "backups", ".devices")) + string(os.PathSeparator)
	newDevicesDir := filepath.Join(accountBackupDir, "backups", "devices")
	cleanDest := filepath.Clean(dest)
	if strings.HasPrefix(cleanDest, legacyPrefix) {
		if fi, err := os.Stat(newDevicesDir); err == nil && fi.IsDir() {
			dest = filepath.Join(newDevicesDir, strings.TrimPrefix(cleanDest, legacyPrefix))
		}
	}
	if _, err := os.Stat(dest); err == nil {
		ts := time.Now().Unix()
		if !it.IsDir {
			ext := filepath.Ext(dest)
			base := strings.TrimSuffix(dest, ext)
			dest = fmt.Sprintf("%s.restored-%d%s", base, ts, ext)
		} else {
			dest = fmt.Sprintf("%s.restored-%d", dest, ts)
		}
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
