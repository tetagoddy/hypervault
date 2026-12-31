package api

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tetagoddy/hypervault/internal/accounts"
	"github.com/tetagoddy/hypervault/internal/auth"
	"github.com/tetagoddy/hypervault/internal/backup"
	"github.com/tetagoddy/hypervault/internal/config"
	"github.com/tetagoddy/hypervault/internal/diag"
	"github.com/tetagoddy/hypervault/internal/fuseview"
	"github.com/tetagoddy/hypervault/internal/notify"
	"github.com/tetagoddy/hypervault/internal/retention"
	"github.com/tetagoddy/hypervault/internal/trash"
	"github.com/tetagoddy/hypervault/internal/webui"
)

type Server struct {
	cfg      *config.Config
	diag     *diag.Hub
	auth     *auth.Service
	accounts *accounts.Manager
	fuse     *fuseview.Manager
	meta     *backup.MetaStore
	staticFS fs.FS
}

func NewServer(cfg *config.Config, hub *diag.Hub, authSvc *auth.Service, acctMgr *accounts.Manager, fuseMgr *fuseview.Manager, metaStore *backup.MetaStore) (*Server, error) {
	sub, err := webui.DistFS()
	if err != nil {
		return nil, err
	}
	if metaStore == nil {
		metaStore, err = backup.NewMetaStore(cfg.DataDir)
		if err != nil {
			return nil, err
		}
	}
	return &Server{
		cfg:      cfg,
		diag:     hub,
		auth:     authSvc,
		accounts: acctMgr,
		fuse:     fuseMgr,
		meta:     metaStore,
		staticFS: sub,
	}, nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dst)
}

func (s *Server) isAuthActive() bool {
	st := s.cfg.GetSettings()
	if st.AuthRequired && st.PasswordHash != "" {
		return true
	}
	return s.cfg.EnvWebPass != ""
}

