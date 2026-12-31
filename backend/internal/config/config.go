package config

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const Version = "0.4.0"

// ProtocolSettings configures engine timeouts, keepalives, and device visibility.
type ProtocolSettings struct {
	PeerIdleTimeoutSec   int  `json:"peerIdleTimeoutSec"`
	UnauthIdleTimeoutSec int  `json:"unauthIdleTimeoutSec"`
	SMBActivityKeepalive bool `json:"smbActivityKeepalive"`
	AsyncRemoveDirectory bool `json:"asyncRemoveDirectory"`
	HideNonMobilePeers   bool `json:"hideNonMobilePeers"`
}

func DefaultProtocolSettings() ProtocolSettings {
	return ProtocolSettings{
		PeerIdleTimeoutSec:   3600,
		UnauthIdleTimeoutSec: 15,
		SMBActivityKeepalive: true,
		AsyncRemoveDirectory: true,
		HideNonMobilePeers:   false,
	}
}

// WebhookConfig defines optional HTTP notification delivery.
type WebhookConfig struct {
	Enabled        bool   `json:"enabled"`
	URL            string `json:"url"`
	Preset         string `json:"preset"` // generic | bark | feishu | dingtalk | wechat | ntfy
	OnBackupDone   bool   `json:"onBackupDone"`
	OnRetentionRun bool   `json:"onRetentionRun"`
	OnLowSpace     bool   `json:"onLowSpace"`
}

// RetentionPolicy defines automated snapshot pruning behavior.
type RetentionPolicy struct {
	Enabled      bool   `json:"enabled"`
	ScheduleTime string `json:"scheduleTime"` // HH:MM in TZ
	KeepCount    int    `json:"keepCount"`
	MaxAgeDays   int    `json:"maxAgeDays"`
	MoveToTrash  bool   `json:"moveToTrash"`
}

// Settings are user-editable runtime settings persisted under DATA_DIR/settings.json.
type Settings struct {
	DisplayName    string          `json:"displayName"`
	WebUser        string          `json:"webUser"`
	PasswordHash   string          `json:"passwordHash,omitempty"` // scrypt hash; empty disables login if AuthRequired=false
	AuthRequired   bool            `json:"authRequired"`
	AllowCIDRs     []string        `json:"allowCidrs"`
	LowSpaceWarnGB int             `json:"lowSpaceWarnGb"`
	Webhook        WebhookConfig    `json:"webhook"`
	Retention      RetentionPolicy  `json:"retention"`
	Protocol       ProtocolSettings `json:"protocol"`
	LastScheduled  string           `json:"lastScheduled,omitempty"`
}

// Config combines env-derived deployment settings and persistent Settings.
type Config struct {
	mu sync.RWMutex

	WebPort      int
	KCPPortBase  int
	SMBPortBase  int
	SMBInnerBase int
	DataDir      string
	StorageDir   string
	BackupDir    string
	SharedDir    string
	RunDir       string
	PythonBin    string
	EngineDir    string
	HostIP       string
	Timezone     string
	EnvWebUser   string
	EnvWebPass   string

	Settings Settings
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func defaultAllowCIDRs() []string {
	raw := envStr("WEB_ALLOW", "127.0.0.1/32 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 ::1/128")
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return []string{"127.0.0.1/32", "192.168.0.0/16"}
	}
	return fields
}

func detectLocalIP() string {
	conn, err := net.Dial("udp", "192.0.2.1:80")
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil {
		return addr.IP.String()
	}
	return "127.0.0.1"
}

