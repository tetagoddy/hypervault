package samba

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNTHashVector(t *testing.T) {
	// Well-known RFC/Samba vector: NT("") == 31D6CFE0D16AE931B73C59D7E0C089C0
	if got := NTHash(""); got != "31D6CFE0D16AE931B73C59D7E0C089C0" {
		t.Fatalf("empty NTHash=%s", got)
	}
	// Well-known vector: NT("password") == 8846F7EAEE8FB117AD06BDD830B7586C
	if got := NTHash("password"); got != "8846F7EAEE8FB117AD06BDD830B7586C" {
		t.Fatalf("password NTHash=%s", got)
	}
}

func TestPrepareLayoutIsolatesRunDirAndPerms(t *testing.T) {
	runRoot := t.TempDir()
	sharePath := filepath.Join(t.TempDir(), "backups")
	inst, err := NewInstance("acct-test", runRoot, sharePath, "hv_test", 1446, 24460, nil)
	if err != nil {
		t.Fatalf("NewInstance: %v", err)
	}
	if err := inst.PrepareLayout(); err != nil {
		t.Fatalf("PrepareLayout: %v", err)
	}
	msgSock := filepath.Join(inst.RunBase, "lock", "msg.sock")
	fi, err := os.Stat(msgSock)
	if err != nil {
		t.Fatalf("stat msg.sock: %v", err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("msg.sock mode=%#o want 0700", fi.Mode().Perm())
	}
	confBytes, err := os.ReadFile(filepath.Join(inst.RunBase, "smb.conf"))
	if err != nil {
		t.Fatalf("read smb.conf: %v", err)
	}
	conf := string(confBytes)
	if !strings.Contains(conf, "lock directory = "+inst.RunBase+"/lock") {
		t.Fatalf("smb.conf missing isolated lock dir:\n%s", conf)
	}
	if !strings.Contains(conf, "private dir = "+inst.RunBase+"/private") {
		t.Fatalf("smb.conf missing isolated private dir")
	}
	if !strings.Contains(conf, "veto files = /.hypervault-managed/.hypervault-trash/") {
		t.Fatalf("smb.conf missing veto files")
	}
}

func TestProxyMetering(t *testing.T) {
	// Start dummy loopback echo backend
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		c, err := echoLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()

	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()

	inst := &Instance{
		InnerPort: echoLn.Addr().(*net.TCPAddr).Port,
		stopCh:    make(chan struct{}),
	}
	go inst.acceptLoop(proxyLn)

	conn, err := net.Dial("tcp", proxyLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("hello-hypervault-smb-metering")
	_, _ = conn.Write(payload)
	buf := make([]byte, len(payload))
	_, err = io.ReadFull(conn, buf)
	if err != nil || string(buf) != string(payload) {
		_ = conn.Close()
		t.Fatalf("echo mismatch: %q err=%v", buf, err)
	}
	time.Sleep(30 * time.Millisecond)
	rx, tx := inst.Bytes()
	if rx != uint64(len(payload)) || tx != uint64(len(payload)) {
		_ = conn.Close()
		t.Fatalf("unexpected metering rx=%d tx=%d want %d", rx, tx, len(payload))
	}
	if got := inst.ActiveConns(); got != 1 {
		_ = conn.Close()
		t.Fatalf("expected ActiveConns=1 got %d", got)
	}
	activeIPs := inst.ActivePeerIPs(15 * time.Second)
	if len(activeIPs) != 1 || activeIPs[0] != "127.0.0.1" {
		_ = conn.Close()
		t.Fatalf("expected ActivePeerIPs=[127.0.0.1] got %v", activeIPs)
	}
	_ = conn.Close()
	time.Sleep(30 * time.Millisecond)
	if got := inst.ActiveConns(); got != 0 {
		t.Fatalf("expected ActiveConns=0 after close got %d", got)
	}
	recentIPs := inst.ActivePeerIPs(15 * time.Second)
	if len(recentIPs) != 1 || recentIPs[0] != "127.0.0.1" {
		t.Fatalf("expected recently closed peer retained in ActivePeerIPs got %v", recentIPs)
	}
	close(inst.stopCh)
}