func (s *Server) verifyCreds(user, password string) bool {
	st := s.cfg.GetSettings()
	if st.PasswordHash != "" {
		wantUser := st.WebUser
		if wantUser == "" {
			wantUser = "admin"
		}
		return user == wantUser && auth.VerifyPassword(password, st.PasswordHash)
	}
	if s.cfg.EnvWebPass != "" {
		return user == s.cfg.EnvWebUser && password == s.cfg.EnvWebPass
	}
	return false
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public health endpoint (used by Docker HEALTHCHECK)
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)

	// Authenticated API routes
	mux.HandleFunc("GET /api/v1/overview", s.requireAuth(s.handleOverview))
	mux.HandleFunc("GET /api/v1/accounts", s.requireAuth(s.handleListAccounts))
	mux.HandleFunc("POST /api/v1/accounts", s.requireAuth(s.handleCreateAccount))
	mux.HandleFunc("GET /api/v1/accounts/{id}", s.requireAuth(s.handleGetAccount))
	mux.HandleFunc("PATCH /api/v1/accounts/{id}", s.requireAuth(s.handleUpdateAccount))
	mux.HandleFunc("DELETE /api/v1/accounts/{id}", s.requireAuth(s.handleDeleteAccount))
	mux.HandleFunc("POST /api/v1/accounts/{id}/qr/start", s.requireAuth(s.handleStartQR))
	mux.HandleFunc("POST /api/v1/accounts/{id}/qr/cancel", s.requireAuth(s.handleCancelQR))

	mux.HandleFunc("GET /api/v1/backups", s.requireAuth(s.handleListBackups))
	mux.HandleFunc("PUT /api/v1/backups/meta", s.requireAuth(s.handleSetSnapshotMeta))
	mux.HandleFunc("GET /api/v1/backups/descriptor", s.requireAuth(s.handleDescriptor))
	mux.HandleFunc("POST /api/v1/backups/verify", s.requireAuth(s.handleVerify))
	mux.HandleFunc("GET /api/v1/backups/files", s.requireAuth(s.handleListFiles))
	mux.HandleFunc("GET /api/v1/backups/preview", s.requireAuth(s.handlePreviewFile))
	mux.HandleFunc("GET /api/v1/backups/download", s.requireAuth(s.handleDownloadFile))
	mux.HandleFunc("GET /api/v1/backups/zip", s.requireAuth(s.handleDownloadZIP))
	mux.HandleFunc("GET /api/v1/backups/export-app", s.requireAuth(s.handleExportApp))
	mux.HandleFunc("GET /api/v1/backups/merge-stream", s.requireAuth(s.handleMergeStream))
	mux.HandleFunc("POST /api/v1/backups/trash", s.requireAuth(s.handleTrashSnapshot))

	mux.HandleFunc("GET /api/v1/storage/browse", s.requireAuth(s.handleStorageBrowse))
	mux.HandleFunc("POST /api/v1/storage/mkdir", s.requireAuth(s.handleStorageMkdir))

	mux.HandleFunc("GET /api/v1/drive/roots", s.requireAuth(s.handleDriveRoots))
	mux.HandleFunc("GET /api/v1/drive/list", s.requireAuth(s.handleDriveList))
	mux.HandleFunc("POST /api/v1/drive/mkdir", s.requireAuth(s.handleDriveMkdir))
	mux.HandleFunc("POST /api/v1/drive/upload", s.requireAuth(s.handleDriveUpload))
	mux.HandleFunc("POST /api/v1/drive/rename", s.requireAuth(s.handleDriveRename))
	mux.HandleFunc("DELETE /api/v1/drive/item", s.requireAuth(s.handleDriveDelete))
	mux.HandleFunc("POST /api/v1/drive/batch-delete", s.requireAuth(s.handleDriveBatchDelete))
	mux.HandleFunc("GET /api/v1/drive/download", s.requireAuth(s.handleDriveDownload))
	mux.HandleFunc("GET /api/v1/drive/preview", s.requireAuth(s.handleDrivePreview))

	mux.HandleFunc("GET /api/v1/restore", s.requireAuth(s.handleListRestores))
	mux.HandleFunc("POST /api/v1/restore", s.requireAuth(s.handleArmRestore))
	mux.HandleFunc("DELETE /api/v1/restore/{taskId}", s.requireAuth(s.handleStopRestore))

	mux.HandleFunc("GET /api/v1/trash", s.requireAuth(s.handleListTrash))
	mux.HandleFunc("POST /api/v1/trash/restore", s.requireAuth(s.handleRestoreTrash))
	mux.HandleFunc("DELETE /api/v1/trash/item", s.requireAuth(s.handleDeleteTrashItem))
	mux.HandleFunc("POST /api/v1/trash/empty", s.requireAuth(s.handleEmptyTrash))

	mux.HandleFunc("GET /api/v1/retention", s.requireAuth(s.handleGetRetention))
	mux.HandleFunc("PUT /api/v1/retention", s.requireAuth(s.handleUpdateRetention))
	mux.HandleFunc("POST /api/v1/retention/run", s.requireAuth(s.handleRunRetention))

	mux.HandleFunc("GET /api/v1/diagnostics/recent", s.requireAuth(s.handleRecentLogs))
	mux.HandleFunc("GET /api/v1/diagnostics/stream", s.requireAuth(s.handleSSE))
	mux.HandleFunc("GET /api/v1/diagnostics/export", s.requireAuth(s.handleExportLogs))
	mux.HandleFunc("GET /api/v1/diagnostics/selftest", s.requireAuth(s.handleSelfTest))

	mux.HandleFunc("GET /api/v1/settings", s.requireAuth(s.handleGetSettings))
	mux.HandleFunc("PUT /api/v1/settings", s.requireAuth(s.handleUpdateSettings))
	mux.HandleFunc("POST /api/v1/settings/password", s.requireAuth(s.handleSetPassword))
	mux.HandleFunc("POST /api/v1/settings/webhook/test", s.requireAuth(s.handleTestWebhook))

	// SPA fallback
	fileServer := http.FileServer(http.FS(s.staticFS))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "API route not found"})
			return
		}
		clean := strings.TrimPrefix(r.URL.Path, "/")
		if clean == "" {
			clean = "index.html"
		}
		if _, err := fs.Stat(s.staticFS, clean); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}
		raw, err := fs.ReadFile(s.staticFS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
	})

	return s.cidrMiddleware(mux)
}

func (s *Server) cidrMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/health" {
			next.ServeHTTP(w, r)
			return
		}
		ip := auth.ClientIP(r)
		if !auth.IPAllowed(ip, s.cfg.GetSettings().AllowCIDRs) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "IP not in allowed CIDR list"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthActive() {
			next(w, r)
			return
		}
		if _, ok := s.auth.RequestUser(r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	fuseAvail, fuseReason := s.fuse.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"name":          "HyperVault",
		"version":       config.Version,
		"fuseAvailable": fuseAvail,
		"fuseReason":    fuseReason,
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	active := s.isAuthActive()
	user, ok := s.auth.RequestUser(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"authRequired":  active,
		"authenticated": !active || ok,
		"user":          user,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if !s.auth.AllowLoginAttempt(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many login attempts"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	if !s.isAuthActive() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": "local"})
		return
	}
	if !s.verifyCreds(req.Username, req.Password) {
		s.diag.Warn("auth", "", "Failed web login attempt", map[string]any{"ip": ip})
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}
	s.auth.ResetLoginAttempts(ip)
	if err := s.auth.SetCookie(w, req.Username); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session creation failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": req.Username})
}

func (s *Server) handleLogout(w http.ResponseWriter, _ *http.Request) {
	s.auth.ClearCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) allSnapshots() []backup.Snapshot {
	var out []backup.Snapshot
	for _, acct := range s.accounts.List() {
		dir := filepath.Join(s.cfg.BackupDir, acct.StorageDirName)
		if acct.StorageDirName == "." || acct.StorageDirName == "" {
			dir = filepath.Clean(s.cfg.BackupDir)
		}
		out = append(out, backup.ScanAccount(acct.ID, dir)...)
	}
	if out == nil {
		out = []backup.Snapshot{}
	}
	if s.meta != nil {
		s.meta.Apply(out)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime > out[j].ModTime })
	return out
}

