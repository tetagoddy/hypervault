package backup

import (
	"archive/zip"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DescriptorItem describes one backup entry parsed from descript.xml.
type DescriptorItem struct {
	Name           string `json:"name"`
	PackageName    string `json:"packageName,omitempty"`
	FileName       string `json:"fileName"`
	Size           int64  `json:"size"`
	MD5            string `json:"md5,omitempty"`
	BakType        string `json:"bakType,omitempty"`
	Feature        string `json:"feature,omitempty"`
	SplitFile      string `json:"splitFile,omitempty"`
	SplitFileSize  int64  `json:"splitFileSize,omitempty"`
	TotalChunks    int    `json:"totalChunks,omitempty"`
	ZipTotalChunks int    `json:"zipTotalChunks,omitempty"`
}

// Descriptor holds parsed metadata for a HyperOS backup snapshot.
type Descriptor struct {
	DeviceName  string           `json:"deviceName,omitempty"`
	OSVersion   string           `json:"osVersion,omitempty"`
	CreatedAt   string           `json:"createdAt,omitempty"`
	BackupType  string           `json:"backupType,omitempty"`
	Items       []DescriptorItem `json:"items"`
	ParseSource string           `json:"parseSource"` // descript.xml or fallback
}

// Snapshot summarizes one backup snapshot directory.
type Snapshot struct {
	ID            string `json:"id"`
	AccountID     string `json:"accountId"`
	DeviceDir     string `json:"deviceDir"`
	DeviceID      string `json:"deviceId"`
	DeviceName    string `json:"deviceName"`
	Kind          string `json:"kind"` // full (.AllBackup), app (.AppBackup), album
	Name          string `json:"name"`
	Path          string `json:"path"`
	RelPath       string `json:"relPath,omitempty"`
	Status        string `json:"status"` // complete, descriptor_only, in_progress
	HasDescriptor bool   `json:"hasDescriptor"`
	HasEndMarker  bool   `json:"hasEndMarker"`
	TotalBytes    int64  `json:"totalBytes"`
	FileCount     int    `json:"fileCount"`
	ModTime       string `json:"modTime"`
	Pinned        bool   `json:"pinned"`
	Note          string `json:"note,omitempty"`
}

// VerifyItemResult reports verification status of one declared file (single or chunked).
type VerifyItemResult struct {
	FileName      string `json:"fileName"`
	DisplayName   string `json:"displayName"`
	Mode          string `json:"mode"` // single, chunked, missing
	ChunkCount    int    `json:"chunkCount"`
	ExpectedBytes int64  `json:"expectedBytes"`
	ActualBytes   int64  `json:"actualBytes"`
	OK            bool   `json:"ok"`
	Error         string `json:"error,omitempty"`
	MD5           string `json:"md5,omitempty"`
}

// VerifyReport aggregates native chunk verification across a snapshot.
type VerifyReport struct {
	SnapshotPath string             `json:"snapshotPath"`
	Status       string             `json:"status"` // passed, warning, failed
	CheckedAt    string             `json:"checkedAt"`
	TotalItems   int                `json:"totalItems"`
	PassedItems  int                `json:"passedItems"`
	FailedItems  int                `json:"failedItems"`
	TotalBytes   int64              `json:"totalBytes"`
	Items        []VerifyItemResult `json:"items"`
}

// FileEntry represents a directory entry for the confined web file browser.
type FileEntry struct {
	Name    string `json:"name"`
	RelPath string `json:"relPath"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

var chunkSuffixRe = regexp.MustCompile(`^(.+)\.(\d{3})$`)

// ParseDescriptor parses Xiaomi's descript.xml flexibly across MIUI/HyperOS schema variants.
func ParseDescriptor(path string) (Descriptor, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Descriptor{}, err
	}
	desc := Descriptor{ParseSource: "descript.xml", Items: []DescriptorItem{}}

	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	var currentItem *DescriptorItem
	var currentTag string
	var hasRelativeFile bool

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return desc, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			currentTag = name
			if name == "package" || name == "item" || name == "app" || name == "bak" || name == "file" {
				item := DescriptorItem{}
				hasRelativeFile = false
				for _, attr := range t.Attr {
					ak := strings.ToLower(attr.Name.Local)
					switch ak {
					case "name", "filename", "path", "bakfile":
						if item.FileName == "" {
							item.FileName = attr.Value
							if !strings.HasPrefix(attr.Value, "/") {
								hasRelativeFile = true
							}
						}
					case "appname", "label", "title", "displayname":
						item.Name = attr.Value
					case "packagename", "pkg":
						item.PackageName = attr.Value
					case "size", "datasize", "length":
						if n, err := strconv.ParseInt(attr.Value, 10, 64); err == nil {
							item.Size = n
						}
					case "md5", "checksum", "hash":
						item.MD5 = strings.ToLower(attr.Value)
					}
				}
				currentItem = &item
			} else {
				for _, attr := range t.Attr {
					ak := strings.ToLower(attr.Name.Local)
					switch ak {
					case "device", "devicename", "model":
						if desc.DeviceName == "" {
							desc.DeviceName = attr.Value
						}
					case "version", "osversion":
						if desc.OSVersion == "" {
							desc.OSVersion = attr.Value
						}
					case "time", "date", "createdat":
						if desc.CreatedAt == "" {
							desc.CreatedAt = attr.Value
						}
					}
				}
			}
		case xml.CharData:
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			if currentItem != nil {
				switch currentTag {
				case "bakfile", "filename", "file", "path":
					if !strings.HasPrefix(val, "/") {
						currentItem.FileName = val
						hasRelativeFile = true
					} else if !hasRelativeFile && currentItem.FileName == "" {
						currentItem.FileName = val
					}
				case "displayname", "appname", "name", "label":
					if currentItem.Name == "" {
						currentItem.Name = val
					}
				case "packagename", "pkg":
					currentItem.PackageName = val
				case "datasize", "size":
					if n, err := strconv.ParseInt(val, 10, 64); err == nil {
						currentItem.Size = n
					}
				case "md5", "checksum":
					currentItem.MD5 = strings.ToLower(val)
				case "baktype":
					currentItem.BakType = val
				case "feature":
					currentItem.Feature = val
				case "splitfile":
					if !strings.HasPrefix(val, "/") {
						currentItem.SplitFile = val
					}
				case "splitfilesize":
					if n, err := strconv.ParseInt(val, 10, 64); err == nil {
						currentItem.SplitFileSize = n
					}
				case "totalchunks":
					if n, err := strconv.Atoi(val); err == nil {
						currentItem.TotalChunks = n
					}
				case "ziptotalchunks":
					if n, err := strconv.Atoi(val); err == nil {
						currentItem.ZipTotalChunks = n
					}
				}
			} else {
				switch currentTag {
				case "devicename":
					desc.DeviceName = val
				case "device":
					if desc.DeviceName == "" {
						desc.DeviceName = val
					}
				case "miuiversion":
					desc.OSVersion = val
				case "miui_version", "osversion", "version":
					if desc.OSVersion == "" {
						desc.OSVersion = val
					}
				case "date", "time", "createdat":
					if desc.CreatedAt == "" {
						desc.CreatedAt = val
					}
				case "type", "backuptype":
					desc.BackupType = val
				}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if currentItem != nil && (name == "package" || name == "item" || name == "app" || name == "bak" || name == "file") {
				if currentItem.PackageName == "files_for_backup" || (strings.HasPrefix(currentItem.FileName, "/") && (currentItem.BakType == "5" || currentItem.BakType == "6" || currentItem.BakType == "7" || currentItem.BakType == "8")) {
					switch currentItem.BakType {
					case "5":
						currentItem.FileName = "backup_image.zip"
						if currentItem.Name == "" {
							currentItem.Name = "图片"
						}
					case "6":
						currentItem.FileName = "backup_audio.zip"
						if currentItem.Name == "" {
							currentItem.Name = "音频"
						}
					case "7":
						currentItem.FileName = "backup_video.zip"
						if currentItem.Name == "" {
							currentItem.Name = "视频"
						}
					case "8":
						currentItem.FileName = "backup_doc.zip"
						if currentItem.Name == "" {
							currentItem.Name = "文档"
						}
					}
				} else if strings.HasPrefix(currentItem.FileName, "/") {
					currentItem.FileName = filepath.Base(currentItem.FileName)
				}
				if currentItem.FileName != "" {
					if currentItem.Name == "" {
						currentItem.Name = currentItem.FileName
					}
					desc.Items = append(desc.Items, *currentItem)
				}
				currentItem = nil
				hasRelativeFile = false
			}
			currentTag = ""
		}
	}
	return desc, nil
}

// SplitDeviceDirName extracts the human-readable device name and short ID from "<Name>--<id>".
func SplitDeviceDirName(name string) (display, id string) {
	return splitDeviceDirName(name)
}

func splitDeviceDirName(name string) (display, id string) {
	if idx := strings.LastIndex(name, "--"); idx > 0 {
		return name[:idx], name[idx+2:]
	}
	return name, name
}

func dirStats(root string) (total int64, count int, mod time.Time) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		count++
		if info.ModTime().After(mod) {
			mod = info.ModTime()
		}
		return nil
	})
	return
}

// DevicesSubdir returns "devices" by default, falling back to legacy ".devices" only when it exists without "devices".
func DevicesSubdir(accountBackupDir string) string {
	newDir := filepath.Join(accountBackupDir, "backups", "devices")
	if fi, err := os.Stat(newDir); err == nil && fi.IsDir() {
		return "devices"
	}
	legacyDir := filepath.Join(accountBackupDir, "backups", ".devices")
	if fi, err := os.Stat(legacyDir); err == nil && fi.IsDir() {
		return ".devices"
	}
	return "devices"
}

// EnsureFlatLayout initializes backups/AllBackup and backups/AppBackup plus internal .AllBackup/.AppBackup symlinks.
func EnsureFlatLayout(accountBackupDir string) error {
	allDir := filepath.Join(accountBackupDir, "backups", "AllBackup")
	appDir := filepath.Join(accountBackupDir, "backups", "AppBackup")
	if err := os.MkdirAll(allDir, 0o775); err != nil {
		return err
	}
	if err := os.MkdirAll(appDir, 0o775); err != nil {
		return err
	}
	for _, pair := range []struct {
		dot    string
		target string
	}{
		{".AllBackup", filepath.Join("backups", "AllBackup")},
		{".AppBackup", filepath.Join("backups", "AppBackup")},
	} {
		linkPath := filepath.Join(accountBackupDir, pair.dot)
		if fi, err := os.Lstat(linkPath); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if fi.IsDir() {
				if entries, rerr := os.ReadDir(linkPath); rerr == nil && len(entries) == 0 {
					_ = os.Remove(linkPath)
				} else {
					continue
				}
			} else {
				continue
			}
		}
		_ = os.Symlink(pair.target, linkPath)
	}
	return nil
}

// HasLegacyDevices returns true when backups/devices or backups/.devices contains at least one device folder.
func HasLegacyDevices(accountBackupDir string) bool {
	for _, sub := range []string{"devices", ".devices"} {
		dir := filepath.Join(accountBackupDir, "backups", sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				return true
			}
		}
	}
	return false
}

// ScanAccount enumerates snapshots in both flat (backups/AllBackup, backups/AppBackup)
// and legacy (backups/devices/<Device>/.AllBackup, .AppBackup) layouts, deduplicating by real path.
func ScanAccount(accountID, accountBackupDir string) []Snapshot {
	var out []Snapshot
	seen := make(map[string]bool)

	addSnap := func(s Snapshot) {
		key := filepath.Clean(s.Path)
		if realP, err := filepath.EvalSymlinks(s.Path); err == nil {
			key = filepath.Clean(realP)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, s)
	}

	buildSnap := func(id, devDir, devID, devName, kind, name, snapPath, relPath string, sn fs.DirEntry) Snapshot {
		_, errDesc := os.Stat(filepath.Join(snapPath, "descript.xml"))
		_, errEnd := os.Stat(filepath.Join(snapPath, "end"))
		hasDesc := errDesc == nil
		hasEnd := errEnd == nil
		status := "in_progress"
		if hasDesc && hasEnd {
			status = "complete"
		} else if hasDesc {
			status = "descriptor_only"
		}
		if devName == "" && hasDesc {
			if desc, err := ParseDescriptor(filepath.Join(snapPath, "descript.xml")); err == nil && desc.DeviceName != "" {
				devName = desc.DeviceName
			}
		}
		if devName == "" {
			devName = "智能存储设备"
		}
		size, count, mod := dirStats(snapPath)
		if mod.IsZero() {
			if fi, err := sn.Info(); err == nil {
				mod = fi.ModTime()
			}
		}
		return Snapshot{
			ID:            id,
			AccountID:     accountID,
			DeviceDir:     devDir,
			DeviceID:      devID,
			DeviceName:    devName,
			Kind:          kind,
			Name:          name,
			Path:          snapPath,
			RelPath:       relPath,
			Status:        status,
			HasDescriptor: hasDesc,
			HasEndMarker:  hasEnd,
			TotalBytes:    size,
			FileCount:     count,
			ModTime:       mod.UTC().Format(time.RFC3339),
		}
	}

	// 1. Flat layout: backups/AllBackup/<snap> and backups/AppBackup/<snap>
	for _, kindSpec := range []struct {
		folder    string
		dotFolder string
		kind      string
	}{
		{"AllBackup", ".AllBackup", "full"},
		{"AppBackup", ".AppBackup", "app"},
	} {
		kindPath := filepath.Join(accountBackupDir, "backups", kindSpec.folder)
		snaps, err := os.ReadDir(kindPath)
		if err != nil {
			continue
		}
		for _, sn := range snaps {
			if !sn.IsDir() || strings.HasPrefix(sn.Name(), ".") {
				continue
			}
			snapPath := filepath.Join(kindPath, sn.Name())
			relPath := filepath.ToSlash(filepath.Join("backups", kindSpec.folder, sn.Name()))
			id := fmt.Sprintf("%s/%s/%s", accountID, kindSpec.dotFolder, sn.Name())
			addSnap(buildSnap(id, "", "", "", kindSpec.kind, sn.Name(), snapPath, relPath, sn))
		}
	}

	// 2. Legacy layout: backups/devices/<Device>/.AllBackup/<snap> (with .devices fallback)
	devSubdir := DevicesSubdir(accountBackupDir)
	devicesDir := filepath.Join(accountBackupDir, "backups", devSubdir)
	if entries, err := os.ReadDir(devicesDir); err == nil {
		for _, devEntry := range entries {
			if !devEntry.IsDir() || strings.HasPrefix(devEntry.Name(), ".") {
				continue
			}
			devPath := filepath.Join(devicesDir, devEntry.Name())
			devName, devID := splitDeviceDirName(devEntry.Name())

			for _, kindSpec := range []struct {
				folder string
				kind   string
			}{
				{".AllBackup", "full"},
				{".AppBackup", "app"},
			} {
				kindPath := filepath.Join(devPath, kindSpec.folder)
				snaps, err := os.ReadDir(kindPath)
				if err != nil {
					continue
				}
				for _, sn := range snaps {
					if !sn.IsDir() {
						continue
					}
					snapPath := filepath.Join(kindPath, sn.Name())
					relPath := filepath.ToSlash(filepath.Join("backups", devSubdir, devEntry.Name(), kindSpec.folder, sn.Name()))
					id := fmt.Sprintf("%s/%s/%s/%s", accountID, devEntry.Name(), kindSpec.folder, sn.Name())
					addSnap(buildSnap(id, devEntry.Name(), devID, devName, kindSpec.kind, sn.Name(), snapPath, relPath, sn))
				}
			}
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ModTime > out[j].ModTime })
	return out
}

// VerifySnapshot performs native chunk-aware verification without merging or copying files on disk.
func VerifySnapshot(snapshotPath string, checkMD5 bool) (VerifyReport, error) {
	entries, err := os.ReadDir(snapshotPath)
	if err != nil {
		return VerifyReport{}, err
	}
	fileSizes := make(map[string]int64)
	chunkGroups := make(map[string]map[int]string)

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		name := e.Name()
		if name == "descript.xml" || name == ".descript_tmp.xml" || name == "end" {
			continue
		}
		fileSizes[name] = info.Size()
		if m := chunkSuffixRe.FindStringSubmatch(name); m != nil {
			base := m[1]
			idx, _ := strconv.Atoi(m[2])
			if chunkGroups[base] == nil {
				chunkGroups[base] = make(map[int]string)
			}
			chunkGroups[base][idx] = name
		}
	}

	var items []DescriptorItem
	descPath := filepath.Join(snapshotPath, "descript.xml")
	if desc, err := ParseDescriptor(descPath); err == nil && len(desc.Items) > 0 {
		items = desc.Items
	} else {
		// Fallback: group discovered files natively
		seenBase := map[string]bool{}
		for name := range fileSizes {
			if m := chunkSuffixRe.FindStringSubmatch(name); m != nil {
				base := m[1]
				if !seenBase[base] {
					seenBase[base] = true
					items = append(items, DescriptorItem{Name: base, FileName: base})
				}
				continue
			}
			items = append(items, DescriptorItem{Name: name, FileName: name})
		}
		sort.Slice(items, func(i, j int) bool { return items[i].FileName < items[j].FileName })
	}

	type verifyTarget struct {
		fileName       string
		displayName    string
		md5            string
		expectedBytes  int64
		expectedChunks int
		missingMsg     string
	}
	targets := make([]verifyTarget, 0, len(items))
	for _, it := range items {
		disp := it.Name
		if disp == "" {
			disp = it.FileName
		}
		expChunks := it.TotalChunks
		if it.PackageName == "files_for_backup" && it.ZipTotalChunks > 0 {
			expChunks = it.ZipTotalChunks
		}
		targets = append(targets, verifyTarget{
			fileName:       it.FileName,
			displayName:    disp,
			md5:            it.MD5,
			expectedBytes:  it.Size,
			expectedChunks: expChunks,
			missingMsg:     "declared file or chunks not found",
		})
		if it.PackageName == "com.tencent.mm" {
			_, hasSingle := fileSizes["backup_wechat.zip"]
			_, hasChunked := chunkGroups["backup_wechat.zip"]
			if it.ZipTotalChunks > 0 || hasSingle || hasChunked {
				targets = append(targets, verifyTarget{
					fileName:       "backup_wechat.zip",
					displayName:    disp + " (媒体数据)",
					expectedChunks: it.ZipTotalChunks,
					missingMsg:     "declared file or chunks not found",
				})
			}
		} else if it.PackageName == "com.tencent.mobileqq" {
			_, hasSingle := fileSizes["backup_qq.zip"]
			_, hasChunked := chunkGroups["backup_qq.zip"]
			if it.ZipTotalChunks > 0 || hasSingle || hasChunked {
				targets = append(targets, verifyTarget{
					fileName:       "backup_qq.zip",
					displayName:    disp + " (媒体数据)",
					expectedChunks: it.ZipTotalChunks,
					missingMsg:     "declared file or chunks not found",
				})
			}
		}
		if it.SplitFile != "" {
			targets = append(targets, verifyTarget{
				fileName:      it.SplitFile,
				displayName:   disp + " (分包 APK)",
				expectedBytes: it.SplitFileSize,
				missingMsg:    "split APK (.split) missing (app data .bak intact)",
			})
		}
	}

	report := VerifyReport{
		SnapshotPath: snapshotPath,
		CheckedAt:    time.Now().UTC().Format(time.RFC3339),
		Items:        make([]VerifyItemResult, 0, len(targets)),
	}

	for _, t := range targets {
		res := VerifyItemResult{
			FileName:      t.fileName,
			DisplayName:   t.displayName,
			ExpectedBytes: t.expectedBytes,
		}

		// Direct exact file match
		if sz, ok := fileSizes[t.fileName]; ok {
			res.Mode = "single"
			res.ChunkCount = 1
			res.ActualBytes = sz
			res.OK = t.expectedBytes <= 0 || sz == t.expectedBytes
			if !res.OK {
				res.Error = fmt.Sprintf("size mismatch: got %d want %d", sz, t.expectedBytes)
			} else if checkMD5 && t.md5 != "" {
				sum, err := streamMD5Files([]string{filepath.Join(snapshotPath, t.fileName)})
				if err != nil {
					res.OK = false
					res.Error = err.Error()
				} else {
					res.MD5 = sum
					if sum != t.md5 {
						res.OK = false
						res.Error = fmt.Sprintf("md5 mismatch: got %s want %s", sum, t.md5)
					}
				}
			}
		} else if chunks, ok := chunkGroups[t.fileName]; ok {
			res.Mode = "chunked"
			res.ChunkCount = len(chunks)
			var ordered []string
			var total int64
			gap := false
			for i := 0; i < len(chunks); i++ {
				fn, exists := chunks[i]
				if !exists {
					gap = true
					res.Error = fmt.Sprintf("missing chunk .%03d", i)
					break
				}
				total += fileSizes[fn]
				ordered = append(ordered, filepath.Join(snapshotPath, fn))
			}
			res.ActualBytes = total
			if gap {
				res.OK = false
			} else if t.expectedChunks > 0 && len(chunks) != t.expectedChunks {
				res.OK = false
				res.Error = fmt.Sprintf("chunk count mismatch: got %d want %d", len(chunks), t.expectedChunks)
			} else if t.expectedBytes > 0 && total != t.expectedBytes {
				res.OK = false
				res.Error = fmt.Sprintf("chunked size mismatch: got %d want %d", total, t.expectedBytes)
			} else {
				res.OK = true
				if checkMD5 && t.md5 != "" {
					sum, err := streamMD5Files(ordered)
					if err != nil {
						res.OK = false
						res.Error = err.Error()
					} else {
						res.MD5 = sum
						if sum != t.md5 {
							res.OK = false
							res.Error = fmt.Sprintf("chunked md5 mismatch: got %s want %s", sum, t.md5)
						}
					}
				}
			}
		} else {
			res.Mode = "missing"
			res.OK = false
			res.Error = t.missingMsg
		}

		report.TotalItems++
		report.TotalBytes += res.ActualBytes
		if res.OK {
			report.PassedItems++
		} else {
			report.FailedItems++
		}
		report.Items = append(report.Items, res)
	}

	if report.FailedItems == 0 {
		report.Status = "passed"
	} else if report.PassedItems > 0 {
		report.Status = "warning"
	} else {
		report.Status = "failed"
	}
	return report, nil
}

func streamMD5Files(paths []string) (string, error) {
	h := md5.New()
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(h, f)
		_ = f.Close()
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ResolveConfined joins relPath onto baseDir strictly preventing path traversal or symlink escapes.
func ResolveConfined(baseDir, relPath string) (string, error) {
	if strings.ContainsRune(relPath, '\x00') || strings.ContainsRune(relPath, '\\') {
		return "", errors.New("invalid path characters")
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	cleaned := filepath.Clean("/" + relPath)
	target := filepath.Join(absBase, strings.TrimPrefix(cleaned, "/"))
	rel, err := filepath.Rel(absBase, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", errors.New("path escapes root directory")
	}
	if realBase, err := filepath.EvalSymlinks(absBase); err == nil {
		sep := string(os.PathSeparator)
		if rel != "." {
			cur := absBase
			for _, seg := range strings.Split(rel, sep) {
				cur = filepath.Join(cur, seg)
				fi, lerr := os.Lstat(cur)
				if errors.Is(lerr, os.ErrNotExist) {
					break
				}
				if lerr != nil {
					return "", lerr
				}
				if fi.Mode()&os.ModeSymlink != 0 {
					realCur, eerr := filepath.EvalSymlinks(cur)
					if eerr != nil {
						return "", errors.New("symlink escapes or is invalid")
					}
					rrel, rerr := filepath.Rel(realBase, realCur)
					if rerr != nil || rrel == ".." || strings.HasPrefix(rrel, ".."+sep) {
						return "", errors.New("symlink escapes root directory")
					}
				}
			}
		}
		if realTarget, err := filepath.EvalSymlinks(target); err == nil {
			rrel, rerr := filepath.Rel(realBase, realTarget)
			if rerr != nil || rrel == ".." || strings.HasPrefix(rrel, ".."+sep) {
				return "", errors.New("symlink escapes root directory")
			}
		}
	}
	return target, nil
}

func ListDir(baseDir, relPath string) ([]FileEntry, error) {
	target, err := ResolveConfined(baseDir, relPath)
	if err != nil {
		return nil, err
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	baseRel, err := filepath.Rel(absBase, target)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		childRel := e.Name()
		if baseRel != "." && baseRel != "" {
			childRel = filepath.ToSlash(filepath.Join(baseRel, e.Name()))
		}
		out = append(out, FileEntry{
			Name:    e.Name(),
			RelPath: childRel,
			IsDir:   e.IsDir(),
			Size:    info.Size(),
			ModTime: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// StreamZIP streams a file or directory directly into an HTTP response as a ZIP archive without temp files.
func StreamZIP(w http.ResponseWriter, baseDir, relPath, zipName string) error {
	target, err := ResolveConfined(baseDir, relPath)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if zipName == "" {
		zipName = filepath.Base(target) + ".zip"
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(zipName)))

	zw := zip.NewWriter(w)
	defer zw.Close()

	if !info.IsDir() {
		return addFileToZip(zw, target, filepath.Base(target))
	}

	return filepath.WalkDir(target, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(target, p)
		if err != nil {
			return nil
		}
		return addFileToZip(zw, p, filepath.ToSlash(rel))
	})
}

func addFileToZip(zw *zip.Writer, filePath, archiveName string) error {
	fi, err := os.Stat(filePath)
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	hdr.Name = archiveName
	hdr.Method = zip.Store // Avoid wasting NAS CPU compressing already-compressed backups/media
	writer, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(writer, f)
	return err
}

// CollectAppFiles resolves all files belonging to a descriptor item (single or chunked .bak, media zip, and .split APK).
func CollectAppFiles(snapshotPath string, item DescriptorItem) (files []string, hasChunks bool, err error) {
	entries, err := os.ReadDir(snapshotPath)
	if err != nil {
		return nil, false, err
	}
	fileSet := make(map[string]bool)
	chunkGroups := make(map[string]map[int]string)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		fileSet[name] = true
		if m := chunkSuffixRe.FindStringSubmatch(name); m != nil {
			base := m[1]
			idx, _ := strconv.Atoi(m[2])
			if chunkGroups[base] == nil {
				chunkGroups[base] = make(map[int]string)
			}
			chunkGroups[base][idx] = name
		}
	}

	collectTarget := func(baseName string) (bool, error) {
		if baseName == "" {
			return false, nil
		}
		if fileSet[baseName] {
			files = append(files, filepath.Join(snapshotPath, baseName))
			return true, nil
		}
		if chunks, ok := chunkGroups[baseName]; ok && len(chunks) > 0 {
			for i := 0; i < len(chunks); i++ {
				fn, exists := chunks[i]
				if !exists {
					return false, fmt.Errorf("missing chunk %s.%03d", baseName, i)
				}
				files = append(files, filepath.Join(snapshotPath, fn))
			}
			hasChunks = true
			return true, nil
		}
		return false, nil
	}

	if _, err := collectTarget(item.FileName); err != nil {
		return nil, false, err
	}
	if item.PackageName == "com.tencent.mm" {
		if _, err := collectTarget("backup_wechat.zip"); err != nil {
			return nil, false, err
		}
	} else if item.PackageName == "com.tencent.mobileqq" {
		if _, err := collectTarget("backup_qq.zip"); err != nil {
			return nil, false, err
		}
	}
	if item.SplitFile != "" && fileSet[item.SplitFile] {
		files = append(files, filepath.Join(snapshotPath, item.SplitFile))
	}
	if len(files) == 0 {
		return nil, false, os.ErrNotExist
	}
	return files, hasChunks, nil
}

// StreamFilesZIP streams an explicit list of files into a STORE-mode ZIP HTTP response.
func StreamFilesZIP(w http.ResponseWriter, files []string, zipName string) error {
	if len(files) == 0 {
		return os.ErrNotExist
	}
	if zipName == "" {
		zipName = "export.zip"
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(zipName)))

	zw := zip.NewWriter(w)
	defer zw.Close()
	for _, f := range files {
		if err := addFileToZip(zw, f, filepath.Base(f)); err != nil {
			return err
		}
	}
	return nil
}

// StreamMergedFile concatenates chunked backup files (.000, .001, ...) on the fly with exact Content-Length and zero temp disk.
func StreamMergedFile(w http.ResponseWriter, snapshotPath, baseName string, writeBody bool) error {
	if baseName == "" || strings.ContainsRune(baseName, '\x00') ||
		strings.ContainsAny(baseName, `/\`) || baseName == "." || baseName == ".." {
		return errors.New("invalid base file name")
	}

	singlePath, err := ResolveConfined(snapshotPath, baseName)
	if err != nil {
		return err
	}
	if info, err := os.Stat(singlePath); err == nil && !info.IsDir() {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(baseName)))
		w.Header().Set("X-HyperVault-Chunks", "1")
		if !writeBody {
			w.WriteHeader(http.StatusOK)
			return nil
		}
		f, err := os.Open(singlePath)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	}

	entries, err := os.ReadDir(snapshotPath)
	if err != nil {
		return err
	}
	chunks := make(map[int]string)
	sizes := make(map[int]int64)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := chunkSuffixRe.FindStringSubmatch(e.Name())
		if m == nil || m[1] != baseName {
			continue
		}
		idx, _ := strconv.Atoi(m[2])
		fi, err := e.Info()
		if err != nil {
			return err
		}
		chunks[idx] = filepath.Join(snapshotPath, e.Name())
		sizes[idx] = fi.Size()
	}
	if len(chunks) == 0 {
		return os.ErrNotExist
	}

	var total int64
	ordered := make([]string, 0, len(chunks))
	for i := 0; i < len(chunks); i++ {
		p, ok := chunks[i]
		if !ok {
			return fmt.Errorf("missing chunk %s.%03d", baseName, i)
		}
		ordered = append(ordered, p)
		total += sizes[i]
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(baseName)))
	w.Header().Set("X-HyperVault-Chunks", strconv.Itoa(len(ordered)))
	if !writeBody {
		w.WriteHeader(http.StatusOK)
		return nil
	}
	for _, p := range ordered {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, f)
		_ = f.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}
