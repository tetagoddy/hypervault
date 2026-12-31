package accounts

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tetagoddy/hypervault/internal/backup"
	"github.com/tetagoddy/hypervault/internal/config"
	"github.com/tetagoddy/hypervault/internal/diag"
	"github.com/tetagoddy/hypervault/internal/samba"
)

// PeerInfo represents an online/discovered HyperOS phone bound to an account.
type PeerInfo struct {
	IP            string `json:"ip"`
	Port          int    `json:"port"`
	DeviceID      string `json:"deviceId"`
	DeviceType    int    `json:"deviceType"`
	Name          string `json:"name"`
	MarketName    string `json:"marketName"`
	Model         string `json:"model"`
	OSVersion     string `json:"osVersion"`
	Authenticated bool   `json:"authenticated"`
	LastSeen      int64  `json:"lastSeen"`
}

// Record is the persisted metadata for one Xiaomi account slot.
type Record struct {
	ID              string   `json:"id"`
	Label           string   `json:"label"`
	Slot            int      `json:"slot"`
	StorageDirName  string   `json:"storageDirName"`
	DisplayName     string   `json:"displayName"`
	DirectedTargets []string `json:"directedTargets"`
	Paused          bool     `json:"paused"`
	CreatedAt       string   `json:"createdAt"`
}

// QRState tracks an active Xiaomi Passport QR login session.
type QRState struct {
	Active         bool   `json:"active"`
	State          string `json:"state"` // idle, waiting, scanned, confirmed, failed, cancelled
	QRURL          string `json:"qrUrl,omitempty"`
	LoginURL       string `json:"loginUrl,omitempty"`
	ExpiresSeconds int    `json:"expiresSeconds,omitempty"`
	Error          string `json:"error,omitempty"`
}

// StatusView is the API representation of one account.
type StatusView struct {
	Record
	KCPPort       int            `json:"kcpPort"`
	SMBPort       int            `json:"smbPort"`
	SMBInnerPort  int            `json:"smbInnerPort"`
	SMBRunning    bool           `json:"smbRunning"`
	Authenticated bool           `json:"authenticated"`
	EngineRunning bool           `json:"engineRunning"`
	UserIDMasked  string         `json:"userIdMasked,omitempty"`
	DIDShort      string         `json:"didShort,omitempty"`
	HasCerts      bool           `json:"hasCerts"`
	Peers         []PeerInfo     `json:"peers"`
	QR            QRState        `json:"qr"`
	SMBRxBytes    uint64         `json:"smbRxBytes"`
	SMBTxBytes    uint64         `json:"smbTxBytes"`
	SMBRxRate     uint64         `json:"smbRxRate"`
	SMBTxRate     uint64         `json:"smbTxRate"`
	Extra         map[string]any `json:"extra,omitempty"`
}

type runtime struct {
	rec           Record
	smb           *samba.Instance
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	stdinMu       sync.Mutex
	mu            sync.RWMutex
	authenticated bool
	engineRunning bool
	userIDMasked  string
	didShort      string
	hasCerts      bool
	peers         []PeerInfo
	qr            QRState
	lastRx        uint64
	lastTx        uint64
	rxRate        uint64
	txRate        uint64
	lastSample    time.Time
	stopCh        chan struct{}
	stopOnce      sync.Once
	cloudDelCh    chan struct{}
	shutdownAckCh chan struct{}
}

// Manager concurrently supervises multiple Xiaomi accounts, each with isolated
// DID/certificates, backup directory, KCP port, SMB port, and /run/hypervault smbd.
type Manager struct {
	cfg      *config.Config
	diag     *diag.Hub
	mu       sync.RWMutex
	runtimes map[string]*runtime
	stopCh   chan struct{}
}

func NewManager(cfg *config.Config, hub *diag.Hub) *Manager {
	return &Manager{
		cfg:      cfg,
		diag:     hub,
		runtimes: make(map[string]*runtime),
		stopCh:   make(chan struct{}),
	}
}

