package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/scrypt"
)

const (
	CookieName = "hv_session"
	sessionTTL = 7 * 24 * time.Hour
)

type Service struct {
	mu           sync.Mutex
	secret       []byte
	loginAttempts map[string]*attemptWindow
}

type attemptWindow struct {
	count   int
	resetAt time.Time
}

type tokenPayload struct {
	User string `json:"u"`
	Exp  int64  `json:"e"`
}

func NewService(dataDir string) (*Service, error) {
	keyPath := filepath.Join(dataDir, "web-auth.key")
	secret, err := os.ReadFile(keyPath)
	if err != nil || len(secret) != 32 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(keyPath, secret, 0o600); err != nil {
			return nil, err
		}
	}
	return &Service{
		secret:        secret,
		loginAttempts: make(map[string]*attemptWindow),
	}, nil
}

// HashPassword produces a portable scrypt hash string: "scrypt$<b64salt>$<b64key>".
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := scrypt.Key([]byte(password), salt, 16384, 8, 1, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scrypt$%s$%s",
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	), nil
}

// VerifyPassword verifies a plaintext password against a stored scrypt hash.
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 3 || parts[0] != "scrypt" {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[1])
	if err != nil || len(salt) != 16 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(want) != 32 {
		return false
	}
	got, err := scrypt.Key([]byte(password), salt, 16384, 8, 1, 32)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

func (s *Service) SignSession(user string) (string, error) {
	payload := tokenPayload{User: user, Exp: time.Now().Add(sessionTTL).Unix()}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(body))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return body + "." + sig, nil
}

func (s *Service) VerifySession(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", errors.New("malformed token")
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(parts[0]))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(want)) != 1 {
		return "", errors.New("invalid signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", err
	}
	var payload tokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", err
	}
	if time.Now().Unix() > payload.Exp {
		return "", errors.New("session expired")
	}
	return payload.User, nil
}

func (s *Service) SetCookie(w http.ResponseWriter, user string) error {
	tok, err := s.SignSession(user)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	return nil
}

func (s *Service) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func (s *Service) RequestUser(r *http.Request) (string, bool) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	u, err := s.VerifySession(c.Value)
	if err != nil {
		return "", false
	}
	return u, true
}

func (s *Service) AllowLoginAttempt(remoteIP string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if len(s.loginAttempts) > 256 {
		for k, win := range s.loginAttempts {
			if now.After(win.resetAt) {
				delete(s.loginAttempts, k)
			}
		}
	}
	w, ok := s.loginAttempts[remoteIP]
	if !ok || now.After(w.resetAt) {
		s.loginAttempts[remoteIP] = &attemptWindow{count: 1, resetAt: now.Add(5 * time.Minute)}
		return true
	}
	w.count++
	return w.count <= 15
}

func (s *Service) ResetLoginAttempts(remoteIP string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.loginAttempts, remoteIP)
}

func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// IPAllowed checks whether ip matches any configured CIDR block (or exact IP).
func IPAllowed(ipStr string, cidrs []string) bool {
	if len(cidrs) == 0 {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	for _, raw := range cidrs {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if entry == "0.0.0.0/0" || entry == "::/0" {
			return true
		}
		if _, network, err := net.ParseCIDR(entry); err == nil {
			if network.Contains(ip) {
				return true
			}
			continue
		}
		if exact := net.ParseIP(entry); exact != nil && exact.Equal(ip) {
			return true
		}
	}
	return false
}
