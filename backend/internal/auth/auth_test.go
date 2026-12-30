package auth

import "testing"

func TestPasswordHashAndVerify(t *testing.T) {
	h, err := HashPassword("HyperVault#2026")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !VerifyPassword("HyperVault#2026", h) {
		t.Fatal("expected password to verify")
	}
	if VerifyPassword("wrong", h) {
		t.Fatal("expected wrong password to fail")
	}
}

func TestSessionTokenAndCIDR(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tok, err := svc.SignSession("admin")
	if err != nil {
		t.Fatalf("SignSession: %v", err)
	}
	u, err := svc.VerifySession(tok)
	if err != nil || u != "admin" {
		t.Fatalf("VerifySession: u=%q err=%v", u, err)
	}
	if _, err := svc.VerifySession(tok + "tampered"); err == nil {
		t.Fatal("expected tampered token rejection")
	}

	cidrs := []string{"127.0.0.1/32", "192.168.8.0/24"}
	if !IPAllowed("192.168.8.234", cidrs) {
		t.Fatal("expected LAN IP to be allowed")
	}
	if IPAllowed("203.0.113.10", cidrs) {
		t.Fatal("expected public IP to be denied")
	}
	if IPAllowed("8.8.8.8", []string{"0"}) {
		t.Fatal("expected bare '0' entry to be denied")
	}
}