func (m *Manager) indexPath() string {
	return filepath.Join(m.cfg.DataDir, "accounts.json")
}

func (m *Manager) LoadAndStart() error {
	raw, err := os.ReadFile(m.indexPath())
	if err == nil {
		var list []Record
		if err := json.Unmarshal(raw, &list); err == nil {
			for _, rec := range list {
				if err := m.startAccount(rec); err != nil {
					m.diag.Error("accounts", rec.ID, "Failed to start account runtime", map[string]any{"error": err.Error()})
				}
			}
		}
	}
	go m.rateLoop()
	return nil
}

func (m *Manager) saveIndexLocked() error {
	list := make([]Record, 0, len(m.runtimes))
	for _, rt := range m.runtimes {
		rt.mu.RLock()
		list = append(list, rt.rec)
		rt.mu.RUnlock()
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Slot < list[j].Slot })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.indexPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.indexPath())
}

func (m *Manager) nextSlotLocked() int {
	used := map[int]bool{}
	for _, rt := range m.runtimes {
		used[rt.rec.Slot] = true
	}
	for s := 0; s < 256; s++ {
		if !used[s] {
			return s
		}
	}
	return len(m.runtimes)
}

func randomID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var ErrInvalidInput = errors.New("invalid account input")
var safeStorageDirRe = regexp.MustCompile(`^[A-Za-z0-9_\p{Han} -]+$`)

// SanitizeStorageDirName validates an optional custom storage directory relative to STORAGE_DIR.
// Supports "" (auto), "." (root directly), or nested relative paths like "Family/Phone".
func SanitizeStorageDirName(raw string) (string, error) {
	name := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if name == "" {
		return "", nil
	}
	if name == "." || name == "/" {
		return ".", nil
	}
	name = strings.Trim(name, "/")
	if name == "" {
		return ".", nil
	}
	if len([]rune(name)) > 128 {
		return "", fmt.Errorf("%w: 存储目录路径不能超过 128 个字符", ErrInvalidInput)
	}
	parts := strings.Split(name, "/")
	if len(parts) > 4 {
		return "", fmt.Errorf("%w: 目录层级最多支持 4 级", ErrInvalidInput)
	}
	cleanedParts := make([]string, 0, len(parts))
	for i, seg := range parts {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") ||
			strings.ContainsAny(seg, `:`+"\x00") || !safeStorageDirRe.MatchString(seg) {
			return "", fmt.Errorf("%w: 目录名仅支持中英文、数字、下划线、短横线和空格，且不能以点开头", ErrInvalidInput)
		}
		seg = strings.Trim(seg, " -_")
		if seg == "" {
			return "", fmt.Errorf("%w: 目录名不能为空", ErrInvalidInput)
		}
		if len([]rune(seg)) > 64 {
			return "", fmt.Errorf("%w: 单级目录名不能超过 64 个字符", ErrInvalidInput)
		}
		if i == 0 && strings.EqualFold(seg, "backups") {
			return "", fmt.Errorf("%w: backups 为系统备份保留目录，请选择其他目录名或直接使用根目录", ErrInvalidInput)
		}
		cleanedParts = append(cleanedParts, seg)
	}
	return strings.Join(cleanedParts, "/"), nil
}