func hasActiveDevicePeer(peers []accounts.PeerInfo, deviceID string) bool {
	for _, p := range peers {
		if p.DeviceType == 21 {
			continue
		}
		if deviceID != "" {
			if strings.EqualFold(p.DeviceID, deviceID) {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func (s *Server) handleOverview(w http.ResponseWriter, _ *http.Request) {
	accts := s.accounts.List()
	snaps := s.allSnapshots()
	var totalBytes int64
	var rxRate, txRate uint64
	var onlinePeers int

	type acctStorageItem struct {
		AccountID     string `json:"accountId"`
		Label         string `json:"label"`
		Bytes         int64  `json:"bytes"`
		SnapshotCount int    `json:"snapshotCount"`
	}
	acctBytes := make(map[string]int64, len(accts))
	acctCount := make(map[string]int, len(accts))

	type stalledSnapshotItem struct {
		ID         string `json:"id"`
		AccountID  string `json:"accountId"`
		DeviceName string `json:"deviceName"`
		Name       string `json:"name"`
		ModTime    string `json:"modTime"`
		AgeMinutes int    `json:"ageMinutes"`
		TotalBytes int64  `json:"totalBytes"`
	}

	acctByID := make(map[string]accounts.StatusView, len(accts))
	for _, a := range accts {
		acctByID[a.ID] = a
		rxRate += a.SMBRxRate
		txRate += a.SMBTxRate
		onlinePeers += len(a.Peers)
	}
	stalledSnapshots := make([]stalledSnapshotItem, 0)
	now := time.Now()
	for _, sn := range snaps {
		totalBytes += sn.TotalBytes
		acctBytes[sn.AccountID] += sn.TotalBytes
		acctCount[sn.AccountID]++
		if sn.Status == "in_progress" {
			if acct, ok := acctByID[sn.AccountID]; ok && acct.SMBRxRate == 0 && hasActiveDevicePeer(acct.Peers, sn.DeviceID) {
				if mt, err := time.Parse(time.RFC3339, sn.ModTime); err == nil {
					age := now.Sub(mt)
					if age >= 3*time.Minute && age <= 24*time.Hour {
						stalledSnapshots = append(stalledSnapshots, stalledSnapshotItem{
							ID:         sn.ID,
							AccountID:  sn.AccountID,
							DeviceName: sn.DeviceName,
							Name:       sn.Name,
							ModTime:    sn.ModTime,
							AgeMinutes: int(age.Minutes()),
							TotalBytes: sn.TotalBytes,
						})
					}
				}
			}
		}
	}
	accountStorage := make([]acctStorageItem, 0, len(accts))
	for _, a := range accts {
		accountStorage = append(accountStorage, acctStorageItem{
			AccountID:     a.ID,
			Label:         a.Label,
			Bytes:         acctBytes[a.ID],
			SnapshotCount: acctCount[a.ID],
		})
	}

	var trashCount int
	var trashBytes int64
	for _, a := range accts {
		dir := filepath.Join(s.cfg.BackupDir, a.StorageDirName)
		if a.StorageDirName == "." || a.StorageDirName == "" {
			dir = filepath.Clean(s.cfg.BackupDir)
		}
		for _, it := range trash.List(a.ID, dir) {
			trashCount++
			trashBytes += it.SizeBytes
		}
	}

	recentLimit := 5
	if len(snaps) < recentLimit {
		recentLimit = len(snaps)
	}
	recentSnaps := make([]backup.Snapshot, recentLimit)
	copy(recentSnaps, snaps[:recentLimit])

	st := s.cfg.GetSettings()
	fuseAvail, fuseReason := s.fuse.Status()
	diskTotal, diskFree := diskUsage(s.cfg.BackupDir)
	lowSpaceAlert := st.LowSpaceWarnGB > 0 && diskTotal > 0 && diskFree < uint64(st.LowSpaceWarnGB)*1024*1024*1024

	writeJSON(w, http.StatusOK, map[string]any{
		"version":         config.Version,
		"hostIp":          s.cfg.HostIP,
		"accountCount":    len(accts),
		"onlinePeers":     onlinePeers,
		"snapshotCount":   len(snaps),
		"backupBytes":     totalBytes,
		"diskTotalBytes":  diskTotal,
		"diskFreeBytes":   diskFree,
		"smbRxRate":       rxRate,
		"smbTxRate":       txRate,
		"fuseAvailable":   fuseAvail,
		"fuseReason":      fuseReason,
		"activeRestores":  len(s.fuse.List()),
		"displayName":     st.DisplayName,
		"kcpPortBase":     s.cfg.KCPPortBase,
		"smbPortBase":     s.cfg.SMBPortBase,
		"accountStorage":  accountStorage,
		"recentSnapshots": recentSnaps,
		"trashCount":      trashCount,
		"trashBytes":      trashBytes,
		"lowSpaceWarnGb":   st.LowSpaceWarnGB,
		"lowSpaceAlert":    lowSpaceAlert,
		"sharedAvailable":  s.cfg.SharedDirAvailable(),
		"sharedDir":        s.cfg.SharedDir,
		"stalledSnapshots": stalledSnapshots,
	})
}

func (s *Server) handleListAccounts(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.accounts.List()})
}

func (s *Server) handleCreateAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label          string `json:"label"`
		DisplayName    string `json:"displayName"`
		StorageDirName string `json:"storageDirName"`
	}
	_ = readJSON(r, &req)
	view, err := s.accounts.Create(strings.TrimSpace(req.Label), strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.StorageDirName))
	if err != nil {
		code := http.StatusInternalServerError
		if isInvalidAccountInput(err) {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleGetAccount(w http.ResponseWriter, r *http.Request) {
	view, err := s.accounts.Get(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleUpdateAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Label           *string   `json:"label"`
		DisplayName     *string   `json:"displayName"`
		StorageDirName  *string   `json:"storageDirName"`
		Paused          *bool     `json:"paused"`
		DirectedTargets *[]string `json:"directedTargets"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	if req.StorageDirName != nil {
		if acctDir, err := s.accounts.AccountBackupDir(id); err == nil {
			s.fuse.StopAccount(id, acctDir)
		}
		if _, err := s.accounts.UpdateStorageDir(id, *req.StorageDirName); err != nil {
			code := http.StatusNotFound
			if isInvalidAccountInput(err) {
				code = http.StatusBadRequest
			}
			writeJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
	}
	view, err := s.accounts.Update(id, req.Label, req.DisplayName, req.Paused, req.DirectedTargets)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if acctDir, err := s.accounts.AccountBackupDir(id); err == nil {
		s.fuse.StopAccount(id, acctDir)
	}
	deleteData := r.URL.Query().Get("deleteData") == "true"
	if err := s.accounts.Delete(id, deleteData); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleStartQR(w http.ResponseWriter, r *http.Request) {
	if err := s.accounts.StartQR(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCancelQR(w http.ResponseWriter, r *http.Request) {
	if err := s.accounts.CancelQR(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) {
	filterAcct := r.URL.Query().Get("accountId")
	filterDev := r.URL.Query().Get("deviceId")
	var out []backup.Snapshot
	for _, sn := range s.allSnapshots() {
		if filterAcct != "" && sn.AccountID != filterAcct {
			continue
		}
		if filterDev != "" && sn.DeviceID != filterDev {
			continue
		}
		out = append(out, sn)
	}
	if out == nil {
		out = []backup.Snapshot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": out})
}

func (s *Server) resolveSnapshotPath(accountID, relPath string) (string, string, error) {
	acctDir, err := s.accounts.AccountBackupDir(accountID)
	if err != nil {
		return "", "", err
	}
	full, err := backup.ResolveConfined(acctDir, relPath)
	if err != nil {
		return "", "", err
	}
	return acctDir, full, nil
}

func (s *Server) handleDescriptor(w http.ResponseWriter, r *http.Request) {
	_, full, err := s.resolveSnapshotPath(r.URL.Query().Get("accountId"), r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	desc, err := backup.ParseDescriptor(filepath.Join(full, "descript.xml"))
	if err != nil {
		writeJSON(w, http.StatusOK, backup.Descriptor{ParseSource: "fallback", Items: []backup.DescriptorItem{}})
		return
	}
	writeJSON(w, http.StatusOK, desc)
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID string `json:"accountId"`
		Path      string `json:"path"`
		CheckMD5  bool   `json:"checkMd5"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	_, full, err := s.resolveSnapshotPath(req.AccountID, req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	report, err := backup.VerifySnapshot(full, req.CheckMD5)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	acctDir, err := s.accounts.AccountBackupDir(r.URL.Query().Get("accountId"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	entries, err := backup.ListDir(acctDir, r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	_, full, err := s.resolveSnapshotPath(r.URL.Query().Get("accountId"), r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "file not found"})
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(full)))
	http.ServeFile(w, r, full)
}

func (s *Server) handleDownloadZIP(w http.ResponseWriter, r *http.Request) {
	acctID := r.URL.Query().Get("accountId")
	rel := r.URL.Query().Get("path")
	acctDir, full, err := s.resolveSnapshotPath(acctID, rel)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if _, err := os.Stat(full); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "snapshot or path not found"})
		return
	}
	if err := backup.StreamZIP(w, acctDir, rel, ""); err != nil {
		s.diag.Error("backup", acctID, "StreamZIP failed", map[string]any{"error": err.Error()})
	}
}

func (s *Server) handleSetSnapshotMeta(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SnapshotID string `json:"snapshotId"`
		Pinned     bool   `json:"pinned"`
		Note       string `json:"note"`
	}
	if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.SnapshotID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid snapshot metadata payload"})
		return
	}
	meta, err := s.meta.Set(strings.TrimSpace(req.SnapshotID), req.Pinned, req.Note)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": meta})
}

