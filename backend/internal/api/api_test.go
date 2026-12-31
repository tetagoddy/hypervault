package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tetagoddy/hypervault/internal/accounts"
	"github.com/tetagoddy/hypervault/internal/auth"
	"github.com/tetagoddy/hypervault/internal/backup"
	"github.com/tetagoddy/hypervault/internal/config"
	"github.com/tetagoddy/hypervault/internal/diag"
	"github.com/tetagoddy/hypervault/internal/fuseview"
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
		HostIP:       "192.168.1.100",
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
	s1 := filepath.Join(dir1, "backups", "devices", "Phone1--11111111", ".AllBackup", "snap-old")
	s2 := filepath.Join(dir2, "backups", "devices", "Phone2--22222222", ".AllBackup", "snap-new")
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
	zipMissing := httptest.NewRequest("GET", "/api/v1/backups/zip?accountId="+acct1+"&path=backups/devices/none", nil)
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

func TestDriveCRUDCustomStorageDirAndExportEndpoints(t *testing.T) {
	tmp := t.TempDir()
	sharedDir := filepath.Join(tmp, "shared")
	_ = os.MkdirAll(sharedDir, 0o755)
	cfg := &config.Config{
		WebPort:      8868,
		KCPPortBase:  49521,
		SMBPortBase:  1446,
		SMBInnerBase: 24460,
		DataDir:      filepath.Join(tmp, "data"),
		BackupDir:    filepath.Join(tmp, "backups"),
		SharedDir:    sharedDir,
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
	defer acctMgr.Shutdown()
	fuseMgr := fuseview.NewManager()
	metaStore, _ := backup.NewMetaStore(cfg.DataDir)
	srv, err := NewServer(cfg, hub, authSvc, acctMgr, fuseMgr, metaStore)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()

	// Reject invalid custom storageDirName
	badDirReq := httptest.NewRequest("POST", "/api/v1/accounts", strings.NewReader(`{"label":"Bad","storageDirName":"../evil"}`))
	badDirReq.RemoteAddr = "127.0.0.1:50000"
	badDirRec := httptest.NewRecorder()
	handler.ServeHTTP(badDirRec, badDirReq)
	if badDirRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid storageDirName, got %d %s", badDirRec.Code, badDirRec.Body.String())
	}

	// Create account with valid custom storageDirName
	cReq := httptest.NewRequest("POST", "/api/v1/accounts", strings.NewReader(`{"label":"主力机","storageDirName":"MyPhone"}`))
	cReq.RemoteAddr = "127.0.0.1:50000"
	cRec := httptest.NewRecorder()
	handler.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("create account failed: %d %s", cRec.Code, cRec.Body.String())
	}
	var acct map[string]any
	_ = json.Unmarshal(cRec.Body.Bytes(), &acct)
	acctID := acct["id"].(string)
	if acct["storageDirName"] != "MyPhone" {
		t.Fatalf("expected storageDirName MyPhone, got %v", acct["storageDirName"])
	}

	// Reject duplicate custom storageDirName
	dupReq := httptest.NewRequest("POST", "/api/v1/accounts", strings.NewReader(`{"label":"Dup","storageDirName":"myphone"}`))
	dupReq.RemoteAddr = "127.0.0.1:50000"
	dupRec := httptest.NewRecorder()
	handler.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate storageDirName, got %d", dupRec.Code)
	}

	// Verify flat storage: root + shared returned initially
	rReq := httptest.NewRequest("GET", "/api/v1/drive/roots", nil)
	rReq.RemoteAddr = "127.0.0.1:50000"
	rRec := httptest.NewRecorder()
	handler.ServeHTTP(rRec, rReq)
	if rRec.Code != http.StatusOK {
		t.Fatalf("drive roots failed: %d %s", rRec.Code, rRec.Body.String())
	}
	var rootsOut struct {
		Roots           []map[string]any `json:"roots"`
		SharedAvailable bool             `json:"sharedAvailable"`
	}
	_ = json.Unmarshal(rRec.Body.Bytes(), &rootsOut)
	if !rootsOut.SharedAvailable || len(rootsOut.Roots) != 2 {
		t.Fatalf("expected 2 roots with sharedAvailable=true, got %+v", rootsOut)
	}
	if rootsOut.Roots[0]["id"] != "storage:"+acctID {
		t.Fatalf("expected flat storage root id storage:%s, got %+v", acctID, rootsOut.Roots[0])
	}

	// Test storage folder picker browse/mkdir + backups protection
	sbMk := httptest.NewRequest("POST", "/api/v1/storage/mkdir", strings.NewReader(`{"path":"","name":"Family"}`))
	sbMk.RemoteAddr = "127.0.0.1:50000"
	sbMkRec := httptest.NewRecorder()
	handler.ServeHTTP(sbMkRec, sbMk)
	if sbMkRec.Code != http.StatusCreated {
		t.Fatalf("storage mkdir failed: %d %s", sbMkRec.Code, sbMkRec.Body.String())
	}
	sbLs := httptest.NewRequest("GET", "/api/v1/storage/browse?path=", nil)
	sbLs.RemoteAddr = "127.0.0.1:50000"
	sbLsRec := httptest.NewRecorder()
	handler.ServeHTTP(sbLsRec, sbLs)
	if sbLsRec.Code != http.StatusOK || !strings.Contains(sbLsRec.Body.String(), `"Family"`) || !strings.Contains(sbLsRec.Body.String(), `"MyPhone"`) {
		t.Fatalf("storage browse unexpected: %d %s", sbLsRec.Code, sbLsRec.Body.String())
	}

	// Flat storage root protects backups/ folder and .AllBackup
	storageRootID := "storage:" + acctID
	for _, tc := range []struct {
		method string
		url    string
		body   string
		want   int
	}{
		{"GET", "/api/v1/drive/list?rootId=" + storageRootID + "&path=backups", "", http.StatusForbidden},
		{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + storageRootID + `","path":"","name":"backups"}`, http.StatusForbidden},
		{"DELETE", "/api/v1/drive/item?rootId=" + storageRootID + "&path=backups", "", http.StatusForbidden},
	} {
		req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
		req.RemoteAddr = "127.0.0.1:50000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("flat guard %s %s got %d want %d body=%s", tc.method, tc.url, rec.Code, tc.want, rec.Body.String())
		}
	}

	// Flat storage soft-delete moves item to unified recycle bin + restore brings it back
	mkFlat := httptest.NewRequest("POST", "/api/v1/drive/mkdir", strings.NewReader(`{"rootId":"`+storageRootID+`","path":"","name":"notes"}`))
	mkFlat.RemoteAddr = "127.0.0.1:50000"
	mkFlatRec := httptest.NewRecorder()
	handler.ServeHTTP(mkFlatRec, mkFlat)
	if mkFlatRec.Code != http.StatusCreated {
		t.Fatalf("mkdir flat notes failed: %d %s", mkFlatRec.Code, mkFlatRec.Body.String())
	}
	delFlat := httptest.NewRequest("DELETE", "/api/v1/drive/item?rootId="+storageRootID+"&path=notes", nil)
	delFlat.RemoteAddr = "127.0.0.1:50000"
	delFlatRec := httptest.NewRecorder()
	handler.ServeHTTP(delFlatRec, delFlat)
	if delFlatRec.Code != http.StatusOK || !strings.Contains(delFlatRec.Body.String(), `"trashed":true`) {
		t.Fatalf("expected soft delete to trash, got %d %s", delFlatRec.Code, delFlatRec.Body.String())
	}
	var delOut struct {
		TrashID string `json:"trashId"`
	}
	_ = json.Unmarshal(delFlatRec.Body.Bytes(), &delOut)
	trLs := httptest.NewRequest("GET", "/api/v1/trash", nil)
	trLs.RemoteAddr = "127.0.0.1:50000"
	trLsRec := httptest.NewRecorder()
	handler.ServeHTTP(trLsRec, trLs)
	if !strings.Contains(trLsRec.Body.String(), `"notes"`) || !strings.Contains(trLsRec.Body.String(), `"kind":"drive"`) {
		t.Fatalf("expected trashed drive item in /api/v1/trash, got %s", trLsRec.Body.String())
	}
	trRes := httptest.NewRequest("POST", "/api/v1/trash/restore", strings.NewReader(`{"accountId":"`+acctID+`","trashId":"`+delOut.TrashID+`"}`))
	trRes.RemoteAddr = "127.0.0.1:50000"
	trResRec := httptest.NewRecorder()
	handler.ServeHTTP(trResRec, trRes)
	if trResRec.Code != http.StatusOK {
		t.Fatalf("restore drive item failed: %d %s", trResRec.Code, trResRec.Body.String())
	}
	// Batch delete (permanent) cleans up notes
	bdReq := httptest.NewRequest("POST", "/api/v1/drive/batch-delete", strings.NewReader(`{"rootId":"`+storageRootID+`","paths":["notes"],"permanent":true}`))
	bdReq.RemoteAddr = "127.0.0.1:50000"
	bdRec := httptest.NewRecorder()
	handler.ServeHTTP(bdRec, bdReq)
	if bdRec.Code != http.StatusOK || !strings.Contains(bdRec.Body.String(), `"deleted":1`) {
		t.Fatalf("batch delete failed: %d %s", bdRec.Code, bdRec.Body.String())
	}

	rootID := "files:" + acctID
	// Mkdir
	mkReq := httptest.NewRequest("POST", "/api/v1/drive/mkdir", strings.NewReader(`{"rootId":"`+rootID+`","path":"","name":"docs"}`))
	mkReq.RemoteAddr = "127.0.0.1:50000"
	mkRec := httptest.NewRecorder()
	handler.ServeHTTP(mkRec, mkReq)
	if mkRec.Code != http.StatusCreated {
		t.Fatalf("mkdir failed: %d %s", mkRec.Code, mkRec.Body.String())
	}

	// Upload via streaming multipart
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("files", "hello.txt")
	_, _ = fw.Write([]byte("hello hypervault drive"))
	_ = mw.Close()
	upReq := httptest.NewRequest("POST", "/api/v1/drive/upload?rootId="+rootID+"&path=docs", &body)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.RemoteAddr = "127.0.0.1:50000"
	upRec := httptest.NewRecorder()
	handler.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("upload failed: %d %s", upRec.Code, upRec.Body.String())
	}

	// Preview text
	pvReq := httptest.NewRequest("GET", "/api/v1/drive/preview?rootId="+rootID+"&path=docs/hello.txt", nil)
	pvReq.RemoteAddr = "127.0.0.1:50000"
	pvRec := httptest.NewRecorder()
	handler.ServeHTTP(pvRec, pvReq)
	if pvRec.Code != http.StatusOK || pvRec.Body.String() != "hello hypervault drive" {
		t.Fatalf("preview failed: %d %s", pvRec.Code, pvRec.Body.String())
	}

	// Rename
	rnReq := httptest.NewRequest("POST", "/api/v1/drive/rename", strings.NewReader(`{"rootId":"`+rootID+`","path":"docs/hello.txt","newName":"renamed.txt"}`))
	rnReq.RemoteAddr = "127.0.0.1:50000"
	rnRec := httptest.NewRecorder()
	handler.ServeHTTP(rnRec, rnReq)
	if rnRec.Code != http.StatusOK {
		t.Fatalf("rename failed: %d %s", rnRec.Code, rnRec.Body.String())
	}

	// Traversal/root rename & delete guards (including ".." and "docs/..")
	for _, badPath := range []string{"", "..", "docs/.."} {
		rnRoot := httptest.NewRequest("POST", "/api/v1/drive/rename", strings.NewReader(`{"rootId":"`+rootID+`","path":"`+badPath+`","newName":"moved"}`))
		rnRoot.RemoteAddr = "127.0.0.1:50000"
		rnRootRec := httptest.NewRecorder()
		handler.ServeHTTP(rnRootRec, rnRoot)
		if rnRootRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 renaming root via %q, got %d %s", badPath, rnRootRec.Code, rnRootRec.Body.String())
		}
		delRoot := httptest.NewRequest("DELETE", "/api/v1/drive/item?rootId="+rootID+"&path="+badPath, nil)
		delRoot.RemoteAddr = "127.0.0.1:50000"
		delRootRec := httptest.NewRecorder()
		handler.ServeHTTP(delRootRec, delRoot)
		if delRootRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 deleting root via %q, got %d %s", badPath, delRootRec.Code, delRootRec.Body.String())
		}
	}
	// Ensure Files/ root still exists
	if fi, err := os.Stat(filepath.Join(cfg.BackupDir, "MyPhone", "Files")); err != nil || !fi.IsDir() {
		t.Fatalf("Files root missing after blocked rename/delete: %v", err)
	}

	// Hide in-progress .hv-upload-*.tmp files from drive listing
	tmpUpload := filepath.Join(cfg.BackupDir, "MyPhone", "Files", ".hv-upload-sample.tmp")
	_ = os.WriteFile(tmpUpload, []byte("partial"), 0o644)
	lsReq := httptest.NewRequest("GET", "/api/v1/drive/list?rootId="+rootID+"&path=", nil)
	lsReq.RemoteAddr = "127.0.0.1:50000"
	lsRec := httptest.NewRecorder()
	handler.ServeHTTP(lsRec, lsReq)
	if strings.Contains(lsRec.Body.String(), ".hv-upload-sample.tmp") {
		t.Fatalf("expected temp upload file hidden from listing, got %s", lsRec.Body.String())
	}

	// Upload colliding with existing directory returns 409 Conflict
	var colBody bytes.Buffer
	cmw := multipart.NewWriter(&colBody)
	cfw, _ := cmw.CreateFormFile("files", "docs")
	_, _ = cfw.Write([]byte("conflict"))
	_ = cmw.Close()
	colReq := httptest.NewRequest("POST", "/api/v1/drive/upload?rootId="+rootID+"&path=", &colBody)
	colReq.Header.Set("Content-Type", cmw.FormDataContentType())
	colReq.RemoteAddr = "127.0.0.1:50000"
	colRec := httptest.NewRecorder()
	handler.ServeHTTP(colRec, colReq)
	if colRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 uploading over existing dir, got %d %s", colRec.Code, colRec.Body.String())
	}

	// Delete file and folder first so Files/ is empty before testing device-synced roots
	delReq := httptest.NewRequest("DELETE", "/api/v1/drive/item?rootId="+rootID+"&path=docs/renamed.txt", nil)
	delReq.RemoteAddr = "127.0.0.1:50000"
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete file failed: %d %s", delRec.Code, delRec.Body.String())
	}
	_ = os.RemoveAll(filepath.Join(cfg.BackupDir, "MyPhone", "Files", "docs"))

	// Also verify device-synced Smart Storage root + system backup protection shield
	devRootID := "device:" + acctID + ":Phone--11111111"
	devSnapDir := filepath.Join(cfg.BackupDir, "MyPhone", "backups", "devices", "Phone--11111111", ".AllBackup", "snap1")
	_ = os.MkdirAll(devSnapDir, 0o755)
	_ = os.WriteFile(filepath.Join(devSnapDir, "descript.xml"), []byte("<MIUI-backup/>"), 0o644)
	drReq := httptest.NewRequest("GET", "/api/v1/drive/roots", nil)
	drReq.RemoteAddr = "127.0.0.1:50000"
	drRec := httptest.NewRecorder()
	handler.ServeHTTP(drRec, drReq)
	var drOut struct {
		Roots []struct {
			ID          string `json:"id"`
			Kind        string `json:"kind"`
			PhoneSynced bool   `json:"phoneSynced"`
		} `json:"roots"`
	}
	_ = json.Unmarshal(drRec.Body.Bytes(), &drOut)
	foundDev := false
	foundEmptyFiles := false
	for _, r := range drOut.Roots {
		if r.ID == devRootID && r.Kind == "device" && r.PhoneSynced {
			foundDev = true
		}
		if r.ID == "files:"+acctID {
			foundEmptyFiles = true
		}
	}
	if !foundDev || foundEmptyFiles {
		t.Fatalf("expected device root %s (phoneSynced=true) without empty Files root, got %+v", devRootID, drOut.Roots)
	}

	// Create user folder "test" in device root -> visible in drive, NOT in backups
	mkDev := httptest.NewRequest("POST", "/api/v1/drive/mkdir", strings.NewReader(`{"rootId":"`+devRootID+`","path":"","name":"test"}`))
	mkDev.RemoteAddr = "127.0.0.1:50000"
	mkDevRec := httptest.NewRecorder()
	handler.ServeHTTP(mkDevRec, mkDev)
	if mkDevRec.Code != http.StatusCreated {
		t.Fatalf("mkdir in device root failed: %d %s", mkDevRec.Code, mkDevRec.Body.String())
	}

	devLs := httptest.NewRequest("GET", "/api/v1/drive/list?rootId="+devRootID+"&path=", nil)
	devLs.RemoteAddr = "127.0.0.1:50000"
	devLsRec := httptest.NewRecorder()
	handler.ServeHTTP(devLsRec, devLs)
	if !strings.Contains(devLsRec.Body.String(), `"test"`) || strings.Contains(devLsRec.Body.String(), ".AllBackup") {
		t.Fatalf("expected test visible and .AllBackup hidden, got %s", devLsRec.Body.String())
	}

	bkReq := httptest.NewRequest("GET", "/api/v1/backups", nil)
	bkReq.RemoteAddr = "127.0.0.1:50000"
	bkRec := httptest.NewRecorder()
	handler.ServeHTTP(bkRec, bkReq)
	if strings.Contains(bkRec.Body.String(), `"name":"test"`) {
		t.Fatalf("user drive folder leaked into /api/v1/backups: %s", bkRec.Body.String())
	}

	// Protected dot paths (.AllBackup / .secret) must return 403; root download must return 400
	for _, tc := range []struct {
		method string
		url    string
		body   string
		want   int
	}{
		{"GET", "/api/v1/drive/list?rootId=" + devRootID + "&path=.AllBackup", "", http.StatusForbidden},
		{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + devRootID + `","path":"","name":".secret"}`, http.StatusForbidden},
		{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + devRootID + `","path":".AllBackup","name":"x"}`, http.StatusForbidden},
		{"POST", "/api/v1/drive/rename", `{"rootId":"` + devRootID + `","path":".AllBackup","newName":"moved"}`, http.StatusForbidden},
		{"POST", "/api/v1/drive/rename", `{"rootId":"` + devRootID + `","path":"test","newName":".hidden"}`, http.StatusForbidden},
		{"DELETE", "/api/v1/drive/item?rootId=" + devRootID + "&path=.AllBackup", "", http.StatusForbidden},
		{"GET", "/api/v1/drive/download?rootId=" + devRootID + "&path=.AllBackup", "", http.StatusForbidden},
		{"GET", "/api/v1/drive/download?rootId=" + devRootID + "&path=", "", http.StatusBadRequest},
		{"GET", "/api/v1/drive/preview?rootId=" + devRootID + "&path=.AllBackup/snap1/descript.xml", "", http.StatusForbidden},
	} {
		var rd *strings.Reader
		if tc.body != "" {
			rd = strings.NewReader(tc.body)
		} else {
			rd = strings.NewReader("")
		}
		req := httptest.NewRequest(tc.method, tc.url, rd)
		req.RemoteAddr = "127.0.0.1:50000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s got %d want %d body=%s", tc.method, tc.url, rec.Code, tc.want, rec.Body.String())
		}
	}

	// Upload into .AllBackup or dot-prefixed file at device root must return 403
	for _, tc := range []struct {
		path     string
		fileName string
		want     int
	}{
		{".AllBackup", "evil.txt", http.StatusForbidden},
		{"", ".secret", http.StatusForbidden},
		{"..", ".evil", http.StatusForbidden},
		{"test/..", ".evil", http.StatusForbidden},
		{"", ".hv-upload-fake.tmp", http.StatusBadRequest},
	} {
		var uBody bytes.Buffer
		umw := multipart.NewWriter(&uBody)
		ufw, _ := umw.CreateFormFile("files", tc.fileName)
		_, _ = ufw.Write([]byte("blocked"))
		_ = umw.Close()
		uReq := httptest.NewRequest("POST", "/api/v1/drive/upload?rootId="+devRootID+"&path="+tc.path, &uBody)
		uReq.Header.Set("Content-Type", umw.FormDataContentType())
		uReq.RemoteAddr = "127.0.0.1:50000"
		uRec := httptest.NewRecorder()
		handler.ServeHTTP(uRec, uReq)
		if uRec.Code != tc.want {
			t.Fatalf("upload path=%q file=%q got %d want %d body=%s", tc.path, tc.fileName, uRec.Code, tc.want, uRec.Body.String())
		}
	}

	// Adversarial bypass tests: path=".." / "test/..", reserved temp names, non-dir upload/mkdir, nonexistent mkdir parent
	for _, tc := range []struct {
		method string
		url    string
		body   string
		want   int
	}{
		{"GET", "/api/v1/drive/download?rootId=" + devRootID + "&path=..", "", http.StatusBadRequest},
		{"GET", "/api/v1/drive/download?rootId=" + devRootID + "&path=test/..", "", http.StatusBadRequest},
		{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + devRootID + `","path":"..","name":".evil"}`, http.StatusForbidden},
		{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + devRootID + `","path":"test/..","name":".evil"}`, http.StatusForbidden},
		{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + devRootID + `","path":"","name":".hv-upload-fake.tmp"}`, http.StatusBadRequest},
		{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + devRootID + `","path":"no-such-dir","name":"sub"}`, http.StatusNotFound},
		{"POST", "/api/v1/drive/rename", `{"rootId":"` + devRootID + `","path":"test","newName":".hv-upload-fake.tmp"}`, http.StatusBadRequest},
	} {
		req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
		req.RemoteAddr = "127.0.0.1:50000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("adversarial %s %s got %d want %d body=%s", tc.method, tc.url, rec.Code, tc.want, rec.Body.String())
		}
	}
	for _, p := range []string{"..", "test/.."} {
		lReq := httptest.NewRequest("GET", "/api/v1/drive/list?rootId="+devRootID+"&path="+p, nil)
		lReq.RemoteAddr = "127.0.0.1:50000"
		lRec := httptest.NewRecorder()
		handler.ServeHTTP(lRec, lReq)
		if lRec.Code != http.StatusOK || strings.Contains(lRec.Body.String(), ".AllBackup") {
			t.Fatalf("list path=%q leaked or failed: code=%d body=%s", p, lRec.Code, lRec.Body.String())
		}
	}

	// Upload into existing regular file path must return 400
	devRootFull := filepath.Join(cfg.BackupDir, "MyPhone", "backups", "devices", "Phone--11111111")
	_ = os.WriteFile(filepath.Join(devRootFull, "plain.txt"), []byte("hi"), 0o644)
	{
		var fBody bytes.Buffer
		fmw := multipart.NewWriter(&fBody)
		ffw, _ := fmw.CreateFormFile("files", "child.txt")
		_, _ = ffw.Write([]byte("x"))
		_ = fmw.Close()
		fReq := httptest.NewRequest("POST", "/api/v1/drive/upload?rootId="+devRootID+"&path=plain.txt", &fBody)
		fReq.Header.Set("Content-Type", fmw.FormDataContentType())
		fReq.RemoteAddr = "127.0.0.1:50000"
		fRec := httptest.NewRecorder()
		handler.ServeHTTP(fRec, fReq)
		if fRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 uploading into existing file, got %d %s", fRec.Code, fRec.Body.String())
		}
	}

	// Symlink to .AllBackup inside device root must return 403 across all endpoints
	symAB := filepath.Join(devRootFull, "link_ab")
	if err := os.Symlink(filepath.Join(devRootFull, ".AllBackup"), symAB); err == nil {
		for _, tc := range []struct {
			method string
			url    string
			body   string
		}{
			{"GET", "/api/v1/drive/list?rootId=" + devRootID + "&path=link_ab", ""},
			{"GET", "/api/v1/drive/preview?rootId=" + devRootID + "&path=link_ab/snap1/descript.xml", ""},
			{"GET", "/api/v1/drive/download?rootId=" + devRootID + "&path=link_ab", ""},
			{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + devRootID + `","path":"link_ab","name":"x"}`},
			{"POST", "/api/v1/drive/rename", `{"rootId":"` + devRootID + `","path":"link_ab","newName":"moved"}`},
			{"DELETE", "/api/v1/drive/item?rootId=" + devRootID + "&path=link_ab", ""},
		} {
			req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
			req.RemoteAddr = "127.0.0.1:50000"
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("symlink .AllBackup %s %s got %d want 403 body=%s", tc.method, tc.url, rec.Code, rec.Body.String())
			}
		}
		var suBody bytes.Buffer
		sumw := multipart.NewWriter(&suBody)
		sufw, _ := sumw.CreateFormFile("files", "evil.txt")
		_, _ = sufw.Write([]byte("blocked"))
		_ = sumw.Close()
		suReq := httptest.NewRequest("POST", "/api/v1/drive/upload?rootId="+devRootID+"&path=link_ab", &suBody)
		suReq.Header.Set("Content-Type", sumw.FormDataContentType())
		suReq.RemoteAddr = "127.0.0.1:50000"
		suRec := httptest.NewRecorder()
		handler.ServeHTTP(suRec, suReq)
		if suRec.Code != http.StatusForbidden {
			t.Fatalf("symlink .AllBackup upload got %d want 403 body=%s", suRec.Code, suRec.Body.String())
		}
		_ = os.Remove(symAB)
	}

	// Symlink to outside dir inside files: root must return 400
	outsideDir := t.TempDir()
	filesRootFull := filepath.Join(cfg.BackupDir, "MyPhone", "Files")
	symOut := filepath.Join(filesRootFull, "link_out")
	if err := os.Symlink(outsideDir, symOut); err == nil {
		for _, tc := range []struct {
			method string
			url    string
			body   string
		}{
			{"GET", "/api/v1/drive/list?rootId=" + rootID + "&path=link_out", ""},
			{"POST", "/api/v1/drive/mkdir", `{"rootId":"` + rootID + `","path":"link_out","name":"evil"}`},
		} {
			req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
			req.RemoteAddr = "127.0.0.1:50000"
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("symlink outside %s %s got %d want 400 body=%s", tc.method, tc.url, rec.Code, rec.Body.String())
			}
		}
		var soBody bytes.Buffer
		somw := multipart.NewWriter(&soBody)
		sofw, _ := somw.CreateFormFile("files", "evil.txt")
		_, _ = sofw.Write([]byte("blocked"))
		_ = somw.Close()
		soReq := httptest.NewRequest("POST", "/api/v1/drive/upload?rootId="+rootID+"&path=link_out", &soBody)
		soReq.Header.Set("Content-Type", somw.FormDataContentType())
		soReq.RemoteAddr = "127.0.0.1:50000"
		soRec := httptest.NewRecorder()
		handler.ServeHTTP(soRec, soReq)
		if soRec.Code != http.StatusBadRequest {
			t.Fatalf("symlink outside upload got %d want 400 body=%s", soRec.Code, soRec.Body.String())
		}
		_ = os.Remove(symOut)
	}
	_ = os.Remove(filepath.Join(devRootFull, "plain.txt"))

	// Pausing account keeps selftest accounts check non-error when engine is running
	pauseReq := httptest.NewRequest("PATCH", "/api/v1/accounts/"+acctID, strings.NewReader(`{"paused":true}`))
	pauseReq.RemoteAddr = "127.0.0.1:50000"
	pauseRec := httptest.NewRecorder()
	handler.ServeHTTP(pauseRec, pauseReq)
	if pauseRec.Code != http.StatusOK {
		t.Fatalf("pause account failed: %d %s", pauseRec.Code, pauseRec.Body.String())
	}
	stReq := httptest.NewRequest("GET", "/api/v1/diagnostics/selftest", nil)
	stReq.RemoteAddr = "127.0.0.1:50000"
	stRec := httptest.NewRecorder()
	handler.ServeHTTP(stRec, stReq)
	var stOut struct {
		Checks []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Detail string `json:"detail"`
		} `json:"checks"`
	}
	_ = json.Unmarshal(stRec.Body.Bytes(), &stOut)
	for _, c := range stOut.Checks {
		if c.ID == "accounts" && c.Status == "error" && !strings.Contains(c.Detail, "引擎:false") {
			t.Fatalf("expected paused account not to trigger SMB port error, got %+v", c)
		}
	}

	// export-app & merge-stream
	snapRel := "backups/devices/Phone--11111111/.AllBackup/snap1"
	snapFull := filepath.Join(cfg.BackupDir, "MyPhone", snapRel)
	_ = os.MkdirAll(snapFull, 0o755)
	_ = os.WriteFile(filepath.Join(snapFull, "Demo.bak.000"), []byte("part0"), 0o644)
	_ = os.WriteFile(filepath.Join(snapFull, "Demo.bak.001"), []byte("part1"), 0o644)
	_ = os.WriteFile(filepath.Join(snapFull, "Demo.split"), []byte("apk"), 0o644)
	_ = os.WriteFile(filepath.Join(snapFull, "descript.xml"), []byte(`<MIUI-backup><packages><package><packageName>com.demo</packageName><displayName>Demo</displayName><bakFile>Demo.bak</bakFile><splitFile>Demo.split</splitFile></package></packages></MIUI-backup>`), 0o644)

	msReq := httptest.NewRequest("GET", "/api/v1/backups/merge-stream?accountId="+acctID+"&path="+snapRel+"&baseName=Demo.bak", nil)
	msReq.RemoteAddr = "127.0.0.1:50000"
	msRec := httptest.NewRecorder()
	handler.ServeHTTP(msRec, msReq)
	if msRec.Code != http.StatusOK || msRec.Body.String() != "part0part1" || msRec.Header().Get("Content-Length") != "10" {
		t.Fatalf("merge-stream failed: code=%d cl=%s body=%q", msRec.Code, msRec.Header().Get("Content-Length"), msRec.Body.String())
	}

	exReq := httptest.NewRequest("GET", "/api/v1/backups/export-app?accountId="+acctID+"&path="+snapRel+"&fileName=Demo.bak", nil)
	exReq.RemoteAddr = "127.0.0.1:50000"
	exRec := httptest.NewRecorder()
	handler.ServeHTTP(exRec, exReq)
	if exRec.Code != http.StatusOK {
		t.Fatalf("export-app failed: %d %s", exRec.Code, exRec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(exRec.Body.Bytes()), int64(exRec.Body.Len()))
	if err != nil || len(zr.File) != 3 {
		t.Fatalf("export-app zip invalid: err=%v count=%d", err, len(zr.File))
	}
}

func TestHasActiveDevicePeer(t *testing.T) {
	pcOnly := []accounts.PeerInfo{{DeviceID: "pc01", DeviceType: 21}}
	otherPhone := []accounts.PeerInfo{{DeviceID: "bbbb2222", DeviceType: 1}}
	matchingPhone := []accounts.PeerInfo{{DeviceID: "pc01", DeviceType: 21}, {DeviceID: "AAAA1111", DeviceType: 1}}

	if hasActiveDevicePeer(pcOnly, "aaaa1111") {
		t.Fatal("PC-only peer must not trigger stalled snapshot alert")
	}
	if hasActiveDevicePeer(pcOnly, "") {
		t.Fatal("PC-only peer must not match empty deviceID")
	}
	if hasActiveDevicePeer(otherPhone, "aaaa1111") {
		t.Fatal("different phone peer must not match")
	}
	if !hasActiveDevicePeer(matchingPhone, "aaaa1111") {
		t.Fatal("matching phone peer (case-insensitive) should match")
	}
	if !hasActiveDevicePeer(otherPhone, "") {
		t.Fatal("non-PC peer should match when snapshot deviceID is empty")
	}
}