func storageDirsConflict(a, b string) bool {
	na := strings.ToLower(strings.Trim(strings.ReplaceAll(a, `\`, "/"), "/"))
	nb := strings.ToLower(strings.Trim(strings.ReplaceAll(b, `\`, "/"), "/"))
	if na == "." || nb == "." || na == "" || nb == "" {
		return true
	}
	return na == nb || strings.HasPrefix(na, nb+"/") || strings.HasPrefix(nb, na+"/")
}

func (m *Manager) accountRootPath(storageDirName string) string {
	if storageDirName == "." || storageDirName == "" {
		return filepath.Clean(m.cfg.BackupDir)
	}
	return filepath.Join(m.cfg.BackupDir, filepath.FromSlash(storageDirName))
}

func (m *Manager) AccountBackupDir(accountID string) (string, error) {
	m.mu.RLock()
	rt, ok := m.runtimes[accountID]
	m.mu.RUnlock()
	if !ok {
		return "", errors.New("account not found")
	}
	rt.mu.RLock()
	dir := m.accountRootPath(rt.rec.StorageDirName)
	rt.mu.RUnlock()
	return dir, nil
}

func (m *Manager) AccountFilesDir(accountID string) (string, error) {
	dir, err := m.AccountBackupDir(accountID)
	if err != nil {
		return "", err
	}
	filesDir := filepath.Join(dir, "Files")
	if err := os.MkdirAll(filesDir, 0o775); err != nil {
		return "", err
	}
	return filesDir, nil
}

func (m *Manager) AccountRunBase(accountID string) (string, error) {
	m.mu.RLock()
	rt, ok := m.runtimes[accountID]
	m.mu.RUnlock()
	if !ok {
		return "", errors.New("account not found")
	}
	return rt.smb.RunBase, nil
}

func (m *Manager) Create(label, displayName, storageDirName string) (StatusView, error) {
	cleanDir, err := SanitizeStorageDirName(storageDirName)
	if err != nil {
		return StatusView{}, err
	}

	m.mu.Lock()
	id := "acct-" + randomID()
	slot := m.nextSlotLocked()
	if label == "" {
		label = fmt.Sprintf("小米账号 #%d", slot+1)
	}
	if displayName == "" {
		displayName = m.cfg.GetSettings().DisplayName
	}
	dirName := id
	if cleanDir != "" {
		for _, rt := range m.runtimes {
			if storageDirsConflict(rt.rec.StorageDirName, cleanDir) {
				m.mu.Unlock()
				return StatusView{}, fmt.Errorf("%w: 存储目录 %q 与其他账号目录冲突", ErrInvalidInput, cleanDir)
			}
		}
		dirName = cleanDir
	}
	rec := Record{
		ID:              id,
		Label:           label,
		Slot:            slot,
		StorageDirName:  dirName,
		DisplayName:     displayName,
		DirectedTargets: []string{},
		Paused:          false,
		CreatedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	m.mu.Unlock()

	if err := m.startAccount(rec); err != nil {
		return StatusView{}, err
	}
	m.mu.Lock()
	err = m.saveIndexLocked()
	m.mu.Unlock()
	if err != nil {
		return StatusView{}, err
	}
	m.diag.Info("accounts", id, "Created new isolated account slot", map[string]any{
		"slot":           slot,
		"storageDirName": dirName,
		"kcpPort":        m.cfg.KCPPortBase + slot,
		"smbPort":        m.cfg.SMBPortBase + slot,
	})
	return m.Get(id)
}

func resolveSMBUser() string {
	u, err := user.Current()
	if err == nil && strings.TrimSpace(u.Username) != "" {
		name := strings.TrimSpace(u.Username)
		if idx := strings.LastIndex(name, `\`); idx >= 0 {
			name = name[idx+1:]
		}
		if name != "" {
			return name
		}
	}
	return "hypervault"
}

func (m *Manager) startAccount(rec Record) error {
	backupRoot := m.accountRootPath(rec.StorageDirName)
	backupsDir := filepath.Join(backupRoot, "backups")
	if err := os.MkdirAll(backupsDir, 0o775); err != nil {
		return err
	}
	legacyDevices := filepath.Join(backupsDir, ".devices")
	newDevices := filepath.Join(backupsDir, "devices")
	if fi, err := os.Lstat(legacyDevices); err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.IsDir() {
		if nfi, nerr := os.Lstat(newDevices); nerr == nil && nfi.Mode()&os.ModeSymlink == 0 && nfi.IsDir() {
			if entries, rerr := os.ReadDir(newDevices); rerr == nil && len(entries) == 0 {
				_ = os.Remove(newDevices)
			}
		}
		if _, err := os.Stat(newDevices); os.IsNotExist(err) {
			if err := os.Rename(legacyDevices, newDevices); err != nil {
				m.diag.Warn("accounts", rec.ID, "Failed to migrate legacy .devices directory", map[string]any{"error": err.Error()})
			} else {
				m.diag.Info("accounts", rec.ID, "Migrated legacy .devices directory to devices", nil)
			}
		}
	}
	if !backup.HasLegacyDevices(backupRoot) {
		if err := backup.EnsureFlatLayout(backupRoot); err != nil {
			m.diag.Warn("accounts", rec.ID, "Failed to initialize flat backup layout", map[string]any{"error": err.Error()})
		}
	}
	smbUser := resolveSMBUser()
	publicSMB := m.cfg.SMBPortBase + rec.Slot
	innerSMB := m.cfg.SMBInnerBase + rec.Slot
	kcpPort := m.cfg.KCPPortBase + rec.Slot

	smbInst, err := samba.NewInstance(rec.ID, m.cfg.RunDir, backupRoot, smbUser, publicSMB, innerSMB, func(level, msg string, data map[string]any) {
		m.diag.Log(level, "samba", rec.ID, msg, data)
	})
	if err != nil {
		return err
	}
	if m.cfg.SharedDirAvailable() {
		smbInst.SetSharedPath(m.cfg.SharedDir)
	}
	if err := smbInst.StartWithPaused(rec.Paused); err != nil {
		return err
	}

	rt := &runtime{
		rec:        rec,
		smb:        smbInst,
		qr:         QRState{State: "idle"},
		lastSample:    time.Now(),
		stopCh:        make(chan struct{}),
		cloudDelCh:    make(chan struct{}, 1),
		shutdownAckCh: make(chan struct{}, 1),
	}

	m.mu.Lock()
	m.runtimes[rec.ID] = rt
	m.mu.Unlock()

	go m.superviseEngine(rt, kcpPort)
	return nil
}

func (m *Manager) superviseEngine(rt *runtime, kcpPort int) {
	backoff := time.Second
	for {
		select {
		case <-m.stopCh:
			return
		case <-rt.stopCh:
			return
		default:
		}
		startedAt := time.Now()
		waitCh := m.launchEngine(rt, kcpPort)
		if waitCh != nil {
			err := <-waitCh
			if time.Since(startedAt) > 30*time.Second {
				backoff = time.Second
			}
			select {
			case <-m.stopCh:
				return
			case <-rt.stopCh:
				return
			default:
			}
			if err != nil {
				m.diag.Warn("engine", rt.rec.ID, fmt.Sprintf("Protocol engine exited (%v), restarting", err), nil)
			} else {
				m.diag.Warn("engine", rt.rec.ID, "Protocol engine stopped unexpectedly, restarting", nil)
			}
		}
		select {
		case <-m.stopCh:
			return
		case <-rt.stopCh:
			return
		case <-time.After(backoff):
			if backoff < 15*time.Second {
				backoff *= 2
			}
		}
	}
}

func (m *Manager) launchEngine(rt *runtime, kcpPort int) <-chan error {
	rt.mu.RLock()
	rec := rt.rec
	targets := append([]string(nil), rt.rec.DirectedTargets...)
	rt.mu.RUnlock()

	backupRoot := m.accountRootPath(rec.StorageDirName)
	proto := m.cfg.GetSettings().Protocol
	unauthSec := proto.UnauthIdleTimeoutSec
	if unauthSec < 5 {
		unauthSec = 15
	}
	args := []string{
		"-m", "hypervault_engine.cli",
		"--account-id", rec.ID,
		"--data-dir", m.cfg.DataDir,
		"--backup-root", backupRoot,
		"--kcp-port", strconv.Itoa(kcpPort),
		"--host-ip", m.cfg.HostIP,
		"--display-name", rec.DisplayName,
		"--smb-user", rt.smb.User,
		"--smb-password", rt.smb.Password,
		"--smb-port", strconv.Itoa(rt.smb.PublicPort),
		"--peer-idle-timeout", strconv.Itoa(proto.PeerIdleTimeoutSec),
		"--unauth-idle-timeout", strconv.Itoa(unauthSec),
	}
	if !proto.AsyncRemoveDirectory {
		args = append(args, "--sync-remove-dir")
	}
	if rec.Paused {
		args = append(args, "--paused")
	}
	if m.cfg.SharedDirAvailable() {
		args = append(args, "--extra-share", "Shared")
	}
	for _, t := range targets {
		args = append(args, "--directed-target", t)
	}

	cmd := exec.Command(m.cfg.PythonBin, args...)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+m.cfg.EngineDir, "PYTHONUNBUFFERED=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		m.diag.Error("engine", rt.rec.ID, "stdin pipe failed", map[string]any{"error": err.Error()})
		return nil
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.diag.Error("engine", rt.rec.ID, "stdout pipe failed", map[string]any{"error": err.Error()})
		return nil
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		m.diag.Error("engine", rt.rec.ID, "stderr pipe failed", map[string]any{"error": err.Error()})
		return nil
	}
	if err := cmd.Start(); err != nil {
		m.diag.Error("engine", rt.rec.ID, "Failed to start Python protocol engine", map[string]any{"error": err.Error()})
		return nil
	}

	rt.stdinMu.Lock()
	rt.stdin = stdin
	rt.stdinMu.Unlock()

	rt.mu.Lock()
	rt.cmd = cmd
	rt.engineRunning = true
	rt.mu.Unlock()

	done := make(chan error, 1)
	go m.readEngineStdout(rt, stdout)
	go m.readEngineStderr(rt, stderr)
	go func() {
		err := cmd.Wait()
		rt.stdinMu.Lock()
		if rt.stdin == stdin {
			rt.stdin = nil
		}
		rt.stdinMu.Unlock()
		rt.mu.Lock()
		rt.engineRunning = false
		rt.mu.Unlock()
		done <- err
	}()
	return done
}

func (m *Manager) sendCmd(rt *runtime, cmd map[string]any) error {
	raw, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		rt.stdinMu.Lock()
		w := rt.stdin
		if w != nil {
			_, err = w.Write(append(raw, '\n'))
			rt.stdinMu.Unlock()
			return err
		}
		rt.stdinMu.Unlock()
		if time.Now().After(deadline) {
			return errors.New("protocol engine stdin unavailable")
		}
		select {
		case <-m.stopCh:
			return errors.New("account manager shutting down")
		case <-rt.stopCh:
			return errors.New("account stopped")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (m *Manager) readEngineStdout(rt *runtime, r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var evt struct {
			TS        int64          `json:"ts"`
			Event     string         `json:"event"`
			AccountID string         `json:"accountId"`
			Data      map[string]any `json:"data"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &evt); err != nil {
			continue
		}
		m.handleEngineEvent(rt, evt.Event, evt.Data)
	}
}

func (m *Manager) readEngineStderr(rt *runtime, r io.Reader) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		m.diag.Warn("engine-stderr", rt.rec.ID, scanner.Text(), nil)
	}
}