func (s *Server) handlePreviewFile(w http.ResponseWriter, r *http.Request) {
	_, full, err := s.resolveSnapshotPath(r.URL.Query().Get("accountId"), r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "file not found"})
		return
	}
	ext := strings.ToLower(filepath.Ext(full))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=60")

	switch ext {
	case ".jpg", ".jpeg":
		if info.Size() > 25*1024*1024 {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "图片超过 25 MB 预览限制，请直接下载查看"})
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeFile(w, r, full)
	case ".png":
		if info.Size() > 25*1024*1024 {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "图片超过 25 MB 预览限制，请直接下载查看"})
			return
		}
		w.Header().Set("Content-Type", "image/png")
		http.ServeFile(w, r, full)
	case ".webp":
		if info.Size() > 25*1024*1024 {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "图片超过 25 MB 预览限制，请直接下载查看"})
			return
		}
		w.Header().Set("Content-Type", "image/webp")
		http.ServeFile(w, r, full)
	case ".gif":
		if info.Size() > 25*1024*1024 {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "图片超过 25 MB 预览限制，请直接下载查看"})
			return
		}
		w.Header().Set("Content-Type", "image/gif")
		http.ServeFile(w, r, full)
	case ".xml", ".txt", ".json", ".log", ".md", ".ini", ".cfg", ".csv":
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

