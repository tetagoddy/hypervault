package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hypervault-nas/hypervault/internal/accounts"
	"github.com/hypervault-nas/hypervault/internal/api"
	"github.com/hypervault-nas/hypervault/internal/auth"
	"github.com/hypervault-nas/hypervault/internal/backup"
	"github.com/hypervault-nas/hypervault/internal/config"
	"github.com/hypervault-nas/hypervault/internal/diag"
	"github.com/hypervault-nas/hypervault/internal/fuseview"
	"github.com/hypervault-nas/hypervault/internal/retention"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("hypervault config error: %v", err)
	}
	hub := diag.NewHub(2000)
	hub.Info("system", "", fmt.Sprintf("HyperVault v%s starting", config.Version), map[string]any{
		"webPort":     cfg.WebPort,
		"kcpPortBase": cfg.KCPPortBase,
		"smbPortBase": cfg.SMBPortBase,
		"runDir":      cfg.RunDir,
	})

	authSvc, err := auth.NewService(cfg.DataDir)
	if err != nil {
		log.Fatalf("hypervault auth init error: %v", err)
	}

	fuseMgr := fuseview.NewManager()
	avail, reason := fuseMgr.Status()
	if avail {
		hub.Info("fuse", "", "FUSE /dev/fuse ready for cross-device read-only restore", nil)
	} else {
		hub.Warn("fuse", "", "FUSE unavailable, running in degraded mode", map[string]any{"reason": reason})
	}

	acctMgr := accounts.NewManager(cfg, hub)
	if err := acctMgr.LoadAndStart(); err != nil {
		hub.Error("accounts", "", "Account loader failed", map[string]any{"error": err.Error()})
	}

	// Background retention scheduler
	stopSched := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stopSched:
				return
			case now := <-ticker.C:
				st := cfg.GetSettings()
				if !st.Retention.Enabled || st.Retention.ScheduleTime == "" {
					continue
				}
				today := now.Format("2006-01-02")
				hhmm := now.Format("15:04")
				if st.LastScheduled == today || hhmm != st.Retention.ScheduleTime {
					continue
				}
				var snaps []backup.Snapshot
				for _, acct := range acctMgr.List() {
					if dir, err := acctMgr.AccountBackupDir(acct.ID); err == nil {
						snaps = append(snaps, backup.ScanAccount(acct.ID, dir)...)
					}
				}
				res := retention.Execute(snaps, st.Retention, false, acctMgr.AccountBackupDir, fuseMgr.IsSourceActive)
				_ = cfg.UpdateSettings(func(s *config.Settings) { s.LastScheduled = today })
				hub.Info("retention", "", "Scheduled retention sweep finished", map[string]any{
					"candidates": len(res.Candidates),
					"freedBytes": res.FreedBytes,
				})
			}
		}
	}()

	srv, err := api.NewServer(cfg, hub, authSvc, acctMgr, fuseMgr)
	if err != nil {
		log.Fatalf("hypervault api init error: %v", err)
	}

	httpServer := &http.Server{
		Addr:              fmt.Sprintf("0.0.0.0:%d", cfg.WebPort),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		log.Printf("HyperVault v%s listening on http://0.0.0.0:%d", config.Version, cfg.WebPort)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-sigCh
	hub.Info("system", "", "Graceful shutdown initiated", nil)
	close(stopSched)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	fuseMgr.Shutdown()
	acctMgr.Shutdown()
	hub.Info("system", "", "HyperVault stopped cleanly", nil)
}