func (m *Manager) handleEngineEvent(rt *runtime, event string, data map[string]any) {
	rt.mu.Lock()
	switch event {
	case "ready", "status":
		if v, ok := data["authenticated"].(bool); ok {
			rt.authenticated = v
		}
		if id, ok := data["identity"].(map[string]any); ok {
			if ds, ok := id["didShort"].(string); ok {
				rt.didShort = ds
			}
			c2, _ := id["hasCert2"].(bool)
			c3, _ := id["hasCert3"].(bool)
			rt.hasCerts = c2 && c3
		}
		if sess, ok := data["session"].(map[string]any); ok {
			if u, ok := sess["userIdMasked"].(string); ok {
				rt.userIDMasked = u
			}
		}
		if rawPeers, ok := data["peers"].([]any); ok {
			b, _ := json.Marshal(rawPeers)
			var peers []PeerInfo
			if json.Unmarshal(b, &peers) == nil {
				rt.peers = peers
			}
		}
	case "qr_challenge":
		qrURL, _ := data["qrUrl"].(string)
		loginURL, _ := data["loginUrl"].(string)
		expF, _ := data["expiresSeconds"].(float64)
		rt.qr = QRState{Active: true, State: "waiting", QRURL: qrURL, LoginURL: loginURL, ExpiresSeconds: int(expF)}
	case "qr_scanned":
		rt.qr.State = "scanned"
	case "qr_confirmed":
		rt.qr = QRState{Active: false, State: "confirmed"}
		if u, ok := data["userIdMasked"].(string); ok {
			rt.userIDMasked = u
		}
	case "certs_enrolled":
		rt.hasCerts = true
		if ds, ok := data["didShort"].(string); ok {
			rt.didShort = ds
		}
	case "qr_cancelled":
		rt.qr = QRState{Active: false, State: "cancelled"}
	case "qr_failed":
		errStr, _ := data["error"].(string)
		rt.qr = QRState{Active: false, State: "failed", Error: errStr}
	case "cloud_device_deleted":
		select {
		case rt.cloudDelCh <- struct{}{}:
		default:
		}
	case "shutdown_ack":
		select {
		case rt.shutdownAckCh <- struct{}{}:
		default:
		}
	}
	rt.mu.Unlock()

	level := "info"
	if event == "qr_failed" || event == "auth_failed" || event == "session_error" {
		level = "error"
	} else if event == "mesh_error" || event == "rpc_checksum_error" {
		level = "warn"
	}
	m.diag.Log(level, "protocol", rt.rec.ID, event, data)
}

