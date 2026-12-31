package samba

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/crypto/md4" //nolint:staticcheck // required by Samba smbpasswd NT hash format
)

const ShareName = "XiaomiStorage"

// Instance manages one account-isolated private smbd process strictly under /run/hypervault/samba/<id>
// plus a LAN TCP proxy that meters live RX/TX throughput.
type Instance struct {
	AccountID  string
	RunBase    string // container-internal /run/hypervault/samba/<account_id>
	SharePath  string // <BACKUP_DIR>/<account_dir>
	SharedPath string // optional host /share mount
	User       string
	Password   string
	UID        int
	PublicPort int // LAN port advertised to Xiaomi phone (e.g. 1446)
	InnerPort  int // loopback smbd port (e.g. 24460)

	rxBytes        atomic.Uint64
	txBytes        atomic.Uint64
	activeConns    atomic.Int64
	lastActiveUnix atomic.Int64
	running        atomic.Bool
	paused         atomic.Bool

	peerMu          sync.Mutex
	activePeerConns map[string]int
	peerLastActive  map[string]int64

	connsMu        sync.Mutex
	activeConnsMap map[net.Conn]struct{}

	mu       sync.Mutex
	cmd      *exec.Cmd
	listener net.Listener
	stopCh   chan struct{}
	stopped  bool
	onLog    func(level, msg string, data map[string]any)
}

func GeneratePassword(length int) (string, error) {
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	buf := make([]byte, length)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		if err != nil {
			return "", err
		}
		buf[i] = chars[n.Int64()]
	}
	return string(buf), nil
}

// NTHash computes Samba's uppercase hex NT hash: MD4(UTF-16LE(password)).
func NTHash(password string) string {
	u16 := utf16.Encode([]rune(password))
	b := make([]byte, len(u16)*2)
	for i, c := range u16 {
		binary.LittleEndian.PutUint16(b[i*2:], c)
	}
	h := md4.New()
	_, _ = h.Write(b)
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
}

// FormatSMBPasswdLine produces a valid Samba smbpasswd line.
func FormatSMBPasswdLine(user string, uid int, password string, now time.Time) string {
	nt := NTHash(password)
	return fmt.Sprintf("%s:%d:XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX:%s:[U          ]:LCT-%08X:\n",
		user, uid, nt, uint32(now.Unix()))
}

// BuildSMBConf renders an ACL-immune private smb.conf with all runtime dirs under runBase.
func BuildSMBConf(runBase, sharePath, user string, innerPort int) string {
	return BuildSMBConfWithShared(runBase, sharePath, "", user, innerPort)
}

// hasRecycleVFS returns true when Samba's recycle VFS module is installed on the host/container.
func hasRecycleVFS() bool {
	if fi, err := os.Stat("/usr/lib/samba/vfs/recycle.so"); err == nil && !fi.IsDir() {
		return true
	}
	matches, err := filepath.Glob("/usr/lib/*/samba/vfs/recycle.so")
	return err == nil && len(matches) > 0
}

// BuildSMBConfWithShared renders smb.conf and appends [Shared] when sharedPath points to an existing directory.
func BuildSMBConfWithShared(runBase, sharePath, sharedPath, user string, innerPort int) string {
	return BuildSMBConfWithOptions(runBase, sharePath, sharedPath, user, innerPort, hasRecycleVFS())
}

// BuildSMBConfWithOptions renders smb.conf with explicit control over native Samba vfs_recycle.
func BuildSMBConfWithOptions(runBase, sharePath, sharedPath, user string, innerPort int, enableRecycle bool) string {
	recycleBlock := ""
	if enableRecycle {
		recycleBlock = `vfs objects = recycle
recycle:repository = .hypervault-trash/.smb-recycle
recycle:keeptree = yes
recycle:versions = yes
recycle:touch = yes
recycle:exclude = *.tmp|.descript_tmp.xml|restoring
recycle:exclude_dir = .AllBackup|.AppBackup|.restore|.hypervault-trash|backups
`
	}
	conf := fmt.Sprintf(`[global]
server role = standalone server
workgroup = WORKGROUP
netbios name = HYPERVAULT
server string = HyperVault Storage
security = user
guest account = %s
map to guest = never
server min protocol = SMB2_02
server max protocol = SMB3
smb2 max write = 1048576
smb ports = %d
interfaces = 127.0.0.1
bind interfaces only = yes
disable netbios = yes
unix extensions = no
follow symlinks = yes
wide links = no
dns proxy = no
load printers = no
printing = bsd
printcap name = /dev/null
passdb backend = smbpasswd:%s/smbpasswd
private dir = %s/private
lock directory = %s/lock
state directory = %s/state
cache directory = %s/cache
pid directory = %s/run
ncalrpc dir = %s/ncalrpc
log file = %s/smbd.log
max log size = 2048
log level = 1

[%s]
path = %s
read only = no
browseable = yes
guest ok = no
valid users = %s
force user = %s
create mask = 0660
directory mask = 0770
veto files = /.hypervault-managed/.hypervault-trash/
%s`,
		user, innerPort,
		runBase, runBase, runBase, runBase, runBase, runBase, runBase, runBase,
		ShareName, sharePath, user, user, recycleBlock,
	)
	if strings.TrimSpace(sharedPath) != "" {
		if fi, err := os.Stat(sharedPath); err == nil && fi.IsDir() {
			conf += fmt.Sprintf(`
[Shared]
path = %s
read only = no
browseable = yes
guest ok = no
valid users = %s
force user = %s
create mask = 0660
directory mask = 0770
`, sharedPath, user, user)
		}
	}
	return conf
}

