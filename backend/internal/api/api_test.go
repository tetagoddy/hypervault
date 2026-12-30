package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hypervault-nas/hypervault/internal/accounts"
	"github.com/hypervault-nas/hypervault/internal/auth"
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
	srv, err := NewServer(cfg, hub, authSvc, acctMgr, fuseMgr)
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