func (m *Manager) rateLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	keepaliveTick := 0
	for {
		select {
		case <-m.stopCh:
			return
		case now := <-ticker.C:
			keepaliveTick++
			doKeepalive := keepaliveTick >= 10 && m.cfg.GetSettings().Protocol.SMBActivityKeepalive
			if keepaliveTick >= 10 {
				keepaliveTick = 0
			}
			m.mu.RLock()
			list := make([]*runtime, 0, len(m.runtimes))
			for _, rt := range m.runtimes {
				list = append(list, rt)
			}
			m.mu.RUnlock()

			for _, rt := range list {
				rx, tx := rt.smb.Bytes()
				rt.mu.Lock()
				dt := now.Sub(rt.lastSample).Seconds()
				if dt > 0 {
					if rx >= rt.lastRx {
						rt.rxRate = uint64(float64(rx-rt.lastRx) / dt)
					}
					if tx >= rt.lastTx {
						rt.txRate = uint64(float64(tx-rt.lastTx) / dt)
					}
				}
				rt.lastRx = rx
				rt.lastTx = tx
				rt.lastSample = now
				engineUp := rt.engineRunning
				rt.mu.Unlock()

				if doKeepalive && engineUp {
					if ips := rt.smb.ActivePeerIPs(15 * time.Second); len(ips) > 0 {
						go func(r *runtime, active []string) {
							_ = m.sendCmd(r, map[string]any{"cmd": "smb_keepalive", "ips": active})
						}(rt, ips)
					}
				}
			}
		}
	}
}

