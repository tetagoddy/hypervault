package api

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hypervault-nas/hypervault/internal/accounts"
	"github.com/hypervault-nas/hypervault/internal/auth"
	"github.com/hypervault-nas/hypervault/internal/backup"
	"github.com/hypervault-nas/hypervault/internal/config"
	"github.com/hypervault-nas/hypervault/internal/diag"
	"github.com/hypervault-nas/hypervault/internal/fuseview"
	"github.com/hypervault-nas/hypervault/internal/retention"
	"github.com/hypervault-nas/hypervault/internal/trash"
	"github.com/hypervault-nas/hypervault/internal/webui"
)

type Server struct {
	cfg      *config.Config
	diag     *diag.Hub
	auth     *auth.Service
	accounts *accounts.Manager
	fuse     *fuseview.Manager
	staticFS fs.FS
}

func NewServer(cfg *config.Config, hub *diag.Hub, authSvc *auth.Service, acctMgr *accounts.Manager, fuseMgr *fuseview.Manager) (*Server, error) {
	sub, err := webui.DistFS()
	if err != nil {
		return nil, err
	}
	return &Server{
		cfg:      cfg,
		diag:     hub,
		auth:     authSvc,
		accounts: acctMgr,
		fuse:     fuseMgr,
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
	mux.HandleFunc("GET /api/v1/backups/descriptor", s.requireAuth(s.handleDescriptor))
	mux.HandleFunc("POST /api/v1/backups/verify", s.requireAuth(s.handleVerify))
	mux.HandleFunc("GET /api/v1/backups/files", s.requireAuth(s.handleListFiles))
	mux.HandleFunc("GET /api/v1/backups/download", s.requireAuth(s.handleDownloadFile))
	mux.HandleFunc("GET /api/v1/backups/zip", s.requireAuth(s.handleDownloadZIP))
	mux.HandleFunc("POST /api/v1/backups/trash", s.requireAuth(s.handleTrashSnapshot))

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

	mux.HandleFunc("GET /api/v1/settings", s.requireAuth(s.handleGetSettings))
	mux.HandleFunc("PUT /api/v1/settings", s.requireAuth(s.handleUpdateSettings))
	mux.HandleFunc("POST /api/v1/settings/password", s.requireAuth(s.handleSetPassword))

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
		out = append(out, backup.ScanAccount(acct.ID, dir)...)
	}
	if out == nil {
		out = []backup.Snapshot{}
	}
	return out
}

func (s *Server) handleOverview(w http.ResponseWriter, _ *http.Request) {
	accts := s.accounts.List()
	snaps := s.allSnapshots()
	var totalBytes int64
	var rxRate, txRate uint64
	var onlinePeers int
	for _, a := range accts {
		rxRate += a.SMBRxRate
		txRate += a.SMBTxRate
		onlinePeers += len(a.Peers)
	}
	for _, sn := range snaps {
		totalBytes += sn.TotalBytes
	}
	fuseAvail, fuseReason := s.fuse.Status()
	diskTotal, diskFree := diskUsage(s.cfg.BackupDir)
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
		"displayName":     s.cfg.GetSettings().DisplayName,
		"kcpPortBase":     s.cfg.KCPPortBase,
		"smbPortBase":     s.cfg.SMBPortBase,
	})
}

func (s *Server) handleListAccounts(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.accounts.List()})
}

func (s *Server) handleCreateAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label       string `json:"label"`
		DisplayName string `json:"displayName"`
	}
	_ = readJSON(r, &req)
	view, err := s.accounts.Create(strings.TrimSpace(req.Label), strings.TrimSpace(req.DisplayName))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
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
	var req struct {
		Label           *string   `json:"label"`
		DisplayName     *string   `json:"displayName"`
		Paused          *bool     `json:"paused"`
		DirectedTargets *[]string `json:"directedTargets"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	view, err := s.accounts.Update(r.PathValue("id"), req.Label, req.DisplayName, req.Paused, req.DirectedTargets)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	deleteData := r.URL.Query().Get("deleteData") == "true"
	if err := s.accounts.Delete(r.PathValue("id"), deleteData); err != nil {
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
	acctDir, err := s.accounts.AccountBackupDir(r.URL.Query().Get("accountId"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	rel := r.URL.Query().Get("path")
	if err := backup.StreamZIP(w, acctDir, rel, ""); err != nil {
		s.diag.Error("backup", r.URL.Query().Get("accountId"), "StreamZIP failed", map[string]any{"error": err.Error()})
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
	if s.fuse.IsSourceActive(full) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "snapshot is currently mounted for cross-device restore"})
		return
	}
	item, err := trash.MoveToTrash(req.AccountID, acctDir, req.DeviceName, req.SnapshotName, full)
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
		DryRun bool `json:"dryRun"`
	}
	if err := readJSON(r, &req); err != nil {
		req.DryRun = true
	}
	res := retention.Execute(
		s.allSnapshots(),
		s.cfg.GetSettings().Retention,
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

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	st := s.cfg.GetSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"displayName":  st.DisplayName,
		"webUser":      st.WebUser,
		"authRequired": s.isAuthActive(),
		"allowCidrs":   st.AllowCIDRs,
		"dataDir":      s.cfg.DataDir,
		"backupDir":    s.cfg.BackupDir,
		"runDir":       s.cfg.RunDir,
		"hostIp":       s.cfg.HostIP,
		"kcpPortBase":  s.cfg.KCPPortBase,
		"smbPortBase":  s.cfg.SMBPortBase,
	})
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DisplayName string   `json:"displayName"`
		AllowCIDRs  []string `json:"allowCidrs"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	if err := s.cfg.UpdateSettings(func(st *config.Settings) {
		if strings.TrimSpace(req.DisplayName) != "" {
			st.DisplayName = strings.TrimSpace(req.DisplayName)
		}
		if len(req.AllowCIDRs) > 0 {
			st.AllowCIDRs = req.AllowCIDRs
		}
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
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
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