func (s *Server) handleTrashSnapshot(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID    string `json:"accountId"`
		Path         string `json:"path"`
		DeviceName   string `json:"deviceName"`
		SnapshotName string `json:"snapshotName"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	acctDir, full, err := s.resolveSnapshotPath(req.AccountID, req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	cleanFull := filepath.Clean(full)
	acctSnaps := backup.ScanAccount(req.AccountID, acctDir)
	if s.meta != nil {
		s.meta.Apply(acctSnaps)
	}
	var matched *backup.Snapshot
	for i := range acctSnaps {
		if filepath.Clean(acctSnaps[i].Path) == cleanFull {
			matched = &acctSnaps[i]
			break
		}
	}
	if matched == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标路径不是有效的备份快照"})
		return
	}
	if s.fuse.IsSourceActive(cleanFull) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "snapshot is currently mounted for cross-device restore"})
		return
	}
	if matched.Pinned {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "该快照已锁定保护，请先取消锁定后再移入回收站"})
		return
	}
	devName := req.DeviceName
	if devName == "" {
		devName = matched.DeviceName
	}
	snapName := req.SnapshotName
	if snapName == "" {
		snapName = matched.Name
	}
	item, err := trash.MoveToTrash(req.AccountID, acctDir, devName, snapName, cleanFull)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.diag.Info("trash", req.AccountID, "Moved snapshot to trash", map[string]any{"snapshot": req.SnapshotName})
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleListRestores(w http.ResponseWriter, _ *http.Request) {
	avail, reason := s.fuse.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"fuseAvailable": avail,
		"fuseReason":    reason,
		"tasks":         s.fuse.List(),
	})
}

func (s *Server) handleArmRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID      string `json:"accountId"`
		SourcePath     string `json:"sourcePath"`
		SourceDeviceID string `json:"sourceDeviceId"`
		TargetDeviceID string `json:"targetDeviceId"`
		SnapshotName   string `json:"snapshotName"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	acctDir, full, err := s.resolveSnapshotPath(req.AccountID, req.SourcePath)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	task, err := s.fuse.ArmRestore(req.AccountID, acctDir, req.SourceDeviceID, req.TargetDeviceID, req.SnapshotName, full)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.diag.Info("fuse", req.AccountID, "Armed read-only cross-device restore", map[string]any{
		"taskId":   task.TaskID,
		"target":   task.TargetDeviceID,
		"snapshot": task.SnapshotName,
	})
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) handleStopRestore(w http.ResponseWriter, r *http.Request) {
	acctID := r.URL.Query().Get("accountId")
	acctDir, err := s.accounts.AccountBackupDir(acctID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.fuse.StopRestore(r.PathValue("taskId"), acctDir); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListTrash(w http.ResponseWriter, _ *http.Request) {
	var out []trash.Item
	for _, acct := range s.accounts.List() {
		dir := filepath.Join(s.cfg.BackupDir, acct.StorageDirName)
		if acct.StorageDirName == "." || acct.StorageDirName == "" {
			dir = filepath.Clean(s.cfg.BackupDir)
		}
		out = append(out, trash.List(acct.ID, dir)...)
	}
	if out == nil {
		out = []trash.Item{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleRestoreTrash(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID string `json:"accountId"`
		TrashID   string `json:"trashId"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	acctDir, err := s.accounts.AccountBackupDir(req.AccountID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	dest, err := trash.Restore(acctDir, req.TrashID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restoredTo": dest})
}

func (s *Server) handleDeleteTrashItem(w http.ResponseWriter, r *http.Request) {
	acctDir, err := s.accounts.AccountBackupDir(r.URL.Query().Get("accountId"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := trash.DeletePermanent(acctDir, r.URL.Query().Get("trashId")); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleEmptyTrash(w http.ResponseWriter, _ *http.Request) {
	for _, acct := range s.accounts.List() {
		dir := filepath.Join(s.cfg.BackupDir, acct.StorageDirName)
		if acct.StorageDirName == "." || acct.StorageDirName == "" {
			dir = filepath.Clean(s.cfg.BackupDir)
		}
		_ = trash.Empty(dir)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetRetention(w http.ResponseWriter, _ *http.Request) {
	st := s.cfg.GetSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"policy":        st.Retention,
		"lastScheduled": st.LastScheduled,
	})
}

func (s *Server) handleUpdateRetention(w http.ResponseWriter, r *http.Request) {
	var pol config.RetentionPolicy
	if err := readJSON(r, &pol); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	if err := s.cfg.UpdateSettings(func(st *config.Settings) {
		st.Retention = pol
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "policy": pol})
}

func (s *Server) handleRunRetention(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DryRun bool                    `json:"dryRun"`
		Policy *config.RetentionPolicy `json:"policy"`
	}
	if err := readJSON(r, &req); err != nil {
		req.DryRun = true
	}
	pol := s.cfg.GetSettings().Retention
	if req.DryRun && req.Policy != nil {
		pol = *req.Policy
	}
	res := retention.Execute(
		s.allSnapshots(),
		pol,
		req.DryRun,
		s.accounts.AccountBackupDir,
		s.fuse.IsSourceActive,
	)
	s.diag.Info("retention", "", "Executed retention sweep", map[string]any{
		"dryRun":     req.DryRun,
		"candidates": len(res.Candidates),
		"freedBytes": res.FreedBytes,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRecentLogs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 200
	}
	entries := s.diag.Recent(limit, r.URL.Query().Get("level"), r.URL.Query().Get("accountId"), r.URL.Query().Get("q"))
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Send initial recent entries
	for _, e := range s.diag.Recent(50, "", "", "") {
		b, _ := json.Marshal(e)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	flusher.Flush()

	ch, unsub := s.diag.Subscribe()
	defer unsub()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case entry, open := <-ch:
			if !open {
				return
			}
			b, _ := json.Marshal(entry)
			fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		case <-keepalive.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleExportLogs(w http.ResponseWriter, _ *http.Request) {
	raw, err := s.diag.ExportJSONL()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", "attachment; filename=\"hypervault-diagnostics.jsonl\"")
	_, _ = w.Write(raw)
}

func (s *Server) handleSelfTest(w http.ResponseWriter, _ *http.Request) {
	type checkItem struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"` // ok | warn | error
		Detail string `json:"detail"`
	}
	checks := make([]checkItem, 0, 8)
	overall := "ok"
	raiseOverall := func(st string) {
		if st == "error" || (st == "warn" && overall == "ok") {
			overall = st
		}
	}

	// 1. Host IP
	if s.cfg.HostIP == "" || s.cfg.HostIP == "127.0.0.1" {
		checks = append(checks, checkItem{
			ID:     "host_ip",
			Name:   "局域网监听地址",
			Status: "warn",
			Detail: fmt.Sprintf("当前 HOST_IP 为 %q，手机可能无法跨设备发现，建议在环境变量中指定 NAS 局域网 IP", s.cfg.HostIP),
		})
		raiseOverall("warn")
	} else {
		checks = append(checks, checkItem{
			ID:     "host_ip",
			Name:   "局域网监听地址",
			Status: "ok",
			Detail: fmt.Sprintf("%s（端口基址 KCP %d / SMB %d）", s.cfg.HostIP, s.cfg.KCPPortBase, s.cfg.SMBPortBase),
		})
	}

	// 2. Backup dir writable probe
	probe := filepath.Join(s.cfg.BackupDir, ".hv-selftest-probe")
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		checks = append(checks, checkItem{
			ID:     "backup_dir",
			Name:   "备份存储目录可写性",
			Status: "error",
			Detail: fmt.Sprintf("无法写入 %s：%v", s.cfg.BackupDir, err),
		})
		raiseOverall("error")
	} else {
		_ = os.Remove(probe)
		checks = append(checks, checkItem{
			ID:     "backup_dir",
			Name:   "备份存储目录可写性",
			Status: "ok",
			Detail: fmt.Sprintf("%s 读写正常", s.cfg.BackupDir),
		})
	}

	// 3. /run/hypervault ACL & msg.sock 0700 check
	accts := s.accounts.List()
	aclStatus := "ok"
	aclDetail := fmt.Sprintf("运行目录 %s 隔离正常", s.cfg.RunDir)
	for _, a := range accts {
		runBase, err := s.accounts.AccountRunBase(a.ID)
		if err != nil {
			continue
		}
		sockDir := filepath.Join(runBase, "lock", "msg.sock")
		fi, err := os.Stat(sockDir)
		if err != nil {
			aclStatus = "warn"
			aclDetail = fmt.Sprintf("%s 尚未初始化 msg.sock：%v", a.Label, err)
			break
		}
		if fi.Mode().Perm() != 0o700 {
			aclStatus = "error"
			aclDetail = fmt.Sprintf("%s 的 msg.sock 权限为 %#o（应为 0700）", a.Label, fi.Mode().Perm())
			break
		}
	}
	checks = append(checks, checkItem{
		ID:     "run_dir_acl",
		Name:   "SMB 运行目录权限隔离",
		Status: aclStatus,
		Detail: aclDetail,
	})
	raiseOverall(aclStatus)

	// 4. FUSE availability
	fuseAvail, fuseReason := s.fuse.Status()
	if fuseAvail {
		checks = append(checks, checkItem{
			ID:     "fuse",
			Name:   "跨设备还原（FUSE）",
			Status: "ok",
			Detail: "/dev/fuse 可用，支持跨机型只读还原挂载",
		})
	} else {
		checks = append(checks, checkItem{
			ID:     "fuse",
			Name:   "跨设备还原（FUSE）",
			Status: "warn",
			Detail: fmt.Sprintf("未启用 FUSE（%s），整机备份、文件浏览与校验不受影响", fuseReason),
		})
		raiseOverall("warn")
	}

	// 5. Disk space check
	st := s.cfg.GetSettings()
	diskTotal, diskFree := diskUsage(s.cfg.BackupDir)
	if diskTotal == 0 {
		checks = append(checks, checkItem{
			ID:     "disk_space",
			Name:   "磁盘剩余空间",
			Status: "warn",
			Detail: "暂未获取到存储卷容量信息",
		})
		raiseOverall("warn")
	} else {
		freeGB := float64(diskFree) / (1024 * 1024 * 1024)
		if st.LowSpaceWarnGB > 0 && diskFree < uint64(st.LowSpaceWarnGB)*1024*1024*1024 {
			checks = append(checks, checkItem{
				ID:     "disk_space",
				Name:   "磁盘剩余空间",
				Status: "warn",
				Detail: fmt.Sprintf("剩余 %.1f GB，已低于告警阈值 %d GB", freeGB, st.LowSpaceWarnGB),
			})
			raiseOverall("warn")
		} else {
			checks = append(checks, checkItem{
				ID:     "disk_space",
				Name:   "磁盘剩余空间",
				Status: "ok",
				Detail: fmt.Sprintf("剩余 %.1f GB 可用", freeGB),
			})
		}
	}

	// 6. Account runtimes & SMB TCP loopback check
	if len(accts) == 0 {
		checks = append(checks, checkItem{
			ID:     "accounts",
			Name:   "账号与端口状态",
			Status: "warn",
			Detail: "尚未添加小米账号，请先在「账号管理」创建一个账号槽位",
		})
		raiseOverall("warn")
	} else {
		badAccts := make([]string, 0)
		pausedCount := 0
		for _, a := range accts {
			if a.Paused {
				pausedCount++
				if !a.EngineRunning {
					badAccts = append(badAccts, fmt.Sprintf("%s(引擎:%v/已暂停)", a.Label, a.EngineRunning))
				}
				continue
			}
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", a.SMBPort), 300*time.Millisecond)
			tcpOK := err == nil
			if conn != nil {
				_ = conn.Close()
			}
			if !a.EngineRunning || !a.SMBRunning || !tcpOK {
				badAccts = append(badAccts, fmt.Sprintf("%s(引擎:%v/SMB:%v/端口:%v)", a.Label, a.EngineRunning, a.SMBRunning, tcpOK))
			}
		}
		if len(badAccts) > 0 {
			checks = append(checks, checkItem{
				ID:     "accounts",
				Name:   "账号与端口状态",
				Status: "error",
				Detail: "部分账号运行异常：" + strings.Join(badAccts, "；"),
			})
			raiseOverall("error")
		} else {
			activeCount := len(accts) - pausedCount
			detail := fmt.Sprintf("%d 个账号的协议引擎与 SMB 服务均运行正常", activeCount)
			if pausedCount == len(accts) {
				detail = fmt.Sprintf("%d 个账号当前均已手动暂停，协议引擎就绪", pausedCount)
			} else if pausedCount > 0 {
				detail = fmt.Sprintf("%d 个账号运行正常，%d 个账号已手动暂停", activeCount, pausedCount)
			}
			checks = append(checks, checkItem{
				ID:     "accounts",
				Name:   "账号与端口状态",
				Status: "ok",
				Detail: detail,
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"checkedAt": time.Now().UTC().Format(time.RFC3339),
		"overall":   overall,
		"checks":    checks,
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	st := s.cfg.GetSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"displayName":    st.DisplayName,
		"webUser":        st.WebUser,
		"authRequired":   s.isAuthActive(),
		"allowCidrs":     st.AllowCIDRs,
		"lowSpaceWarnGb": st.LowSpaceWarnGB,
		"webhook":        st.Webhook,
		"protocol":       st.Protocol,
		"dataDir":         s.cfg.DataDir,
		"storageDir":      s.cfg.StorageDir,
		"backupDir":       s.cfg.BackupDir,
		"sharedDir":       s.cfg.SharedDir,
		"sharedAvailable": s.cfg.SharedDirAvailable(),
		"runDir":          s.cfg.RunDir,
		"hostIp":         s.cfg.HostIP,
		"kcpPortBase":    s.cfg.KCPPortBase,
		"smbPortBase":    s.cfg.SMBPortBase,
	})
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DisplayName               string                   `json:"displayName"`
		AllowCIDRs                []string                 `json:"allowCidrs"`
		LowSpaceWarnGB            *int                     `json:"lowSpaceWarnGb"`
		Webhook                   *config.WebhookConfig    `json:"webhook"`
		Protocol                  *config.ProtocolSettings `json:"protocol"`
		SyncDisplayNameToAccounts bool                     `json:"syncDisplayNameToAccounts"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	if req.LowSpaceWarnGB != nil && *req.LowSpaceWarnGB < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "lowSpaceWarnGb must be >= 0"})
		return
	}
	if req.Protocol != nil {
		p := req.Protocol
		if p.PeerIdleTimeoutSec != 0 && (p.PeerIdleTimeoutSec < 60 || p.PeerIdleTimeoutSec > 86400) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "设备空闲超时须为 0（永不超时）或 60～86400 秒"})
			return
		}
		if p.UnauthIdleTimeoutSec < 5 || p.UnauthIdleTimeoutSec > 300 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未认证探测超时须在 5～300 秒之间"})
			return
		}
	}
	var cleanedCIDRs []string
	if len(req.AllowCIDRs) > 0 {
		for _, raw := range req.AllowCIDRs {
			item := strings.TrimSpace(raw)
			if item == "" {
				continue
			}
			if _, _, err := net.ParseCIDR(item); err != nil && net.ParseIP(item) == nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "CIDR 格式无效: " + item})
				return
			}
			cleanedCIDRs = append(cleanedCIDRs, item)
		}
		if len(cleanedCIDRs) > 0 {
			clientIP := auth.ClientIP(r)
			if !auth.IPAllowed(clientIP, cleanedCIDRs) {
				writeJSON(w, http.StatusBadRequest, map[string]string{
					"error": fmt.Sprintf("新的网段白名单不包含当前访问 IP（%s），已拒绝保存以防锁定自己", clientIP),
				})
				return
			}
		}
	}
	cleanName := strings.TrimSpace(req.DisplayName)
	if err := s.cfg.UpdateSettings(func(st *config.Settings) {
		if cleanName != "" {
			st.DisplayName = cleanName
		}
		if len(cleanedCIDRs) > 0 {
			st.AllowCIDRs = cleanedCIDRs
		}
		if req.LowSpaceWarnGB != nil {
			st.LowSpaceWarnGB = *req.LowSpaceWarnGB
		}
		if req.Webhook != nil {
			wh := *req.Webhook
			wh.URL = strings.TrimSpace(wh.URL)
			if wh.Preset == "" {
				wh.Preset = "generic"
			}
			st.Webhook = wh
		}
		if req.Protocol != nil {
			st.Protocol = *req.Protocol
		}
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if req.Protocol != nil {
		s.accounts.ApplyProtocolSettings(*req.Protocol)
	}
	if req.SyncDisplayNameToAccounts && cleanName != "" {
		for _, acct := range s.accounts.List() {
			_, _ = s.accounts.Update(acct.ID, nil, &cleanName, nil, nil)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL    string `json:"url"`
		Preset string `json:"preset"`
	}
	_ = readJSON(r, &req)
	wh := s.cfg.GetSettings().Webhook
	if strings.TrimSpace(req.URL) != "" {
		wh.URL = strings.TrimSpace(req.URL)
	}
	if strings.TrimSpace(req.Preset) != "" {
		wh.Preset = strings.TrimSpace(req.Preset)
	}
	err := notify.Send(wh, notify.Event{
		Type:      "test",
		Title:     "测试通知",
		Message:   fmt.Sprintf("来自 %s（%s）的测试消息，通知通道连接正常。", s.cfg.GetSettings().DisplayName, s.cfg.HostIP),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		s.diag.Warn("notify", "", "Webhook test failed", map[string]any{
			"target": notify.RedactURL(wh.URL),
			"error":  err.Error(),
		})
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.diag.Info("notify", "", "Webhook test succeeded", map[string]any{
		"target": notify.RedactURL(wh.URL),
		"preset": wh.Preset,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username     string `json:"username"`
		Password     string `json:"password"`
		AuthRequired bool   `json:"authRequired"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	var hash string
	var err error
	if req.AuthRequired {
		if len(req.Password) < 6 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password must be at least 6 characters"})
			return
		}
		hash, err = auth.HashPassword(req.Password)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := s.cfg.UpdateSettings(func(st *config.Settings) {
		if strings.TrimSpace(req.Username) != "" {
			st.WebUser = strings.TrimSpace(req.Username)
		}
		st.AuthRequired = req.AuthRequired
		if req.AuthRequired {
			st.PasswordHash = hash
		} else {
			st.PasswordHash = ""
		}
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if req.AuthRequired {
		finalUser := s.cfg.GetSettings().WebUser
		if finalUser == "" {
			finalUser = "admin"
		}
		_ = s.auth.SetCookie(w, finalUser)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