func (m *Manager) ApplyProtocolSettings(p config.ProtocolSettings) {
	m.mu.RLock()
	list := make([]*runtime, 0, len(m.runtimes))
	for _, rt := range m.runtimes {
		list = append(list, rt)
	}
	m.mu.RUnlock()
	cmd := map[string]any{
		"cmd":                 "update_protocol",
		"peer_idle_timeout":   p.PeerIdleTimeoutSec,
		"unauth_idle_timeout": p.UnauthIdleTimeoutSec,
		"async_remove_dir":    p.AsyncRemoveDirectory,
	}
	for _, rt := range list {
		_ = m.sendCmd(rt, cmd)
	}
}

func (m *Manager) viewOf(rt *runtime) StatusView {
	rx, tx := rt.smb.Bytes()
	hideNonMobile := m.cfg.GetSettings().Protocol.HideNonMobilePeers
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	peers := make([]PeerInfo, 0, len(rt.peers))
	for _, p := range rt.peers {
		if hideNonMobile && p.DeviceType == 21 {
			continue
		}
		peers = append(peers, p)
	}
	return StatusView{
		Record:        rt.rec,
		KCPPort:       m.cfg.KCPPortBase + rt.rec.Slot,
		SMBPort:       rt.smb.PublicPort,
		SMBInnerPort:  rt.smb.InnerPort,
		SMBRunning:    rt.smb.IsRunning(),
		Authenticated: rt.authenticated,
		EngineRunning: rt.engineRunning,
		UserIDMasked:  rt.userIDMasked,
		DIDShort:      rt.didShort,
		HasCerts:      rt.hasCerts,
		Peers:         peers,
		QR:            rt.qr,
		SMBRxBytes:    rx,
		SMBTxBytes:    tx,
		SMBRxRate:     rt.rxRate,
		SMBTxRate:     rt.txRate,
	}
}

