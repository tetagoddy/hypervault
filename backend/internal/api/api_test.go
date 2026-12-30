package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