func (in *Instance) SetSharedPath(p string) {
	in.mu.Lock()
	in.SharedPath = strings.TrimSpace(p)
	in.mu.Unlock()
}

func NewInstance(accountID, runRoot, sharePath, user string, publicPort, innerPort int, onLog func(level, msg string, data map[string]any)) (*Instance, error) {
	pw, err := GeneratePassword(32)
	if err != nil {
		return nil, err
	}
	return &Instance{
		AccountID:  accountID,
		RunBase:    filepath.Join(runRoot, "samba", accountID),
		SharePath:  sharePath,
		User:       user,
		Password:   pw,
		UID:        os.Getuid(),
		PublicPort: publicPort,
		InnerPort:  innerPort,
		stopCh:     make(chan struct{}),
		onLog:      onLog,
	}, nil
}

func (in *Instance) log(level, msg string, data map[string]any) {
	if in.onLog != nil {
		in.onLog(level, msg, data)
	}
}

// PrepareLayout creates all private smbd directories strictly inside container-internal /run/hypervault
// and enforces exact 0700 permissions on private/ and lock/msg.sock/.
func (in *Instance) PrepareLayout() error {
	dirs := []struct {
		rel  string
		mode os.FileMode
	}{
		{"", 0o700},
		{"private", 0o700},
		{"lock", 0o755},
		{"lock/msg.sock", 0o700},
		{"state", 0o755},
		{"cache", 0o755},
		{"run", 0o755},
		{"ncalrpc", 0o755},
	}
	for _, d := range dirs {
		p := filepath.Join(in.RunBase, d.rel)
		if err := os.MkdirAll(p, d.mode); err != nil {
			return fmt.Errorf("mkdir %s: %w", p, err)
		}
		if err := os.Chmod(p, d.mode); err != nil {
			return fmt.Errorf("chmod %s: %w", p, err)
		}
	}
	// Verify msg.sock mode explicitly (protects against unexpected umask or mount issues)
	msgSock := filepath.Join(in.RunBase, "lock", "msg.sock")
	fi, err := os.Stat(msgSock)
	if err != nil {
		return err
	}
	if fi.Mode().Perm() != 0o700 {
		return fmt.Errorf("msg.sock permissions invalid: got %#o want 0700", fi.Mode().Perm())
	}

	if err := os.MkdirAll(in.SharePath, 0o775); err != nil {
		return fmt.Errorf("mkdir sharePath %s: %w", in.SharePath, err)
	}

	passPath := filepath.Join(in.RunBase, "smbpasswd")
	line := FormatSMBPasswdLine(in.User, in.UID, in.Password, time.Now())
	if err := os.WriteFile(passPath, []byte(line), 0o600); err != nil {
		return err
	}

	confPath := filepath.Join(in.RunBase, "smb.conf")
	in.mu.Lock()
	sharedPath := in.SharedPath
	in.mu.Unlock()
	conf := BuildSMBConfWithShared(in.RunBase, in.SharePath, sharedPath, in.User, in.InnerPort)
	return os.WriteFile(confPath, []byte(conf), 0o600)
}

func (in *Instance) Start() error {
	return in.StartWithPaused(false)
}

func (in *Instance) StartWithPaused(paused bool) error {
	if err := in.PrepareLayout(); err != nil {
		return err
	}
	in.paused.Store(paused)
	if !paused {
		ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", in.PublicPort))
		if err != nil {
			return fmt.Errorf("smb proxy listen :%d: %w", in.PublicPort, err)
		}
		in.mu.Lock()
		in.listener = ln
		in.mu.Unlock()
		go in.acceptLoop(ln)
	}
	go in.superviseSMBD()
	in.log("info", "Isolated SMB runtime started", map[string]any{
		"publicPort": in.PublicPort,
		"innerPort":  in.InnerPort,
		"runDir":     in.RunBase,
		"paused":     paused,
	})
	return nil
}