func (m *Manager) List() []StatusView {
	m.mu.RLock()
	list := make([]*runtime, 0, len(m.runtimes))
	for _, rt := range m.runtimes {
		list = append(list, rt)
	}
	m.mu.RUnlock()
	out := make([]StatusView, 0, len(list))
	for _, rt := range list {
		out = append(out, m.viewOf(rt))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slot < out[j].Slot })
	return out
}

func (m *Manager) Get(id string) (StatusView, error) {
	m.mu.RLock()
	rt, ok := m.runtimes[id]
	m.mu.RUnlock()
	if !ok {
		return StatusView{}, errors.New("account not found")
	}
	return m.viewOf(rt), nil
}

func (m *Manager) StartQR(id string) error {
	m.mu.RLock()
	rt, ok := m.runtimes[id]
	m.mu.RUnlock()
	if !ok {
		return errors.New("account not found")
	}
	rt.mu.Lock()
	rt.qr = QRState{Active: true, State: "waiting"}
	rt.mu.Unlock()
	return m.sendCmd(rt, map[string]any{"cmd": "qr_start"})
}

func (m *Manager) CancelQR(id string) error {
	m.mu.RLock()
	rt, ok := m.runtimes[id]
	m.mu.RUnlock()
	if !ok {
		return errors.New("account not found")
	}
	return m.sendCmd(rt, map[string]any{"cmd": "qr_cancel"})
}

func (m *Manager) Update(id string, label, displayName *string, paused *bool, targets *[]string) (StatusView, error) {
	m.mu.Lock()
	rt, ok := m.runtimes[id]
	if !ok {
		m.mu.Unlock()
		return StatusView{}, errors.New("account not found")
	}
	rt.mu.Lock()
	if label != nil {
		rt.rec.Label = *label
	}
	cmd := map[string]any{"cmd": "update_settings"}
	if displayName != nil {
		rt.rec.DisplayName = *displayName
		cmd["display_name"] = *displayName
	}
	if paused != nil {
		rt.rec.Paused = *paused
		cmd["paused"] = *paused
	}
	if targets != nil {
		rt.rec.DirectedTargets = append([]string(nil), (*targets)...)
		cmd["directed_targets"] = rt.rec.DirectedTargets
	}
	rt.mu.Unlock()
	err := m.saveIndexLocked()
	m.mu.Unlock()
	if err != nil {
		return StatusView{}, err
	}
	if paused != nil {
		if *paused {
			rt.smb.Pause()
		} else if rerr := rt.smb.Resume(); rerr != nil {
			m.diag.Warn("samba", rt.rec.ID, "Failed to resume SMB proxy", map[string]any{"error": rerr.Error()})
		}
	}
	_ = m.sendCmd(rt, cmd)
	return m.viewOf(rt), nil
}