// Load reads environment variables and persists/loads settings.json.
func Load() (*Config, error) {
	hostIP := envStr("HOST_IP", "")
	if hostIP == "" {
		hostIP = detectLocalIP()
	}
	storageDir := strings.TrimSpace(os.Getenv("STORAGE_DIR"))
	if storageDir == "" {
		if fi, err := os.Stat("/storage"); err == nil && fi.IsDir() {
			storageDir = "/storage"
		} else {
			storageDir = envStr("BACKUP_DIR", "/backups")
		}
	}
	cfg := &Config{
		WebPort:      envInt("WEB_PORT", 8868),
		KCPPortBase:  envInt("KCP_PORT_BASE", 49521),
		SMBPortBase:  envInt("SMB_PORT_BASE", 1446),
		SMBInnerBase: envInt("SMB_INNER_BASE", 24460),
		DataDir:      envStr("DATA_DIR", "/data"),
		StorageDir:   storageDir,
		BackupDir:    storageDir,
		SharedDir:    envStr("SHARED_DIR", "/share"),
		RunDir:       envStr("RUN_DIR", "/run/hypervault"),
		PythonBin:    envStr("PYTHON_BIN", "python3"),
		EngineDir:    envStr("ENGINE_DIR", "/opt/hypervault/engine"),
		HostIP:       hostIP,
		Timezone:     envStr("TZ", "Asia/Shanghai"),
		EnvWebUser:   envStr("WEB_USER", "admin"),
		EnvWebPass:   os.Getenv("WEB_PASSWORD"),
		Settings: Settings{
			DisplayName:    envStr("DISPLAY_NAME", "HyperVault NAS"),
			WebUser:        envStr("WEB_USER", "admin"),
			AuthRequired:   false,
			AllowCIDRs:     defaultAllowCIDRs(),
			LowSpaceWarnGB: 50,
			Webhook: WebhookConfig{
				Preset:         "generic",
				OnBackupDone:   true,
				OnRetentionRun: true,
				OnLowSpace:     true,
			},
			Retention: RetentionPolicy{
				Enabled:      false,
				ScheduleTime: "03:30",
				KeepCount:    7,
				MaxAgeDays:   0,
				MoveToTrash:  true,
			},
			Protocol: DefaultProtocolSettings(),
		},
	}

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.BackupDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cfg.RunDir, "samba"), 0o700); err != nil {
		return nil, err
	}

	settingsPath := cfg.SettingsPath()
	if data, err := os.ReadFile(settingsPath); err == nil {
		var rawMap map[string]json.RawMessage
		_ = json.Unmarshal(data, &rawMap)
		var loaded Settings
		if json.Unmarshal(data, &loaded) == nil {
			if loaded.DisplayName != "" {
				cfg.Settings.DisplayName = loaded.DisplayName
			}
			if loaded.WebUser != "" {
				cfg.Settings.WebUser = loaded.WebUser
			}
			cfg.Settings.PasswordHash = loaded.PasswordHash
			cfg.Settings.AuthRequired = loaded.AuthRequired
			if len(loaded.AllowCIDRs) > 0 {
				cfg.Settings.AllowCIDRs = loaded.AllowCIDRs
			}
			if _, ok := rawMap["lowSpaceWarnGb"]; ok && loaded.LowSpaceWarnGB >= 0 {
				cfg.Settings.LowSpaceWarnGB = loaded.LowSpaceWarnGB
			}
			if _, ok := rawMap["webhook"]; ok {
				if loaded.Webhook.Preset == "" {
					loaded.Webhook.Preset = "generic"
				}
				cfg.Settings.Webhook = loaded.Webhook
			}
			if loaded.Retention.ScheduleTime != "" {
				cfg.Settings.Retention = loaded.Retention
			}
			if rawProto, ok := rawMap["protocol"]; ok {
				var protoMap map[string]json.RawMessage
				_ = json.Unmarshal(rawProto, &protoMap)
				if _, exists := protoMap["peerIdleTimeoutSec"]; exists {
					cfg.Settings.Protocol.PeerIdleTimeoutSec = loaded.Protocol.PeerIdleTimeoutSec
				}
				if _, exists := protoMap["unauthIdleTimeoutSec"]; exists {
					cfg.Settings.Protocol.UnauthIdleTimeoutSec = loaded.Protocol.UnauthIdleTimeoutSec
				}
				if _, exists := protoMap["smbActivityKeepalive"]; exists {
					cfg.Settings.Protocol.SMBActivityKeepalive = loaded.Protocol.SMBActivityKeepalive
				}
				if _, exists := protoMap["asyncRemoveDirectory"]; exists {
					cfg.Settings.Protocol.AsyncRemoveDirectory = loaded.Protocol.AsyncRemoveDirectory
				}
				if _, exists := protoMap["hideNonMobilePeers"]; exists {
					cfg.Settings.Protocol.HideNonMobilePeers = loaded.Protocol.HideNonMobilePeers
				}
			}
			cfg.Settings.LastScheduled = loaded.LastScheduled
		}
	}
	return cfg, nil
}

func (c *Config) SettingsPath() string {
	return filepath.Join(c.DataDir, "settings.json")
}

// SharedDirAvailable returns true only when an optional host directory is mounted at SharedDir.
func (c *Config) SharedDirAvailable() bool {
	if strings.TrimSpace(c.SharedDir) == "" {
		return false
	}
	fi, err := os.Stat(c.SharedDir)
	return err == nil && fi.IsDir()
}

func (c *Config) GetSettings() Settings {
	c.mu.RLock()
	defer c.mu.RUnlock()
	cp := c.Settings
	cp.AllowCIDRs = append([]string(nil), c.Settings.AllowCIDRs...)
	return cp
}

func (c *Config) UpdateSettings(fn func(*Settings)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(&c.Settings)
	return c.saveLocked()
}

func (c *Config) saveLocked() error {
	raw, err := json.MarshalIndent(c.Settings, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.SettingsPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.SettingsPath())
}
