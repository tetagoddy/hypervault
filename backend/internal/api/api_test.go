package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hypervault-nas/hypervault/internal/accounts"
	"github.com/hypervault-nas/hypervault/internal/auth"
	"github.com/hypervault-nas/hypervault/internal/backup"
	"github.com/hypervault-nas/hypervault/internal/config"
	"github.com/hypervault-nas/hypervault/internal/diag"
	"github.com/hypervault-nas/hypervault/internal/fuseview"
)

func TestHealthAndAuthFlow(t *testing.T) {
	tmp := t.TempDir()
	cfg := &config.Config{
		WebPort:      8868,
		KCPPortBase:  49521,
		SMBPortBase:  1446,
		SMBInnerBase: 24460,
		DataDir:      tmp + "/data",
		BackupDir:    tmp + "/backups",
		RunDir:       tmp + "/run",
		HostIP:       "127.0.0.1",
		EnvWebUser:   "admin",
		EnvWebPass:   "secret123",
		Settings: config.Settings{
			DisplayName: "TestNAS",
			AllowCIDRs:  []string{"127.0.0.1/32"},
		},
	}
	hub := diag.NewHub(100)
	authSvc, err := auth.NewService(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	acctMgr := accounts.NewManager(cfg, hub)
	fuseMgr := fuseview.NewManager()
	metaStore, err := backup.NewMetaStore(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, hub, authSvc, acctMgr, fuseMgr, metaStore)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()

	// Health endpoint is public
	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health code=%d", rec.Code)
	}
	var h map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &h)
	if h["name"] != "HyperVault" || h["ok"] != true {
		t.Fatalf("unexpected health: %+v", h)
	}

	// Overview requires login when EnvWebPass is set
	req2 := httptest.NewRequest("GET", "/api/v1/overview", nil)
	req2.RemoteAddr = "127.0.0.1:50000"
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 got %d", rec2.Code)
	}

	// Login and reuse cookie
	loginReq := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"secret123"}`))
	loginReq.RemoteAddr = "127.0.0.1:50000"
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}

	req3 := httptest.NewRequest("GET", "/api/v1/overview", nil)
	req3.RemoteAddr = "127.0.0.1:50000"
	req3.AddCookie(cookies[0])
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("authenticated overview failed: %d %s", rec3.Code, rec3.Body.String())
	}
}

func TestPreviewSelfTestMetaAndWebhookEndpoints(t *testing.T) {
	tmp := t.TempDir()
	cfg := &config.Config{
		WebPort:      8868,
		KCPPortBase:  49521,
		SMBPortBase:  1446,
		SMBInnerBase: 24460,
		DataDir:      filepath.Join(tmp, "data"),
		BackupDir:    filepath.Join(tmp, "backups"),
		RunDir:       filepath.Join(tmp, "run"),
		HostIP:       "192.168.8.234",
		Settings: config.Settings{
			DisplayName:    "TestNAS",
			AllowCIDRs:     []string{"127.0.0.1/32"},
			LowSpaceWarnGB: 10,
		},
	}
	_ = os.MkdirAll(cfg.DataDir, 0o700)
	_ = os.MkdirAll(cfg.BackupDir, 0o755)
	_ = os.MkdirAll(filepath.Join(cfg.RunDir, "samba"), 0o700)

	hub := diag.NewHub(100)
	authSvc, _ := auth.NewService(cfg.DataDir)
	acctMgr := accounts.NewManager(cfg, hub)
	fuseMgr := fuseview.NewManager()
	metaStore, _ := backup.NewMetaStore(cfg.DataDir)
	srv, err := NewServer(cfg, hub, authSvc, acctMgr, fuseMgr, metaStore)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()

	// Self-test endpoint
	stReq := httptest.NewRequest("GET", "/api/v1/diagnostics/selftest", nil)
	stReq.RemoteAddr = "127.0.0.1:50000"
	stRec := httptest.NewRecorder()
	handler.ServeHTTP(stRec, stReq)
	if stRec.Code != http.StatusOK {
		t.Fatalf("selftest failed: %d %s", stRec.Code, stRec.Body.String())
	}
	var stBody map[string]any
	_ = json.Unmarshal(stRec.Body.Bytes(), &stBody)
	if _, ok := stBody["checks"]; !ok {
		t.Fatalf("missing checks in selftest: %+v", stBody)
	}

	// Snapshot metadata pin/note endpoint
	metaReq := httptest.NewRequest("PUT", "/api/v1/backups/meta", strings.NewReader(`{"snapshotId":"acct-1/Dev/.AllBackup/s1","pinned":true,"note":"keep"}`))
	metaReq.RemoteAddr = "127.0.0.1:50000"
	metaRec := httptest.NewRecorder()
	handler.ServeHTTP(metaRec, metaReq)
	if metaRec.Code != http.StatusOK || !metaStore.IsPinned("acct-1/Dev/.AllBackup/s1") {
		t.Fatalf("meta endpoint failed: %d %s", metaRec.Code, metaRec.Body.String())
	}

	// Webhook test endpoint
	var hookGot bool
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hookGot = true
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	whReq := httptest.NewRequest("POST", "/api/v1/settings/webhook/test", strings.NewReader(`{"url":"`+hookSrv.URL+`","preset":"generic"}`))
	whReq.RemoteAddr = "127.0.0.1:50000"
	whRec := httptest.NewRecorder()
	handler.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusOK || !hookGot {
		t.Fatalf("webhook test failed: %d %s", whRec.Code, whRec.Body.String())
	}

	// Preview path traversal rejection (no account -> 400)
	pvReq := httptest.NewRequest("GET", "/api/v1/backups/preview?accountId=missing&path=../../etc/passwd", nil)
	pvReq.RemoteAddr = "127.0.0.1:50000"
	pvRec := httptest.NewRecorder()
	handler.ServeHTTP(pvRec, pvReq)
	if pvRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing account/traversal, got %d", pvRec.Code)
	}

	// Retention dry-run honors inline policy payload
	retReq := httptest.NewRequest("POST", "/api/v1/retention/run", strings.NewReader(`{"dryRun":true,"policy":{"enabled":true,"scheduleTime":"04:00","keepCount":2,"maxAgeDays":0,"moveToTrash":true}}`))
	retReq.RemoteAddr = "127.0.0.1:50000"
	retRec := httptest.NewRecorder()
	handler.ServeHTTP(retRec, retReq)
	if retRec.Code != http.StatusOK {
		t.Fatalf("retention dryrun failed: %d %s", retRec.Code, retRec.Body.String())
	}

	// Settings syncDisplayNameToAccounts succeeds cleanly
	setReq := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(`{"displayName":"Mi NAS 2","syncDisplayNameToAccounts":true}`))
	setReq.RemoteAddr = "127.0.0.1:50000"
	setRec := httptest.NewRecorder()
	handler.ServeHTTP(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("settings sync failed: %d %s", setRec.Code, setRec.Body.String())
	}

	// Enabling web password issues session cookie for current client while blocking unauthenticated requests
	pwReq := httptest.NewRequest("POST", "/api/v1/settings/password", strings.NewReader(`{"username":"admin","password":"hvsecret99","authRequired":true}`))
	pwReq.RemoteAddr = "127.0.0.1:50000"
	pwRec := httptest.NewRecorder()
	handler.ServeHTTP(pwRec, pwReq)
	if pwRec.Code != http.StatusOK || len(pwRec.Result().Cookies()) == 0 {
		t.Fatalf("expected 200 and session cookie on setPassword, got %d cookies=%d", pwRec.Code, len(pwRec.Result().Cookies()))
	}
	unauthReq := httptest.NewRequest("GET", "/api/v1/overview", nil)
	unauthReq.RemoteAddr = "127.0.0.1:50000"
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without cookie, got %d", unauthRec.Code)
	}
}

func TestSecurityAndGlobalSortRegressions(t *testing.T) {
	tmp := t.TempDir()
	cfg := &config.Config{
		WebPort:      8868,
		KCPPortBase:  49521,
		SMBPortBase:  1446,
		SMBInnerBase: 24460,
		DataDir:      filepath.Join(tmp, "data"),
		BackupDir:    filepath.Join(tmp, "backups"),
		RunDir:       filepath.Join(tmp, "run"),
		HostIP:       "127.0.0.1",
		PythonBin:    "true",
		Settings: config.Settings{
			DisplayName: "TestNAS",
			AllowCIDRs:  []string{"127.0.0.1/32"},
		},
	}
	_ = os.MkdirAll(cfg.DataDir, 0o700)
	_ = os.MkdirAll(cfg.BackupDir, 0o755)
	_ = os.MkdirAll(filepath.Join(cfg.RunDir, "samba"), 0o700)

	hub := diag.NewHub(100)
	authSvc, _ := auth.NewService(cfg.DataDir)
	acctMgr := accounts.NewManager(cfg, hub)
	fuseMgr := fuseview.NewManager()
	metaStore, _ := backup.NewMetaStore(cfg.DataDir)

	srv, err := NewServer(cfg, hub, authSvc, acctMgr, fuseMgr, metaStore)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()

	// Create 2 accounts via API? On Go test without smbd binary we can seed accounts.json or check if Create works.
	// Note: Create starts smbd which may not be installed in unit test env, so seed accounts.json?
	// LoadAndStart calls startAccount which runs smbd in background; BackupDir scanning only reads acctMgr.List().
	// Actually accounts.Manager.Create fails only if smbd Listen fails, not if smbd binary is missing (superviseSMBD is async!).
	create := func(label string) string {
		req := httptest.NewRequest("POST", "/api/v1/accounts", strings.NewReader(`{"label":"`+label+`"}`))
		req.RemoteAddr = "127.0.0.1:50000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create account failed: %d %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out["id"].(string)
	}
	acct1 := create("Acct1")
	acct2 := create("Acct2")
	defer acctMgr.Shutdown()

	dir1, _ := acctMgr.AccountBackupDir(acct1)
	dir2, _ := acctMgr.AccountBackupDir(acct2)
	s1 := filepath.Join(dir1, "backups", ".devices", "Phone1--11111111", ".AllBackup", "snap-old")
	s2 := filepath.Join(dir2, "backups", ".devices", "Phone2--22222222", ".AllBackup", "snap-new")
	_ = os.MkdirAll(s1, 0o755)
	_ = os.MkdirAll(s2, 0o755)
	f1 := filepath.Join(s1, "end")
	f2 := filepath.Join(s2, "end")
	_ = os.WriteFile(f1, []byte("ok"), 0o644)
	_ = os.WriteFile(f2, []byte("ok"), 0o644)
	oldTime := time.Now().Add(-2 * time.Hour)
	newTime := time.Now().Add(-1 * time.Minute)
	_ = os.Chtimes(f1, oldTime, oldTime)
	_ = os.Chtimes(f2, newTime, newTime)

	// 1. Overview recentSnapshots must sort globally newest-first across accounts (s2 before s1)
	ovReq := httptest.NewRequest("GET", "/api/v1/overview", nil)
	ovReq.RemoteAddr = "127.0.0.1:50000"
	ovRec := httptest.NewRecorder()
	handler.ServeHTTP(ovRec, ovReq)
	var ov struct {
		RecentSnapshots []backup.Snapshot `json:"recentSnapshots"`
	}
	_ = json.Unmarshal(ovRec.Body.Bytes(), &ov)
	if len(ov.RecentSnapshots) != 2 || ov.RecentSnapshots[0].Name != "snap-new" {
		t.Fatalf("expected global sort snap-new first, got %+v", ov.RecentSnapshots)
	}

	// 2. Trash parent directory must be rejected with 400 (cannot bypass pin/FUSE)
	trashBad := httptest.NewRequest("POST", "/api/v1/backups/trash", strings.NewReader(`{"accountId":"`+acct1+`","path":"backups"}`))
	trashBad.RemoteAddr = "127.0.0.1:50000"
	trashBadRec := httptest.NewRecorder()
	handler.ServeHTTP(trashBadRec, trashBad)
	if trashBadRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-snapshot trash path, got %d %s", trashBadRec.Code, trashBadRec.Body.String())
	}

	// 3. ZIP download missing path returns 404, traversal returns 400
	zipMissing := httptest.NewRequest("GET", "/api/v1/backups/zip?accountId="+acct1+"&path=backups/.devices/none", nil)
	zipMissing.RemoteAddr = "127.0.0.1:50000"
	zipMissingRec := httptest.NewRecorder()
	handler.ServeHTTP(zipMissingRec, zipMissing)
	if zipMissingRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing zip path, got %d", zipMissingRec.Code)
	}
	zipTrav := httptest.NewRequest("GET", "/api/v1/backups/zip?accountId="+acct1+"&path=..\\secret", nil)
	zipTrav.RemoteAddr = "127.0.0.1:50000"
	zipTravRec := httptest.NewRecorder()
	handler.ServeHTTP(zipTravRec, zipTrav)
	if zipTravRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid backslash zip path, got %d", zipTravRec.Code)
	}
	zipCleanTrav := httptest.NewRequest("GET", "/api/v1/backups/zip?accountId="+acct1+"&path=../secret", nil)
	zipCleanTrav.RemoteAddr = "127.0.0.1:50000"
	zipCleanTravRec := httptest.NewRecorder()
	handler.ServeHTTP(zipCleanTravRec, zipCleanTrav)
	if zipCleanTravRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for confined non-existent zip path, got %d", zipCleanTravRec.Code)
	}

	// 4. Settings rejects invalid CIDR and self-locking CIDR
	badCidr := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(`{"allowCidrs":["not-a-cidr"]}`))
	badCidr.RemoteAddr = "127.0.0.1:50000"
	badCidrRec := httptest.NewRecorder()
	handler.ServeHTTP(badCidrRec, badCidr)
	if badCidrRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid CIDR, got %d", badCidrRec.Code)
	}
	lockoutCidr := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(`{"allowCidrs":["10.0.0.0/8"]}`))
	lockoutCidr.RemoteAddr = "127.0.0.1:50000"
	lockoutCidrRec := httptest.NewRecorder()
	handler.ServeHTTP(lockoutCidrRec, lockoutCidr)
	if lockoutCidrRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for self-locking CIDR, got %d %s", lockoutCidrRec.Code, lockoutCidrRec.Body.String())
	}

	// 5. Protocol settings defaults, validation, persistence & reload
	t.Setenv("DATA_DIR", filepath.Join(tmp, "cfgdata"))
	t.Setenv("BACKUP_DIR", filepath.Join(tmp, "cfgbk"))
	t.Setenv("RUN_DIR", filepath.Join(tmp, "cfgrun"))
	loadedCfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	if loadedCfg.Settings.Protocol != (config.ProtocolSettings{
		PeerIdleTimeoutSec:   3600,
		UnauthIdleTimeoutSec: 15,
		SMBActivityKeepalive: true,
		AsyncRemoveDirectory: true,
		HideNonMobilePeers:   false,
	}) {
		t.Fatalf("unexpected default protocol settings: %+v", loadedCfg.Settings.Protocol)
	}
	if err := loadedCfg.UpdateSettings(func(st *config.Settings) {
		st.Protocol.PeerIdleTimeoutSec = 0
		st.Protocol.SMBActivityKeepalive = false
		st.Protocol.HideNonMobilePeers = true
	}); err != nil {
		t.Fatalf("save protocol settings failed: %v", err)
	}
	reloadedCfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load reload failed: %v", err)
	}
	if reloadedCfg.Settings.Protocol.PeerIdleTimeoutSec != 0 || reloadedCfg.Settings.Protocol.SMBActivityKeepalive || !reloadedCfg.Settings.Protocol.HideNonMobilePeers || !reloadedCfg.Settings.Protocol.AsyncRemoveDirectory {
		t.Fatalf("unexpected reloaded protocol settings: %+v", reloadedCfg.Settings.Protocol)
	}

	badPeer := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(`{"protocol":{"peerIdleTimeoutSec":30,"unauthIdleTimeoutSec":15,"smbActivityKeepalive":true,"asyncRemoveDirectory":true,"hideNonMobilePeers":false}}`))
	badPeer.RemoteAddr = "127.0.0.1:50000"
	badPeerRec := httptest.NewRecorder()
	handler.ServeHTTP(badPeerRec, badPeer)
	if badPeerRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for peerIdleTimeoutSec=30, got %d %s", badPeerRec.Code, badPeerRec.Body.String())
	}

	badUnauth := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(`{"protocol":{"peerIdleTimeoutSec":3600,"unauthIdleTimeoutSec":2,"smbActivityKeepalive":true,"asyncRemoveDirectory":true,"hideNonMobilePeers":false}}`))
	badUnauth.RemoteAddr = "127.0.0.1:50000"
	badUnauthRec := httptest.NewRecorder()
	handler.ServeHTTP(badUnauthRec, badUnauth)
	if badUnauthRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unauthIdleTimeoutSec=2, got %d %s", badUnauthRec.Code, badUnauthRec.Body.String())
	}

	okProto := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(`{"protocol":{"peerIdleTimeoutSec":0,"unauthIdleTimeoutSec":20,"smbActivityKeepalive":true,"asyncRemoveDirectory":true,"hideNonMobilePeers":true}}`))
	okProto.RemoteAddr = "127.0.0.1:50000"
	okProtoRec := httptest.NewRecorder()
	handler.ServeHTTP(okProtoRec, okProto)
	if okProtoRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid protocol settings, got %d %s", okProtoRec.Code, okProtoRec.Body.String())
	}

	getSet := httptest.NewRequest("GET", "/api/v1/settings", nil)
	getSet.RemoteAddr = "127.0.0.1:50000"
	getSetRec := httptest.NewRecorder()
	handler.ServeHTTP(getSetRec, getSet)
	var gs struct {
		Protocol config.ProtocolSettings `json:"protocol"`
	}
	if err := json.Unmarshal(getSetRec.Body.Bytes(), &gs); err != nil {
		t.Fatalf("decode settings failed: %v", err)
	}
	if gs.Protocol.PeerIdleTimeoutSec != 0 || gs.Protocol.UnauthIdleTimeoutSec != 20 || !gs.Protocol.HideNonMobilePeers {
		t.Fatalf("unexpected GET settings protocol: %+v", gs.Protocol)
	}
}