// UpdateStorageDir hot-switches an account to a different directory under STORAGE_DIR without deleting old data.
func (m *Manager) UpdateStorageDir(id, rawStorageDir string) (StatusView, error) {
	cleanDir, err := SanitizeStorageDirName(rawStorageDir)
	if err != nil {
		return StatusView{}, err
	}
	if cleanDir == "" {
		return StatusView{}, fmt.Errorf("%w: 存储目录不能为空", ErrInvalidInput)
	}

	m.mu.Lock()
	rt, ok := m.runtimes[id]
	if !ok {
		m.mu.Unlock()
		return StatusView{}, errors.New("account not found")
	}
	rt.mu.RLock()
	curDir := rt.rec.StorageDirName
	recCopy := rt.rec
	rt.mu.RUnlock()
	if curDir == cleanDir {
		m.mu.Unlock()
		return m.viewOf(rt), nil
	}
	for otherID, otherRT := range m.runtimes {
		if otherID == id {
			continue
		}
		otherRT.mu.RLock()
		otherDir := otherRT.rec.StorageDirName
		otherRT.mu.RUnlock()
		if storageDirsConflict(otherDir, cleanDir) {
			m.mu.Unlock()
			return StatusView{}, fmt.Errorf("%w: 存储目录 %q 与其他账号目录冲突", ErrInvalidInput, cleanDir)
		}
	}
	recCopy.StorageDirName = cleanDir
	m.mu.Unlock()

	rt.stopOnce.Do(func() { close(rt.stopCh) })
	m.gracefulStopEngine(rt)
	rt.smb.Stop()

	if err := m.startAccount(recCopy); err != nil {
		recCopy.StorageDirName = curDir
		_ = m.startAccount(recCopy)
		return StatusView{}, err
	}
	m.mu.Lock()
	saveErr := m.saveIndexLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return StatusView{}, saveErr
	}
	m.diag.Info("accounts", id, "Switched account storage directory", map[string]any{
		"from": curDir,
		"to":   cleanDir,
	})
	return m.Get(id)
}

func (m *Manager) gracefulStopEngine(rt *runtime) {
	if err := m.sendCmd(rt, map[string]any{"cmd": "shutdown"}); err == nil {
		select {
		case <-rt.shutdownAckCh:
		case <-time.After(350 * time.Millisecond):
		}
	}
	rt.mu.RLock()
	cmd := rt.cmd
	rt.mu.RUnlock()
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
}

func (m *Manager) Delete(id string, deleteData bool) error {
	m.mu.Lock()
	rt, ok := m.runtimes[id]
	if !ok {
		m.mu.Unlock()
		return errors.New("account not found")
	}
	delete(m.runtimes, id)
	err := m.saveIndexLocked()
	m.mu.Unlock()

	rt.stopOnce.Do(func() { close(rt.stopCh) })
	rt.mu.RLock()
	authed := rt.authenticated
	rt.mu.RUnlock()
	if authed {
		_ = m.sendCmd(rt, map[string]any{"cmd": "delete_cloud_device"})
		select {
		case <-rt.cloudDelCh:
		case <-time.After(2 * time.Second):
		}
	}

	m.gracefulStopEngine(rt)
	rt.smb.Stop()
	_ = os.RemoveAll(rt.smb.RunBase)
	_ = os.RemoveAll(filepath.Join(m.cfg.DataDir, "accounts", id))
	if deleteData {
		if rt.rec.StorageDirName == "." {
			for _, managed := range []string{"backups", ".AllBackup", ".AppBackup", ".hypervault-trash", "Files"} {
				_ = os.RemoveAll(filepath.Join(m.cfg.BackupDir, managed))
			}
		} else {
			_ = os.RemoveAll(m.accountRootPath(rt.rec.StorageDirName))
		}
	}
	m.diag.Info("accounts", id, "Removed account", map[string]any{"deleteBackupData": deleteData})
	return err
}

func (m *Manager) Shutdown() {
	close(m.stopCh)
	m.mu.RLock()
	list := make([]*runtime, 0, len(m.runtimes))
	for _, rt := range m.runtimes {
		list = append(list, rt)
	}
	m.mu.RUnlock()

	var wg sync.WaitGroup
	for _, rt := range list {
		wg.Add(1)
		go func(r *runtime) {
			defer wg.Done()
			r.stopOnce.Do(func() { close(r.stopCh) })
			m.gracefulStopEngine(r)
			r.smb.Stop()
		}(rt)
	}
	wg.Wait()
}