func (in *Instance) trackConn(c net.Conn) {
	in.connsMu.Lock()
	if in.activeConnsMap == nil {
		in.activeConnsMap = make(map[net.Conn]struct{})
	}
	in.activeConnsMap[c] = struct{}{}
	in.connsMu.Unlock()
}

func (in *Instance) untrackConn(c net.Conn) {
	in.connsMu.Lock()
	delete(in.activeConnsMap, c)
	in.connsMu.Unlock()
}

func (in *Instance) closeAllConns() {
	in.connsMu.Lock()
	conns := make([]net.Conn, 0, len(in.activeConnsMap))
	for c := range in.activeConnsMap {
		conns = append(conns, c)
	}
	in.activeConnsMap = nil
	in.connsMu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (in *Instance) Pause() {
	in.mu.Lock()
	in.paused.Store(true)
	ln := in.listener
	in.listener = nil
	in.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	in.closeAllConns()
	in.log("info", "SMB proxy paused", map[string]any{"publicPort": in.PublicPort})
}

func (in *Instance) Resume() error {
	in.mu.Lock()
	if in.stopped {
		in.mu.Unlock()
		return errors.New("smb instance stopped")
	}
	if !in.paused.Load() && in.listener != nil {
		in.mu.Unlock()
		return nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", in.PublicPort))
	if err != nil {
		in.mu.Unlock()
		return fmt.Errorf("smb proxy resume listen :%d: %w", in.PublicPort, err)
	}
	in.listener = ln
	in.paused.Store(false)
	in.mu.Unlock()
	go in.acceptLoop(ln)
	in.log("info", "SMB proxy resumed", map[string]any{"publicPort": in.PublicPort})
	return nil
}

func (in *Instance) superviseSMBD() {
	confPath := filepath.Join(in.RunBase, "smb.conf")
	backoff := time.Second
	for {
		select {
		case <-in.stopCh:
			return
		default:
		}
		cmd := exec.Command("smbd", "-F", "--no-process-group", "-s", confPath)
		cmd.Env = os.Environ()
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		stderrBuf := &cappedBuffer{max: 2048}
		cmd.Stderr = stderrBuf
		if err := cmd.Start(); err != nil {
			in.log("error", "Failed to launch smbd", map[string]any{"error": err.Error()})
			select {
			case <-in.stopCh:
				return
			case <-time.After(backoff):
				if backoff < 15*time.Second {
					backoff *= 2
				}
				continue
			}
		}
		in.mu.Lock()
		in.cmd = cmd
		in.mu.Unlock()
		in.running.Store(true)
		backoff = time.Second

		err := cmd.Wait()
		in.running.Store(false)
		select {
		case <-in.stopCh:
			return
		default:
			msg := "smbd exited unexpectedly, restarting"
			if err != nil {
				msg = fmt.Sprintf("smbd exited (%v), restarting", err)
			}
			fields := map[string]any{"runDir": in.RunBase}
			if tail := strings.TrimSpace(stderrBuf.String()); tail != "" {
				fields["stderr"] = tail
			}
			in.log("warn", msg, fields)
			select {
			case <-in.stopCh:
				return
			case <-time.After(backoff):
				if backoff < 15*time.Second {
					backoff *= 2
				}
			}
		}
	}
}

func (in *Instance) acceptLoop(ln net.Listener) {
	for {
		client, err := ln.Accept()
		if err != nil {
			if in.paused.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-in.stopCh:
				return
			default:
				continue
			}
		}
		if in.paused.Load() {
			_ = client.Close()
			return
		}
		go in.proxyConn(client)
	}
}

func (in *Instance) proxyConn(client net.Conn) {
	in.trackConn(client)
	defer func() {
		in.untrackConn(client)
		_ = client.Close()
	}()
	backend, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", in.InnerPort), 5*time.Second)
	if err != nil {
		return
	}
	in.trackConn(backend)
	defer func() {
		in.untrackConn(backend)
		_ = backend.Close()
	}()
	if in.paused.Load() {
		return
	}

	var remoteIP string
	if addr := client.RemoteAddr(); addr != nil {
		if host, _, err := net.SplitHostPort(addr.String()); err == nil {
			remoteIP = host
		}
	}
	nowUnix := time.Now().Unix()
	in.activeConns.Add(1)
	in.lastActiveUnix.Store(nowUnix)
	defer in.activeConns.Add(-1)

	if remoteIP != "" {
		in.peerMu.Lock()
		if in.activePeerConns == nil {
			in.activePeerConns = make(map[string]int)
		}
		if in.peerLastActive == nil {
			in.peerLastActive = make(map[string]int64)
		}
		in.activePeerConns[remoteIP]++
		in.peerLastActive[remoteIP] = nowUnix
		in.peerMu.Unlock()
		defer func() {
			ts := time.Now().Unix()
			in.peerMu.Lock()
			if in.activePeerConns != nil {
				if n := in.activePeerConns[remoteIP] - 1; n <= 0 {
					delete(in.activePeerConns, remoteIP)
				} else {
					in.activePeerConns[remoteIP] = n
				}
			}
			if in.peerLastActive == nil {
				in.peerLastActive = make(map[string]int64)
			}
			in.peerLastActive[remoteIP] = ts
			in.peerMu.Unlock()
		}()
	}

	copyMetered := func(dst, src net.Conn, counter *atomic.Uint64) {
		buf := make([]byte, 32*1024)
		var lastTouch int64
		for {
			nr, rerr := src.Read(buf)
			if nr > 0 {
				nw, werr := dst.Write(buf[:nr])
				if nw > 0 {
					counter.Add(uint64(nw))
					ts := time.Now().Unix()
					in.lastActiveUnix.Store(ts)
					if remoteIP != "" && ts != lastTouch {
						lastTouch = ts
						in.peerMu.Lock()
						if in.peerLastActive == nil {
							in.peerLastActive = make(map[string]int64)
						}
						in.peerLastActive[remoteIP] = ts
						in.peerMu.Unlock()
					}
				}
				if werr != nil || nw != nr {
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}

	done := make(chan struct{}, 2)
	go func() {
		copyMetered(backend, client, &in.rxBytes)
		done <- struct{}{}
	}()
	go func() {
		copyMetered(client, backend, &in.txBytes)
		done <- struct{}{}
	}()
	<-done
}

func (in *Instance) ActiveConns() int64 {
	return in.activeConns.Load()
}

func (in *Instance) LastActiveUnix() int64 {
	return in.lastActiveUnix.Load()
}

func (in *Instance) ActivePeerIPs(within time.Duration) []string {
	nowUnix := time.Now().Unix()
	withinSec := int64(within.Seconds())
	if withinSec < 1 {
		withinSec = 1
	}
	pruneSec := withinSec
	if pruneSec < 60 {
		pruneSec = 60
	}
	in.peerMu.Lock()
	defer in.peerMu.Unlock()
	if len(in.activePeerConns) == 0 && len(in.peerLastActive) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in.activePeerConns)+len(in.peerLastActive))
	var out []string
	for ip, n := range in.activePeerConns {
		if n > 0 {
			seen[ip] = struct{}{}
			out = append(out, ip)
		}
	}
	for ip, ts := range in.peerLastActive {
		if nowUnix-ts <= withinSec {
			if _, ok := seen[ip]; !ok {
				seen[ip] = struct{}{}
				out = append(out, ip)
			}
		} else if nowUnix-ts > pruneSec && in.activePeerConns[ip] <= 0 {
			delete(in.peerLastActive, ip)
		}
	}
	return out
}

func (in *Instance) Bytes() (rx uint64, tx uint64) {
	return in.rxBytes.Load(), in.txBytes.Load()
}

func (in *Instance) IsRunning() bool {
	return in.running.Load() && !in.paused.Load()
}

func (in *Instance) Stop() {
	in.running.Store(false)
	in.paused.Store(true)
	in.mu.Lock()
	if in.stopped {
		in.mu.Unlock()
		return
	}
	in.stopped = true
	close(in.stopCh)
	ln := in.listener
	in.listener = nil
	cmd := in.cmd
	in.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	in.closeAllConns()
	if cmd != nil && cmd.Process != nil {
		pid := cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		time.AfterFunc(3*time.Second, func() {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		})
	}
}

type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	origLen := len(p)
	if len(p) >= c.max {
		c.buf.Reset()
		_, _ = c.buf.Write(p[len(p)-c.max:])
		return origLen, nil
	}
	if excess := c.buf.Len() + len(p) - c.max; excess > 0 {
		data := append([]byte(nil), c.buf.Bytes()[excess:]...)
		c.buf.Reset()
		_, _ = c.buf.Write(data)
	}
	_, _ = c.buf.Write(p)
	return origLen, nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}
