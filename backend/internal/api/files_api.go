package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tetagoddy/hypervault/internal/accounts"
	"github.com/tetagoddy/hypervault/internal/backup"
	"github.com/tetagoddy/hypervault/internal/trash"
)

func isReservedUploadTempName(name string) bool {
	return strings.HasPrefix(name, ".hv-upload-") && strings.HasSuffix(name, ".tmp")
}

func validateSingleSegmentName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || name == "." || name == ".." ||
		strings.ContainsRune(name, '\x00') || strings.ContainsAny(name, `/\`) {
		return "", errors.New("名称无效，不能包含路径分隔符或 ..")
	}
	if isReservedUploadTempName(name) {
		return "", errors.New("名称为系统保留临时文件名")
	}
	if len([]rune(name)) > 200 {
		return "", errors.New("名称过长")
	}
	return name, nil
}

func cleanRelPath(rel string) string {
	cleaned := strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+strings.TrimSpace(rel))), "/")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func isRootRelPath(rel string) bool {
	return cleanRelPath(rel) == ""
}

const protectedDeviceMsg = "系统备份保护目录不可在文件空间操作，请前往「备份快照」管理"

func isProtectedDevicePath(rel string) bool {
	return isProtectedPath(rel, false)
}

func isProtectedPath(rel string, isFlatStorage bool) bool {
	cleaned := cleanRelPath(rel)
	if cleaned == "" {
		return false
	}
	first := strings.SplitN(cleaned, "/", 2)[0]
	if strings.HasPrefix(first, ".") {
		return true
	}
	if isFlatStorage && strings.EqualFold(first, "backups") {
		return true
	}
	return false
}

func resolveDeepestRealRel(absRoot, realRoot, target string) (string, bool) {
	cur := filepath.Clean(target)
	rootClean := filepath.Clean(absRoot)
	var suffix []string
	for {
		realCur, err := filepath.EvalSymlinks(cur)
		if err == nil {
			rel, rerr := filepath.Rel(realRoot, realCur)
			if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				return "", false
			}
			parts := make([]string, 0, len(suffix)+1)
			if rel != "." && rel != "" {
				parts = append(parts, filepath.ToSlash(rel))
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				parts = append(parts, suffix[i])
			}
			return strings.Join(parts, "/"), true
		}
		if !errors.Is(err, os.ErrNotExist) || cur == rootClean {
			return "", false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

func resolveDriveTarget(rootDir string, isDeviceRoot bool, rel string) (target, canonRel string, status int, err error) {
	return resolveDriveTargetEx(rootDir, isDeviceRoot, false, rel)
}

func resolveDriveTargetEx(rootDir string, isDeviceRoot, isFlatStorage bool, rel string) (target, canonRel string, status int, err error) {
	target, err = backup.ResolveConfined(rootDir, rel)
	if err != nil {
		return "", "", http.StatusBadRequest, err
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", "", http.StatusInternalServerError, err
	}
	relFromRoot, err := filepath.Rel(absRoot, target)
	if err != nil {
		return "", "", http.StatusBadRequest, err
	}
	if relFromRoot != "." {
		canonRel = filepath.ToSlash(relFromRoot)
	}
	if isDeviceRoot || isFlatStorage {
		if isProtectedPath(canonRel, isFlatStorage) {
			return "", "", http.StatusForbidden, errors.New(protectedDeviceMsg)
		}
		if realRoot, rerr := filepath.EvalSymlinks(absRoot); rerr == nil {
			if realRel, ok := resolveDeepestRealRel(absRoot, realRoot, target); ok && isProtectedPath(realRel, isFlatStorage) {
				return "", "", http.StatusForbidden, errors.New(protectedDeviceMsg)
			}
		}
	}
	return target, canonRel, http.StatusOK, nil
}

func hasVisibleEntries(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		return true
	}
	return false
}

func (s *Server) resolveDriveRoot(rootID string) (dir string, isDeviceRoot bool, err error) {
	d, isDev, _, err := s.resolveDriveRootEx(rootID)
	return d, isDev, err
}

func (s *Server) resolveDriveRootEx(rootID string) (dir string, isDeviceRoot bool, isFlatStorage bool, err error) {
	if rootID == "shared" {
		if !s.cfg.SharedDirAvailable() {
			return "", false, false, errors.New("未挂载宿主机共享目录")
		}
		return s.cfg.SharedDir, false, false, nil
	}
	if strings.HasPrefix(rootID, "storage:") {
		acctID := strings.TrimPrefix(rootID, "storage:")
		if acctID == "" {
			return "", false, false, errors.New("accountId 不能为空")
		}
		d, err := s.accounts.AccountBackupDir(acctID)
		if err != nil {
			return "", false, false, err
		}
		return d, true, true, nil
	}
	if strings.HasPrefix(rootID, "files:") {
		acctID := strings.TrimPrefix(rootID, "files:")
		if acctID == "" {
			return "", false, false, errors.New("accountId 不能为空")
		}
		d, err := s.accounts.AccountFilesDir(acctID)
		return d, false, false, err
	}
	if strings.HasPrefix(rootID, "device:") {
		rest := strings.TrimPrefix(rootID, "device:")
		parts := strings.SplitN(rest, ":", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" {
			return "", false, false, errors.New("无效的设备文件空间 rootId")
		}
		acctID := parts[0]
		devDir, err := validateSingleSegmentName(parts[1])
		if err != nil || strings.HasPrefix(devDir, ".") {
			return "", false, false, errors.New("无效的设备目录名")
		}
		acctDir, err := s.accounts.AccountBackupDir(acctID)
		if err != nil {
			return "", false, false, err
		}
		devicesBase := filepath.Join(acctDir, "backups", backup.DevicesSubdir(acctDir))
		target, err := backup.ResolveConfined(devicesBase, devDir)
		if err != nil {
			return "", false, false, err
		}
		fi, err := os.Stat(target)
		if err != nil || !fi.IsDir() {
			return "", false, false, errors.New("设备智能存储目录不存在")
		}
		return target, true, false, nil
	}
	return "", false, false, errors.New("无效的文件空间 rootId")
}

func (s *Server) driveTrashContext(rootID string) (acctID, acctDir, label string, ok bool) {
	if strings.HasPrefix(rootID, "storage:") {
		id := strings.TrimPrefix(rootID, "storage:")
		dir, err := s.accounts.AccountBackupDir(id)
		if err != nil {
			return "", "", "", false
		}
		lbl := "智能存储"
		if v, err := s.accounts.Get(id); err == nil && v.Label != "" {
			lbl = v.Label
		}
		return id, dir, lbl, true
	}
	if strings.HasPrefix(rootID, "files:") {
		id := strings.TrimPrefix(rootID, "files:")
		dir, err := s.accounts.AccountBackupDir(id)
		if err != nil {
			return "", "", "", false
		}
		lbl := "独立 Files"
		if v, err := s.accounts.Get(id); err == nil && v.Label != "" {
			lbl = v.Label
		}
		return id, dir, lbl, true
	}
	if strings.HasPrefix(rootID, "device:") {
		rest := strings.TrimPrefix(rootID, "device:")
		parts := strings.SplitN(rest, ":", 2)
		if len(parts) != 2 {
			return "", "", "", false
		}
		id := parts[0]
		dir, err := s.accounts.AccountBackupDir(id)
		if err != nil {
			return "", "", "", false
		}
		devName, _ := backup.SplitDeviceDirName(parts[1])
		return id, dir, devName, true
	}
	return "", "", "", false
}

func (s *Server) handleStorageBrowse(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	target, canonRel, status, err := resolveDriveTargetEx(s.cfg.BackupDir, false, false, rel)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	fi, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "目录不存在"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !fi.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标不是目录"})
		return
	}
	dirEntries, err := os.ReadDir(target)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	accts := s.accounts.List()
	type browseItem struct {
		Name               string `json:"name"`
		RelPath            string `json:"relPath"`
		IsSystemBackup     bool   `json:"isSystemBackup,omitempty"`
		UsedByAccountID    string `json:"usedByAccountId,omitempty"`
		UsedByAccountLabel string `json:"usedByAccountLabel,omitempty"`
	}
	out := make([]browseItem, 0, len(dirEntries))
	for _, e := range dirEntries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		childRel := e.Name()
		if canonRel != "" {
			childRel = filepath.ToSlash(filepath.Join(canonRel, e.Name()))
		}
		item := browseItem{
			Name:           e.Name(),
			RelPath:        childRel,
			IsSystemBackup: canonRel == "" && strings.EqualFold(e.Name(), "backups"),
		}
		for _, a := range accts {
			if strings.EqualFold(a.StorageDirName, childRel) {
				item.UsedByAccountID = a.ID
				item.UsedByAccountLabel = a.Label
				break
			}
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	rootUsedBy := ""
	for _, a := range accts {
		if a.StorageDirName == "." {
			rootUsedBy = a.Label
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"storageRoot": s.cfg.BackupDir,
		"currentPath": canonRel,
		"rootUsedBy":  rootUsedBy,
		"entries":     out,
	})
}

func (s *Server) handleStorageMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	name, err := validateSingleSegmentName(req.Name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if strings.HasPrefix(name, ".") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目录名不能以点开头"})
		return
	}
	parentDir, canonRel, status, err := resolveDriveTargetEx(s.cfg.BackupDir, false, false, req.Path)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if canonRel == "" && strings.EqualFold(name, "backups") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "backups 为系统备份保留目录名"})
		return
	}
	pfi, err := os.Stat(parentDir)
	if err != nil || !pfi.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "父目录不存在或不是目录"})
		return
	}
	full := filepath.Join(parentDir, name)
	if err := os.Mkdir(full, 0o775); err != nil {
		if os.IsExist(err) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "同名目录已存在"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	relPath := name
	if canonRel != "" {
		relPath = filepath.ToSlash(filepath.Join(canonRel, name))
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "name": name, "relPath": relPath})
}

func (s *Server) handleExportApp(w http.ResponseWriter, r *http.Request) {
	acctID := r.URL.Query().Get("accountId")
	rel := r.URL.Query().Get("path")
	fileName := strings.TrimSpace(r.URL.Query().Get("fileName"))
	if fileName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing fileName"})
		return
	}
	_, full, err := s.resolveSnapshotPath(acctID, rel)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	item := backup.DescriptorItem{Name: fileName, FileName: fileName}
	if desc, err := backup.ParseDescriptor(filepath.Join(full, "descript.xml")); err == nil {
		for _, it := range desc.Items {
			if it.FileName == fileName || (it.PackageName != "" && it.PackageName == fileName) {
				item = it
				break
			}
		}
	}

	files, _, err := backup.CollectAppFiles(full, item)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到对应的备份文件"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	zipBase := strings.TrimSuffix(item.FileName, filepath.Ext(item.FileName))
	if item.Name != "" {
		zipBase = strings.ReplaceAll(item.Name, "/", "_")
	}
	if err := backup.StreamFilesZIP(w, files, zipBase+".zip"); err != nil {
		s.diag.Error("backup", acctID, "StreamFilesZIP failed", map[string]any{"error": err.Error(), "fileName": fileName})
	}
}

func (s *Server) handleMergeStream(w http.ResponseWriter, r *http.Request) {
	acctID := r.URL.Query().Get("accountId")
	rel := r.URL.Query().Get("path")
	baseName := strings.TrimSpace(r.URL.Query().Get("baseName"))
	if baseName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing baseName"})
		return
	}
	_, full, err := s.resolveSnapshotPath(acctID, rel)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := backup.StreamMergedFile(w, full, baseName, r.Method != http.MethodHead); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到目标文件或分片"})
			return
		}
		if strings.Contains(err.Error(), "invalid base file name") || strings.Contains(err.Error(), "missing chunk") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		s.diag.Error("backup", acctID, "StreamMergedFile failed", map[string]any{"error": err.Error(), "baseName": baseName})
	}
}

func (s *Server) handleDriveRoots(w http.ResponseWriter, _ *http.Request) {
	type driveRoot struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Kind           string `json:"kind"` // device | account | shared
		PhoneSynced    bool   `json:"phoneSynced"`
		AccountID      string `json:"accountId,omitempty"`
		DeviceDir      string `json:"deviceDir,omitempty"`
		DeviceName     string `json:"deviceName,omitempty"`
		StorageDirName string `json:"storageDirName,omitempty"`
		NASPath        string `json:"nasPath,omitempty"`
		SMBHint        string `json:"smbHint"`
		TotalBytes     uint64 `json:"totalBytes"`
		FreeBytes      uint64 `json:"freeBytes"`
	}

	accts := s.accounts.List()
	roots := make([]driveRoot, 0, len(accts)+2)
	smbPortForShared := s.cfg.SMBPortBase
	for i, a := range accts {
		if i == 0 && a.SMBPort > 0 {
			smbPortForShared = a.SMBPort
		}
		acctDir, err := s.accounts.AccountBackupDir(a.ID)
		if err != nil {
			continue
		}

		// Surface either legacy per-device folders (backups/devices/<dev>) or the clean flat storage root (storage:<acctID>)
		devSubdir := backup.DevicesSubdir(acctDir)
		devicesDir := filepath.Join(acctDir, "backups", devSubdir)
		devEntries, _ := os.ReadDir(devicesDir)
		var devNames []string
		for _, e := range devEntries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				devNames = append(devNames, e.Name())
			}
		}
		sort.Strings(devNames)
		if len(devNames) > 0 {
			for _, devDir := range devNames {
				devFull := filepath.Join(devicesDir, devDir)
				devName, _ := backup.SplitDeviceDirName(devDir)
				label := devName + " · 智能存储"
				if len(accts) > 1 {
					label = fmt.Sprintf("%s (%s)", devName, a.Label)
				}
				total, free := diskUsage(devFull)
				roots = append(roots, driveRoot{
					ID:             "device:" + a.ID + ":" + devDir,
					Name:           label,
					Kind:           "device",
					PhoneSynced:    true,
					AccountID:      a.ID,
					DeviceDir:      devDir,
					DeviceName:     devName,
					StorageDirName: a.StorageDirName,
					NASPath:        filepath.ToSlash(filepath.Join(a.StorageDirName, "backups", devSubdir, devDir)),
					SMBHint:        fmt.Sprintf("smb://%s:%d/XiaomiStorage/backups/%s/%s", s.cfg.HostIP, a.SMBPort, devSubdir, devDir),
					TotalBytes:     total,
					FreeBytes:      free,
				})
			}
			legacyFilesDir := filepath.Join(acctDir, "Files")
			if hasVisibleEntries(legacyFilesDir) {
				filesDir, err := s.accounts.AccountFilesDir(a.ID)
				if err == nil {
					total, free := diskUsage(filesDir)
					roots = append(roots, driveRoot{
						ID:             "files:" + a.ID,
						Name:           a.Label + " · 独立 Files",
						Kind:           "account",
						PhoneSynced:    false,
						AccountID:      a.ID,
						StorageDirName: a.StorageDirName,
						NASPath:        filepath.ToSlash(filepath.Join(a.StorageDirName, "Files")),
						SMBHint:        fmt.Sprintf("smb://%s:%d/XiaomiStorage/Files", s.cfg.HostIP, a.SMBPort),
						TotalBytes:     total,
						FreeBytes:      free,
					})
				}
			}
		} else {
			total, free := diskUsage(acctDir)
			nasDisp := s.cfg.BackupDir
			if a.StorageDirName != "." && a.StorageDirName != "" {
				nasDisp = filepath.ToSlash(filepath.Join(s.cfg.BackupDir, a.StorageDirName))
			}
			label := "智能存储"
			if len(accts) > 1 {
				label = a.Label + " · 智能存储"
			}
			roots = append(roots, driveRoot{
				ID:             "storage:" + a.ID,
				Name:           label,
				Kind:           "device",
				PhoneSynced:    true,
				AccountID:      a.ID,
				StorageDirName: a.StorageDirName,
				NASPath:        nasDisp,
				SMBHint:        fmt.Sprintf("smb://%s:%d/XiaomiStorage", s.cfg.HostIP, a.SMBPort),
				TotalBytes:     total,
				FreeBytes:      free,
			})
		}
	}

	sharedAvail := s.cfg.SharedDirAvailable()
	if sharedAvail {
		total, free := diskUsage(s.cfg.SharedDir)
		roots = append(roots, driveRoot{
			ID:          "shared",
			Name:        "宿主机共享文件夹",
			Kind:        "shared",
			PhoneSynced: false,
			NASPath:     s.cfg.SharedDir,
			SMBHint:     fmt.Sprintf("smb://%s:%d/Shared", s.cfg.HostIP, smbPortForShared),
			TotalBytes:  total,
			FreeBytes:   free,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"roots":           roots,
		"sharedAvailable": sharedAvail,
		"sharedDir":       s.cfg.SharedDir,
	})
}

func (s *Server) handleDriveList(w http.ResponseWriter, r *http.Request) {
	rootID := r.URL.Query().Get("rootId")
	rel := r.URL.Query().Get("path")
	rootDir, isDeviceRoot, isFlatStorage, err := s.resolveDriveRootEx(rootID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	target, canonRel, status, err := resolveDriveTargetEx(rootDir, isDeviceRoot, isFlatStorage, rel)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	fi, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "目录不存在"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !fi.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标不是目录"})
		return
	}
	entries, err := backup.ListDir(rootDir, canonRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "目录不存在"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	atRoot := canonRel == ""
	hasSystemBackups := false
	filtered := make([]backup.FileEntry, 0, len(entries))
	for _, e := range entries {
		if isReservedUploadTempName(e.Name) {
			continue
		}
		if isDeviceRoot && atRoot && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if isFlatStorage && atRoot && strings.EqualFold(e.Name, "backups") {
			hasSystemBackups = true
			continue
		}
		filtered = append(filtered, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": filtered, "hasSystemBackups": hasSystemBackups})
}

func (s *Server) handleDriveMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RootID string `json:"rootId"`
		Path   string `json:"path"`
		Name   string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	name, err := validateSingleSegmentName(req.Name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	rootDir, isDeviceRoot, isFlatStorage, err := s.resolveDriveRootEx(req.RootID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	parentDir, canonRel, status, err := resolveDriveTargetEx(rootDir, isDeviceRoot, isFlatStorage, req.Path)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if (isDeviceRoot || isFlatStorage) && canonRel == "" && isProtectedPath(name, isFlatStorage) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": protectedDeviceMsg})
		return
	}
	pfi, err := os.Stat(parentDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "父目录不存在"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !pfi.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标路径不是目录"})
		return
	}
	target := filepath.Join(parentDir, name)
	if err := os.Mkdir(target, 0o775); err != nil {
		if os.IsExist(err) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "同名文件或文件夹已存在"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "name": name})
}

func randomTempSuffix() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) handleDriveUpload(w http.ResponseWriter, r *http.Request) {
	rootID := r.URL.Query().Get("rootId")
	relPath := r.URL.Query().Get("path")

	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "需要 multipart/form-data 上传请求"})
		return
	}

	type uploadedItem struct {
		Name    string `json:"name"`
		Size    int64  `json:"size"`
		RelPath string `json:"relPath"`
	}
	var uploaded []uploadedItem

	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "读取上传流失败: " + err.Error()})
			return
		}
		formName := part.FormName()
		rawFileName := part.FileName()
		if rawFileName == "" {
			data, _ := io.ReadAll(io.LimitReader(part, 4096))
			_ = part.Close()
			if formName == "rootId" && rootID == "" {
				rootID = strings.TrimSpace(string(data))
			} else if formName == "path" && relPath == "" {
				relPath = strings.TrimSpace(string(data))
			}
			continue
		}

		rootDir, isDeviceRoot, isFlatStorage, err := s.resolveDriveRootEx(rootID)
		if err != nil {
			_ = part.Close()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		destDir, canonRel, status, err := resolveDriveTargetEx(rootDir, isDeviceRoot, isFlatStorage, relPath)
		if err != nil {
			_ = part.Close()
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		safeName, err := validateSingleSegmentName(filepath.Base(strings.ReplaceAll(rawFileName, `\`, "/")))
		if err != nil {
			_ = part.Close()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if (isDeviceRoot || isFlatStorage) && canonRel == "" && isProtectedPath(safeName, isFlatStorage) {
			_ = part.Close()
			writeJSON(w, http.StatusForbidden, map[string]string{"error": protectedDeviceMsg})
			return
		}
		if fi, statErr := os.Stat(destDir); statErr == nil && !fi.IsDir() {
			_ = part.Close()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标路径是文件而非目录"})
			return
		}
		if err := os.MkdirAll(destDir, 0o775); err != nil {
			_ = part.Close()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		tmpPath := filepath.Join(destDir, ".hv-upload-"+randomTempSuffix()+".tmp")
		tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o664)
		if err != nil {
			_ = part.Close()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		written, copyErr := io.Copy(tmpFile, part)
		closeErr := tmpFile.Close()
		_ = part.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tmpPath)
			errMsg := ""
			if copyErr != nil {
				errMsg = copyErr.Error()
			} else {
				errMsg = closeErr.Error()
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "写入上传文件失败: " + errMsg})
			return
		}

		finalPath := filepath.Join(destDir, safeName)
		if fi, statErr := os.Lstat(finalPath); statErr == nil {
			if fi.IsDir() {
				_ = os.Remove(tmpPath)
				writeJSON(w, http.StatusConflict, map[string]string{"error": "存在同名文件夹，无法覆盖"})
				return
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				_ = os.Remove(tmpPath)
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "不支持覆盖符号链接"})
				return
			}
		}
		if err := os.Rename(tmpPath, finalPath); err != nil {
			_ = os.Remove(tmpPath)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		childRel := safeName
		if canonRel != "" {
			childRel = filepath.ToSlash(filepath.Join(canonRel, safeName))
		}
		uploaded = append(uploaded, uploadedItem{Name: safeName, Size: written, RelPath: childRel})
	}

	if len(uploaded) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未收到任何文件"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "uploaded": uploaded})
}

func (s *Server) handleDriveRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RootID  string `json:"rootId"`
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	if isRootRelPath(req.Path) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能重命名根目录"})
		return
	}
	newName, err := validateSingleSegmentName(req.NewName)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	rootDir, isDeviceRoot, isFlatStorage, err := s.resolveDriveRootEx(req.RootID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	oldPath, canonRel, status, err := resolveDriveTargetEx(rootDir, isDeviceRoot, isFlatStorage, req.Path)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if canonRel == "" || filepath.Clean(oldPath) == filepath.Clean(absRoot) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能重命名根目录"})
		return
	}
	if (isDeviceRoot || isFlatStorage) && filepath.Clean(filepath.Dir(oldPath)) == filepath.Clean(absRoot) && isProtectedPath(newName, isFlatStorage) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": protectedDeviceMsg})
		return
	}
	if _, err := os.Lstat(oldPath); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "目标不存在"})
		return
	}
	newPath := filepath.Join(filepath.Dir(oldPath), newName)
	if oldPath != newPath {
		if _, err := os.Lstat(newPath); err == nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "目标名称已存在"})
			return
		}
		if err := os.Rename(oldPath, newPath); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": newName})
}

func (s *Server) handleDriveDelete(w http.ResponseWriter, r *http.Request) {
	rootID := r.URL.Query().Get("rootId")
	rel := r.URL.Query().Get("path")
	permanent := r.URL.Query().Get("permanent") == "true"
	if isRootRelPath(rel) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能删除根目录"})
		return
	}
	rootDir, isDeviceRoot, isFlatStorage, err := s.resolveDriveRootEx(rootID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	target, canonRel, status, err := resolveDriveTargetEx(rootDir, isDeviceRoot, isFlatStorage, rel)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if canonRel == "" || filepath.Clean(target) == filepath.Clean(absRoot) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能删除根目录"})
		return
	}
	if _, err := os.Lstat(target); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "目标不存在"})
		return
	}
	if !permanent {
		if acctID, acctDir, label, ok := s.driveTrashContext(rootID); ok {
			item, terr := trash.MoveItemToTrash(acctID, acctDir, "drive", "web", label, filepath.Base(target), canonRel, target)
			if terr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": terr.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "trashed": true, "trashId": item.ID, "accountId": acctID})
			return
		}
	}
	if err := os.RemoveAll(target); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "trashed": false})
}

func (s *Server) handleDriveBatchDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RootID    string   `json:"rootId"`
		Paths     []string `json:"paths"`
		Permanent bool     `json:"permanent"`
	}
	if err := readJSON(r, &req); err != nil || len(req.Paths) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请选择要删除的文件或文件夹"})
		return
	}
	rootDir, isDeviceRoot, isFlatStorage, err := s.resolveDriveRootEx(req.RootID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	acctID, acctDir, label, canTrash := s.driveTrashContext(req.RootID)
	type trashedRef struct {
		TrashID   string `json:"trashId"`
		AccountID string `json:"accountId"`
		Name      string `json:"name"`
	}
	deleted := 0
	var trashedItems []trashedRef
	var errs []string
	for _, p := range req.Paths {
		if isRootRelPath(p) {
			errs = append(errs, "不能删除根目录")
			continue
		}
		target, canonRel, _, rerr := resolveDriveTargetEx(rootDir, isDeviceRoot, isFlatStorage, p)
		if rerr != nil {
			errs = append(errs, fmt.Sprintf("%s: %s", p, rerr.Error()))
			continue
		}
		if canonRel == "" || filepath.Clean(target) == filepath.Clean(absRoot) {
			errs = append(errs, "不能删除根目录")
			continue
		}
		if _, serr := os.Lstat(target); serr != nil {
			errs = append(errs, fmt.Sprintf("%s: 不存在", p))
			continue
		}
		if !req.Permanent && canTrash {
			it, terr := trash.MoveItemToTrash(acctID, acctDir, "drive", "web", label, filepath.Base(target), canonRel, target)
			if terr != nil {
				errs = append(errs, fmt.Sprintf("%s: %s", p, terr.Error()))
				continue
			}
			trashedItems = append(trashedItems, trashedRef{TrashID: it.ID, AccountID: acctID, Name: it.SnapshotName})
			deleted++
			continue
		}
		if rerr := os.RemoveAll(target); rerr != nil {
			errs = append(errs, fmt.Sprintf("%s: %s", p, rerr.Error()))
			continue
		}
		deleted++
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           deleted > 0 || len(errs) == 0,
		"deleted":      deleted,
		"trashed":      !req.Permanent && canTrash,
		"trashedItems": trashedItems,
		"errors":       errs,
	})
}

func (s *Server) handleDriveDownload(w http.ResponseWriter, r *http.Request) {
	rootID := r.URL.Query().Get("rootId")
	rel := r.URL.Query().Get("path")
	rootDir, isDeviceRoot, isFlatStorage, err := s.resolveDriveRootEx(rootID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	target, canonRel, status, err := resolveDriveTargetEx(rootDir, isDeviceRoot, isFlatStorage, rel)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if isDeviceRoot && canonRel == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不支持直接打包整个设备根目录，请选择具体文件夹下载"})
		return
	}
	info, err := os.Stat(target)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "文件不存在"})
		return
	}
	if info.IsDir() {
		if err := backup.StreamZIP(w, rootDir, canonRel, ""); err != nil {
			s.diag.Error("drive", "", "Drive StreamZIP failed", map[string]any{"error": err.Error()})
		}
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(filepath.Base(target))))
	http.ServeFile(w, r, target)
}

func (s *Server) handleDrivePreview(w http.ResponseWriter, r *http.Request) {
	rootID := r.URL.Query().Get("rootId")
	rel := r.URL.Query().Get("path")
	rootDir, isDeviceRoot, isFlatStorage, err := s.resolveDriveRootEx(rootID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	full, _, status, err := resolveDriveTargetEx(rootDir, isDeviceRoot, isFlatStorage, rel)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "file not found"})
		return
	}
	ext := strings.ToLower(filepath.Ext(full))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=60")

	switch ext {
	case ".pdf":
		if info.Size() > 50*1024*1024 {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "PDF 超过 50 MB 预览限制，请直接下载查看"})
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename*=UTF-8''%s", url.PathEscape(filepath.Base(full))))
		http.ServeFile(w, r, full)
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		if info.Size() > 25*1024*1024 {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "图片超过 25 MB 预览限制，请直接下载查看"})
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; sandbox")
		mimeType := "image/jpeg"
		switch ext {
		case ".png":
			mimeType = "image/png"
		case ".webp":
			mimeType = "image/webp"
		case ".gif":
			mimeType = "image/gif"
		}
		w.Header().Set("Content-Type", mimeType)
		http.ServeFile(w, r, full)
	case ".xml", ".txt", ".json", ".log", ".md", ".ini", ".cfg", ".csv", ".yaml", ".yml", ".sh", ".py", ".go", ".ts", ".js", ".css", ".html":
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		f, err := os.Open(full)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		defer f.Close()
		const maxTextBytes = 512 * 1024
		buf, err := io.ReadAll(io.LimitReader(f, maxTextBytes+1))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if len(buf) > maxTextBytes {
			buf = buf[:maxTextBytes]
			w.Header().Set("X-Preview-Truncated", "true")
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(buf)
	default:
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "该文件类型不支持在线预览，请下载后查看"})
	}
}

func isInvalidAccountInput(err error) bool {
	return errors.Is(err, accounts.ErrInvalidInput)
}
