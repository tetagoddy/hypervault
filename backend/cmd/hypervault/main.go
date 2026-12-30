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
	"github.com/hypervault-nas/hypervault/internal/notify"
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

	metaStore, err := backup.NewMetaStore(cfg.DataDir)
	if err != nil {
		log.Fatalf("hypervault meta store error: %v", err)
	}

	acctMgr := accounts.NewManager(cfg, hub)
	if err := acctMgr.LoadAndStart(); err != nil {
		hub.Error("accounts", "", "Account loader failed", map[string]any{"error": err.Error()})
	}

	collectSnapshots := func() []backup.Snapshot {
		var snaps []backup.Snapshot
		for _, acct := range acctMgr.List() {
			if dir, err := acctMgr.AccountBackupDir(acct.ID); err == nil {
				snaps = append(snaps, backup.ScanAccount(acct.ID, dir)...)
			}
		}
		metaStore.Apply(snaps)
		return snaps
	}

	// Establish initial baseline of completed snapshots to avoid startup false alerts.
	knownComplete := make(map[string]bool)
	for _, sn := range collectSnapshots() {
		if sn.Status == "complete" {
			knownComplete[sn.ID] = true
		}
	}

	// Background retention & event notification scheduler
	stopSched := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		var lastLowSpaceAlert time.Time
		for {
			select {
			case <-stopSched:
				return
			case now := <-ticker.C:
				st := cfg.GetSettings()
				snaps := collectSnapshots()

				if st.Webhook.Enabled && st.Webhook.OnBackupDone {
					for _, sn := range snaps {
						if sn.Status == "complete" && !knownComplete[sn.ID] {
							knownComplete[sn.ID] = true
							go func(s backup.Snapshot, wh config.WebhookConfig) {
								if err := notify.Send(wh, notify.Event{
									Type:      "backup_complete",
									Title:     "备份完成",
									Message:   fmt.Sprintf("%s 的备份快照 %s 已完成（%d 个文件）。", s.DeviceName, s.Name, s.FileCount),
									AccountID: s.AccountID,
									Device:    s.DeviceName,
									Timestamp: time.Now().UTC().Format(time.RFC3339),
								}); err != nil {
									hub.Warn("notify", s.AccountID, "Backup completion webhook failed", map[string]any{"error": err.Error()})
								}
							}(sn, st.Webhook)
						}
					}
				} else {
					for _, sn := range snaps {
						if sn.Status == "complete" {
							knownComplete[sn.ID] = true
						}
					}
				}

				if st.Webhook.Enabled && st.Webhook.OnLowSpace && st.LowSpaceWarnGB > 0 {
					if total, free := api.DiskUsageBytes(cfg.BackupDir); total > 0 && free < uint64(st.LowSpaceWarnGB)*1024*1024*1024 {
						if lastLowSpaceAlert.IsZero() || now.Sub(lastLowSpaceAlert) > 24*time.Hour {
							lastLowSpaceAlert = now
							freeGB := float64(free) / (1024 * 1024 * 1024)
							go func(wh config.WebhookConfig, fg float64, thr int) {
								if err := notify.Send(wh, notify.Event{
									Type:      "low_space",
									Title:     "备份空间不足提醒",
									Message:   fmt.Sprintf("存储目录当前仅剩 %.1f GB 可用，已低于设定阈值 %d GB。", fg, thr),
									Timestamp: time.Now().UTC().Format(time.RFC3339),
								}); err != nil {
									hub.Warn("notify", "", "Low-space webhook failed", map[string]any{"error": err.Error()})
								}
							}(st.Webhook, freeGB, st.LowSpaceWarnGB)
						}
					}
				}

				if !st.Retention.Enabled || st.Retention.ScheduleTime == "" {
					continue
				}
				today := now.Format("2006-01-02")
				hhmm := now.Format("15:04")
				if st.LastScheduled == today || hhmm != st.Retention.ScheduleTime {
					continue
				}
				res := retention.Execute(snaps, st.Retention, false, acctMgr.AccountBackupDir, fuseMgr.IsSourceActive)
				_ = cfg.UpdateSettings(func(s *config.Settings) { s.LastScheduled = today })
				hub.Info("retention", "", "Scheduled retention sweep finished", map[string]any{
					"candidates": len(res.Candidates),
					"freedBytes": res.FreedBytes,
				})
				if st.Webhook.Enabled && st.Webhook.OnRetentionRun && len(res.Candidates) > 0 {
					go func(wh config.WebhookConfig, cnt int, freed int64) {
						_ = notify.Send(wh, notify.Event{
							Type:      "retention_run",
							Title:     "定时保留清理完成",
							Message:   fmt.Sprintf("已清理 %d 个过期备份快照，释放空间 %.2f GB。", cnt, float64(freed)/(1024*1024*1024)),
							Timestamp: time.Now().UTC().Format(time.RFC3339),
						})
					}(st.Webhook, len(res.Candidates), res.FreedBytes)
				}
			}
		}
	}()

	srv, err := api.NewServer(cfg, hub, authSvc, acctMgr, fuseMgr, metaStore)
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
